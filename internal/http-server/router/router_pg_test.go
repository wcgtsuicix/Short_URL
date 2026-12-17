package router_test

import (
	"database/sql"
	"net/http"
	"strings"
	"testing"

	"short_url/internal/http-server/router"
	"short_url/internal/storage/postgresql"
	"short_url/internal/storage/postgresql/pgtest"
)

// NFR-05, AT-14: в таблице users нет паролей, только необратимые хеши с солью.
// Тест работает только на настоящей PostgreSQL (TEST_DATABASE_URL), иначе пропускается.
func TestPasswordsAreHashedInDatabase(t *testing.T) {
	dsn := pgtest.SchemaDSN(t)
	st, err := postgresql.New(dsn)
	if err != nil {
		t.Fatalf("postgresql.New: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	a := newAPIOn(t, st, router.Options{})

	const pass = "Plain-Text-Password-42"
	if r := a.register("hashed_1", pass); r.code != http.StatusCreated {
		t.Fatalf("регистрация: %d %s", r.code, r.body)
	}
	// Тот же пароль у второго пользователя: из-за соли хеши должны различаться.
	if r := a.register("hashed_2", pass); r.code != http.StatusCreated {
		t.Fatalf("регистрация: %d %s", r.code, r.body)
	}

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	hashes := map[string]string{}
	rows, err := db.Query("SELECT login, password_hash FROM users")
	if err != nil {
		t.Fatalf("чтение users: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var login, hash string
		if err := rows.Scan(&login, &hash); err != nil {
			t.Fatal(err)
		}
		hashes[login] = hash
	}
	if len(hashes) != 2 {
		t.Fatalf("в таблице users %d строк, ожидали 2", len(hashes))
	}
	for login, h := range hashes {
		if strings.Contains(h, pass) || !strings.HasPrefix(h, "$2") {
			t.Errorf("у %s в базе не хеш bcrypt: %.10s...", login, h)
		}
	}
	if hashes["hashed_1"] == hashes["hashed_2"] {
		t.Error("одинаковые пароли дали одинаковые хеши: соль не применяется")
	}
}
