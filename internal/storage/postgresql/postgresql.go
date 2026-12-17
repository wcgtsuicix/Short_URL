package postgresql

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"

	"short_url/internal/storage"
)

type Storage struct {
	db *sql.DB
}

func New(storagePath string) (*Storage, error) {
	const op = "storage.postgresql.New"

	db, err := sql.Open("pgx", storagePath)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}

	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}

	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS users(
			id SERIAL PRIMARY KEY,
			login TEXT NOT NULL,
			password_hash TEXT NOT NULL,
			role TEXT NOT NULL DEFAULT 'user' CHECK (role IN ('user','admin')),
			created_at TIMESTAMPTZ NOT NULL DEFAULT now()
		);
		CREATE UNIQUE INDEX IF NOT EXISTS idx_users_login_lower ON users(LOWER(login));
		CREATE TABLE IF NOT EXISTS url(
			id SERIAL PRIMARY KEY,
			alias TEXT NOT NULL UNIQUE,
			url TEXT NOT NULL
		);
		ALTER TABLE url ADD COLUMN IF NOT EXISTS owner_id INT REFERENCES users(id);
		ALTER TABLE url ADD COLUMN IF NOT EXISTS created_at TIMESTAMPTZ NOT NULL DEFAULT now();
		ALTER TABLE url ADD COLUMN IF NOT EXISTS deleted_at TIMESTAMPTZ;
		CREATE INDEX IF NOT EXISTS idx_alias ON url(alias);
		CREATE INDEX IF NOT EXISTS idx_url_owner_created ON url(owner_id, created_at DESC) WHERE deleted_at IS NULL;
		CREATE INDEX IF NOT EXISTS idx_url_created ON url(created_at DESC, alias) WHERE deleted_at IS NULL;
		CREATE TABLE IF NOT EXISTS idempotency_keys(
			owner_id INT NOT NULL REFERENCES users(id),
			key VARCHAR(64) NOT NULL,
			alias TEXT NOT NULL REFERENCES url(alias),
			created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			PRIMARY KEY (owner_id, key)
		);
		CREATE INDEX IF NOT EXISTS idempotency_created_idx ON idempotency_keys(created_at);
	`)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}

	return &Storage{db: db}, nil
}

// Close закрывает соединения с базой данных.
func (s *Storage) Close() error { return s.db.Close() }

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// aliasByKey возвращает код ссылки, созданной по этому ключу у этого владельца.
func (s *Storage) aliasByKey(ownerID int64, key string) (string, bool, error) {
	var alias string
	err := s.db.QueryRow(
		"SELECT alias FROM idempotency_keys WHERE owner_id = $1 AND key = $2", ownerID, key,
	).Scan(&alias)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return alias, true, nil
}

// SaveURLWithKey создаёт ссылку и запоминает ключ идемпотентности в одной транзакции (ЛР3, C.2 и F.5).
// Если для пары (владелец, ключ) ссылка уже создана, возвращает её код и created=false, новая строка
// не появляется: так повторная доставка сообщения или повтор запроса после потерянного ответа не даёт
// дубликата (FR-37, NFR-10). Занятый код -> storage.ErrURLExists.
func (s *Storage) SaveURLWithKey(urlToSave, alias string, ownerID int64, key string) (string, bool, error) {
	const op = "storage.postgresql.SaveURLWithKey"

	prev, found, err := s.aliasByKey(ownerID, key)
	if err != nil {
		return "", false, fmt.Errorf("%s: %w", op, err)
	}
	if found {
		return prev, false, nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return "", false, fmt.Errorf("%s: begin: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }() // после Commit ничего не делает

	if _, err := tx.Exec(
		"INSERT INTO url(url, alias, owner_id) VALUES($1, $2, $3)", urlToSave, alias, ownerID,
	); err != nil {
		if isUniqueViolation(err) {
			return "", false, fmt.Errorf("%s: %w", op, storage.ErrURLExists)
		}
		return "", false, fmt.Errorf("%s: %w", op, err)
	}

	if _, err := tx.Exec(
		"INSERT INTO idempotency_keys(owner_id, key, alias) VALUES($1, $2, $3)", ownerID, key, alias,
	); err != nil {
		if isUniqueViolation(err) {
			// Параллельный запрос с тем же ключом успел раньше: откатываем свою ссылку
			// и возвращаем результат первого запроса (ЛР3, C.2).
			_ = tx.Rollback()
			prev, found, qerr := s.aliasByKey(ownerID, key)
			if qerr == nil && found {
				return prev, false, nil
			}
		}
		return "", false, fmt.Errorf("%s: %w", op, err)
	}

	if err := tx.Commit(); err != nil {
		return "", false, fmt.Errorf("%s: commit: %w", op, err)
	}
	return alias, true, nil
}

// DeleteExpiredIdempotencyKeys удаляет ключи старше указанного срока и возвращает их число.
// Telegram хранит неполученные обновления не дольше суток, поэтому ключи держим 48 часов (ЛР3, A.5).
func (s *Storage) DeleteExpiredIdempotencyKeys(olderThan time.Duration) (int64, error) {
	const op = "storage.postgresql.DeleteExpiredIdempotencyKeys"

	res, err := s.db.Exec(
		"DELETE FROM idempotency_keys WHERE created_at < now() - make_interval(secs => $1)",
		olderThan.Seconds(),
	)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("%s: rows affected: %w", op, err)
	}
	return n, nil
}

func (s *Storage) SaveURL(urlToSave, alias string, ownerID int64) (int64, error) {
	const op = "storage.postgresql.SaveURL"

	var id int64
	err := s.db.QueryRow(
		"INSERT INTO url(url, alias, owner_id) VALUES($1, $2, $3) RETURNING id",
		urlToSave, alias, ownerID,
	).Scan(&id)

	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return 0, fmt.Errorf("%s: %w", op, storage.ErrURLExists)
		}
		return 0, fmt.Errorf("%s: %w", op, err)
	}

	return id, nil
}

// GetURL возвращает адрес по коду; удалённая ссылка считается ненайденной (FR-39).
func (s *Storage) GetURL(alias string) (string, error) {
	const op = "storage.postgresql.GetURL"

	var resURL string
	err := s.db.QueryRow(
		"SELECT url FROM url WHERE alias = $1 AND deleted_at IS NULL", alias,
	).Scan(&resURL)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", storage.ErrURLNotFound
		}
		return "", fmt.Errorf("%s: execute statement: %w", op, err)
	}

	return resURL, nil
}

// DeleteURL помечает ссылку удалённой: владелец — свою, администратор — любую.
// Строка остаётся в таблице, поэтому код удалённой ссылки никому больше не выдаётся (FR-30, FR-66).
// Чужая ссылка у обычного пользователя -> ErrForbidden; нет такого кода или уже удалена -> ErrURLNotFound.
func (s *Storage) DeleteURL(alias string, ownerID int64, isAdmin bool) error {
	const op = "storage.postgresql.DeleteURL"

	res, err := s.db.Exec(
		"UPDATE url SET deleted_at = now() WHERE alias = $1 AND deleted_at IS NULL AND (owner_id = $2 OR $3::boolean)",
		alias, ownerID, isAdmin,
	)
	if err != nil {
		return fmt.Errorf("%s: execute statement: %w", op, err)
	}

	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: rows affected: %w", op, err)
	}
	if n > 0 {
		return nil
	}

	var exists bool
	if err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM url WHERE alias = $1 AND deleted_at IS NULL)", alias).Scan(&exists); err != nil {
		return fmt.Errorf("%s: check exists: %w", op, err)
	}
	if exists {
		return fmt.Errorf("%s: %w", op, storage.ErrForbidden)
	}
	return fmt.Errorf("%s: %w", op, storage.ErrURLNotFound)
}

func (s *Storage) SaveUser(login, passwordHash string) (int64, error) {
	const op = "storage.postgresql.SaveUser"

	var id int64
	err := s.db.QueryRow(
		"INSERT INTO users(login, password_hash) VALUES($1, $2) RETURNING id",
		login, passwordHash,
	).Scan(&id)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return 0, fmt.Errorf("%s: %w", op, storage.ErrUserExists)
		}
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	return id, nil
}

// GetUserByLogin ищет без учёта регистра (FR-08).
func (s *Storage) GetUserByLogin(login string) (storage.User, error) {
	const op = "storage.postgresql.GetUserByLogin"

	var u storage.User
	err := s.db.QueryRow(
		"SELECT id, login, password_hash, role FROM users WHERE LOWER(login) = LOWER($1)",
		login,
	).Scan(&u.ID, &u.Login, &u.PasswordHash, &u.Role)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return storage.User{}, storage.ErrUserNotFound
		}
		return storage.User{}, fmt.Errorf("%s: %w", op, err)
	}
	return u, nil
}

// SetUserRole меняет роль существующего пользователя (используется только утилитой cmd/admin).
func (s *Storage) SetUserRole(login, role string) error {
	const op = "storage.postgresql.SetUserRole"

	res, err := s.db.Exec("UPDATE users SET role = $2 WHERE LOWER(login) = LOWER($1)", login, role)
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	if n == 0 {
		return fmt.Errorf("%s: %w", op, storage.ErrUserNotFound)
	}
	return nil
}

// ListLinksByOwner — неудалённые ссылки одного пользователя: сначала новые, при равном времени по коду (FR-42, FR-46).
func (s *Storage) ListLinksByOwner(ownerID int64, limit, offset int) ([]storage.Link, error) {
	const op = "storage.postgresql.ListLinksByOwner"

	rows, err := s.db.Query(
		`SELECT alias, url, created_at FROM url
		 WHERE owner_id = $1 AND deleted_at IS NULL
		 ORDER BY created_at DESC, alias ASC
		 LIMIT $2 OFFSET $3`,
		ownerID, limit, offset,
	)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()

	var out []storage.Link
	for rows.Next() {
		var l storage.Link
		if err := rows.Scan(&l.Alias, &l.URL, &l.CreatedAt); err != nil {
			return nil, fmt.Errorf("%s: scan: %w", op, err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return out, nil
}

// ListAllLinks — неудалённые ссылки всех пользователей с логином владельца (FR-55).
// Хеши паролей и токены не выбираются (FR-56).
func (s *Storage) ListAllLinks(limit, offset int) ([]storage.Link, error) {
	const op = "storage.postgresql.ListAllLinks"

	rows, err := s.db.Query(
		`SELECT u.alias, u.url, u.created_at, COALESCE(o.login, '')
		 FROM url u LEFT JOIN users o ON o.id = u.owner_id
		 WHERE u.deleted_at IS NULL
		 ORDER BY u.created_at DESC, u.alias ASC
		 LIMIT $1 OFFSET $2`,
		limit, offset,
	)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()

	var out []storage.Link
	for rows.Next() {
		var l storage.Link
		if err := rows.Scan(&l.Alias, &l.URL, &l.CreatedAt, &l.OwnerLogin); err != nil {
			return nil, fmt.Errorf("%s: scan: %w", op, err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return out, nil
}

// SetUserPassword заменяет хеш пароля существующего пользователя (используется утилитой cmd/admin).
func (s *Storage) SetUserPassword(login, passwordHash string) error {
	const op = "storage.postgresql.SetUserPassword"

	res, err := s.db.Exec("UPDATE users SET password_hash = $2 WHERE LOWER(login) = LOWER($1)", login, passwordHash)
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	if n == 0 {
		return fmt.Errorf("%s: %w", op, storage.ErrUserNotFound)
	}
	return nil
}
