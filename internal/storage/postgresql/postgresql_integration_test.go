package postgresql_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"short_url/internal/storage"
	"short_url/internal/storage/postgresql"
	"short_url/internal/storage/postgresql/pgtest"
)

// Интеграционные тесты на настоящей PostgreSQL. Нужна тестовая база в переменной окружения
// TEST_DATABASE_URL (см. README); каждый тест работает в отдельной схеме, которая удаляется
// после теста. Без переменной тесты пропускаются.

func newStorage(t *testing.T) (*postgresql.Storage, string) {
	t.Helper()
	dsn := pgtest.SchemaDSN(t)
	st, err := postgresql.New(dsn)
	if err != nil {
		t.Fatalf("postgresql.New: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, dsn
}

func mustUser(t *testing.T, st *postgresql.Storage, login string) int64 {
	t.Helper()
	id, err := st.SaveUser(login, "$2a$10$hash-of-"+login)
	if err != nil {
		t.Fatalf("SaveUser(%s): %v", login, err)
	}
	return id
}

// FR-07-09, FR-16: логин уникален без учёта регистра, роль по умолчанию - «пользователь».
func TestUsers(t *testing.T) {
	st, _ := newStorage(t)
	id := mustUser(t, st, "Anna_K")

	if _, err := st.SaveUser("ANNA_k", "other-hash"); !errors.Is(err, storage.ErrUserExists) {
		t.Errorf("тот же логин в другом регистре: %v, ожидали ErrUserExists", err)
	}
	u, err := st.GetUserByLogin("anna_K")
	if err != nil || u.ID != id || u.Login != "Anna_K" || u.Role != "user" {
		t.Errorf("GetUserByLogin: %+v, %v", u, err)
	}
	if _, err := st.GetUserByLogin("nobody_1"); !errors.Is(err, storage.ErrUserNotFound) {
		t.Errorf("несуществующий логин: %v, ожидали ErrUserNotFound", err)
	}

	if err := st.SetUserRole("anna_k", "admin"); err != nil {
		t.Fatalf("SetUserRole: %v", err)
	}
	if u, _ := st.GetUserByLogin("Anna_K"); u.Role != "admin" {
		t.Errorf("роль после назначения: %q", u.Role)
	}
	if err := st.SetUserRole("anna_k", "root"); err == nil {
		t.Error("роль вне списка (user, admin) не должна сохраняться")
	}
	if err := st.SetUserRole("nobody_1", "admin"); !errors.Is(err, storage.ErrUserNotFound) {
		t.Errorf("роль несуществующему: %v", err)
	}
}

// NFR-08: строки вида «SQL-инъекция» остаются обычными данными: запросы параметризованы.
func TestInjectionStringsAreData(t *testing.T) {
	st, _ := newStorage(t)
	evil := `o'brien"; DROP TABLE users; --`
	mustUser(t, st, evil)

	u, err := st.GetUserByLogin(evil)
	if err != nil || u.Login != evil {
		t.Fatalf("логин со специальными символами не найден: %+v, %v", u, err)
	}
	if _, err := st.GetUserByLogin(`' OR '1'='1`); !errors.Is(err, storage.ErrUserNotFound) {
		t.Errorf("поиск по «' OR '1'='1»: %v, ожидали ErrUserNotFound", err)
	}
	// Таблица на месте и работает.
	if _, err := st.SaveUser("after_1", "hash"); err != nil {
		t.Errorf("после «инъекции» таблица users недоступна: %v", err)
	}
	if _, err := st.GetURL(`x' OR '1'='1`); !errors.Is(err, storage.ErrURLNotFound) {
		t.Errorf("GetURL с кавычкой: %v, ожидали ErrURLNotFound", err)
	}
}

// FR-30, FR-39, FR-49-52, NFR-11: мягкое удаление, права и неповторное использование кодов.
func TestLinkLifecycle(t *testing.T) {
	st, _ := newStorage(t)
	owner, other := mustUser(t, st, "owner_1"), mustUser(t, st, "other_1")
	admin := mustUser(t, st, "boss_1")

	if _, err := st.SaveURL("https://example.org/a", "docs-2026", owner); err != nil {
		t.Fatalf("SaveURL: %v", err)
	}
	if _, err := st.SaveURL("https://example.org/b", "docs-2026", other); !errors.Is(err, storage.ErrURLExists) {
		t.Errorf("занятый код: %v, ожидали ErrURLExists", err)
	}
	if _, err := st.SaveURL("https://example.org/c", "Docs-2026", other); err != nil {
		t.Errorf("регистр кода важен, Docs-2026 свободен: %v", err)
	}
	if got, err := st.GetURL("docs-2026"); err != nil || got != "https://example.org/a" {
		t.Errorf("GetURL: %q, %v", got, err)
	}

	if err := st.DeleteURL("docs-2026", other, false); !errors.Is(err, storage.ErrForbidden) {
		t.Errorf("чужая ссылка: %v, ожидали ErrForbidden", err)
	}
	if _, err := st.GetURL("docs-2026"); err != nil {
		t.Errorf("отказ в удалении не должен удалять ссылку: %v", err)
	}
	if err := st.DeleteURL("docs-2026", owner, false); err != nil {
		t.Fatalf("удаление владельцем: %v", err)
	}
	if err := st.DeleteURL("docs-2026", owner, false); !errors.Is(err, storage.ErrURLNotFound) {
		t.Errorf("повторное удаление: %v, ожидали ErrURLNotFound", err)
	}
	if _, err := st.GetURL("docs-2026"); !errors.Is(err, storage.ErrURLNotFound) {
		t.Errorf("удалённая ссылка: %v, ожидали ErrURLNotFound", err)
	}
	// Код удалённой ссылки остаётся занятым.
	if _, err := st.SaveURL("https://example.org/d", "docs-2026", other); !errors.Is(err, storage.ErrURLExists) {
		t.Errorf("код удалённой ссылки выдан повторно: %v", err)
	}
	// Администратор удаляет чужую ссылку.
	if err := st.DeleteURL("Docs-2026", admin, true); err != nil {
		t.Errorf("удаление администратором: %v", err)
	}
	if err := st.DeleteURL("no-such-code", owner, false); !errors.Is(err, storage.ErrURLNotFound) {
		t.Errorf("неизвестный код: %v, ожидали ErrURLNotFound", err)
	}
}

// FR-41-46, FR-55: списки - только неудалённые ссылки, новые первыми, постранично, со своим владельцем.
func TestListing(t *testing.T) {
	st, _ := newStorage(t)
	a, b := mustUser(t, st, "anna_k"), mustUser(t, st, "bob_2")
	for i := 1; i <= 25; i++ {
		if _, err := st.SaveURL(fmt.Sprintf("https://example.org/%d", i), fmt.Sprintf("a%02d", i), a); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond) // разное время создания: порядок «новые первыми» однозначен
	}
	if _, err := st.SaveURL("https://example.org/bob", "bob-only", b); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteURL("a25", a, false); err != nil { // удалённая в списке не показывается
		t.Fatal(err)
	}

	p1, err := st.ListLinksByOwner(a, 10, 0)
	if err != nil || len(p1) != 10 || p1[0].Alias != "a24" || p1[9].Alias != "a15" {
		t.Fatalf("страница 1: %d ссылок, первая %v, ошибка %v", len(p1), p1, err)
	}
	p3, _ := st.ListLinksByOwner(a, 10, 20)
	if len(p3) != 4 {
		t.Errorf("страница 3: %d ссылок, ожидали 4 (24 неудалённых)", len(p3))
	}
	for _, l := range append(p1, p3...) {
		if l.Alias == "bob-only" || l.Alias == "a25" {
			t.Errorf("в списке Анны лишняя ссылка %s", l.Alias)
		}
	}
	if got, _ := st.ListLinksByOwner(a, 10, 100); len(got) != 0 {
		t.Errorf("страница за пределами списка: %d ссылок", len(got))
	}

	all, err := st.ListAllLinks(100, 0)
	if err != nil || len(all) != 25 { // 24 Анны и 1 Боба
		t.Fatalf("все ссылки: %d, %v; ожидали 25", len(all), err)
	}
	if all[0].Alias != "bob-only" || all[0].OwnerLogin != "bob_2" {
		t.Errorf("первой должна быть самая новая ссылка с логином владельца: %+v", all[0])
	}
}

// FR-37, NFR-10: повтор с тем же ключом не создаёт ссылку; ключи разных владельцев не пересекаются.
func TestIdempotencyKey(t *testing.T) {
	st, _ := newStorage(t)
	a, b := mustUser(t, st, "anna_k"), mustUser(t, st, "bob_2")

	alias, created, err := st.SaveURLWithKey("https://example.org/a", "first-1", a, "tg-1001")
	if err != nil || !created || alias != "first-1" {
		t.Fatalf("первый запрос: %q, created=%v, %v", alias, created, err)
	}
	alias, created, err = st.SaveURLWithKey("https://example.org/a", "second-1", a, "tg-1001")
	if err != nil || created || alias != "first-1" {
		t.Errorf("повтор: %q, created=%v, %v; ожидали first-1 и created=false", alias, created, err)
	}
	if list, _ := st.ListLinksByOwner(a, 10, 0); len(list) != 1 {
		t.Errorf("после повтора у Анны %d ссылок, ожидали 1", len(list))
	}
	if _, err := st.GetURL("second-1"); !errors.Is(err, storage.ErrURLNotFound) {
		t.Errorf("при повторе не должна появляться вторая ссылка: %v", err)
	}
	if alias, created, err = st.SaveURLWithKey("https://example.org/b", "bob-1", b, "tg-1001"); err != nil || !created || alias != "bob-1" {
		t.Errorf("тот же ключ у другого владельца: %q, created=%v, %v", alias, created, err)
	}
}

// Занятый код при сохранении по ключу откатывается целиком: ключ не запоминается, повтор с новым кодом проходит.
func TestIdempotencyKeyRollbackOnTakenAlias(t *testing.T) {
	st, _ := newStorage(t)
	a, b := mustUser(t, st, "anna_k"), mustUser(t, st, "bob_2")
	if _, err := st.SaveURL("https://example.org/b", "taken-1", b); err != nil {
		t.Fatal(err)
	}

	if _, _, err := st.SaveURLWithKey("https://example.org/a", "taken-1", a, "tg-2001"); !errors.Is(err, storage.ErrURLExists) {
		t.Fatalf("занятый код: %v, ожидали ErrURLExists", err)
	}
	alias, created, err := st.SaveURLWithKey("https://example.org/a", "free-1", a, "tg-2001")
	if err != nil || !created || alias != "free-1" {
		t.Errorf("после отката ключ должен быть свободен: %q, created=%v, %v", alias, created, err)
	}
}

// NFR-11: 20 одновременных запросов с одним ключом создают ровно одну ссылку.
func TestIdempotencyKeyConcurrent(t *testing.T) {
	st, _ := newStorage(t)
	owner := mustUser(t, st, "anna_k")

	const n = 20
	type result struct {
		alias   string
		created bool
		err     error
	}
	results := make([]result, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			alias := fmt.Sprintf("race-%02d", i) // у каждого запроса свой код: конфликт только по ключу
			a, c, err := st.SaveURLWithKey("https://example.org/race", alias, owner, "tg-3001")
			results[i] = result{a, c, err}
		}(i)
	}
	wg.Wait()

	created, winner := 0, ""
	for i, r := range results {
		if r.err != nil {
			t.Fatalf("запрос %d: %v", i, r.err)
		}
		if r.created {
			created++
			winner = r.alias
		}
	}
	if created != 1 {
		t.Fatalf("создали ссылку %d запросов, ожидали ровно 1", created)
	}
	for i, r := range results {
		if r.alias != winner {
			t.Errorf("запрос %d вернул %q, ожидали %q", i, r.alias, winner)
		}
	}
	if list, _ := st.ListLinksByOwner(owner, 100, 0); len(list) != 1 {
		t.Errorf("в базе %d ссылок, ожидали 1: проигравшие запросы должны откатываться", len(list))
	}
}

// ЛР3, A.5: устаревшие ключи удаляются, свежие остаются.
func TestExpiredIdempotencyKeysAreDeleted(t *testing.T) {
	st, _ := newStorage(t)
	owner := mustUser(t, st, "anna_k")
	if _, _, err := st.SaveURLWithKey("https://example.org/a", "key-1", owner, "tg-4001"); err != nil {
		t.Fatal(err)
	}

	if n, err := st.DeleteExpiredIdempotencyKeys(48 * time.Hour); err != nil || n != 0 {
		t.Errorf("свежий ключ: удалено %d, %v; ожидали 0", n, err)
	}
	time.Sleep(20 * time.Millisecond)
	if n, err := st.DeleteExpiredIdempotencyKeys(time.Millisecond); err != nil || n != 1 {
		t.Errorf("устаревший ключ: удалено %d, %v; ожидали 1", n, err)
	}
	// Ключа больше нет: тот же ключ создаёт новую ссылку.
	alias, created, err := st.SaveURLWithKey("https://example.org/a", "key-2", owner, "tg-4001")
	if err != nil || !created || alias != "key-2" {
		t.Errorf("после очистки: %q, created=%v, %v", alias, created, err)
	}
}

// NFR-10, AT-13: после перезапуска (новое подключение к той же базе) пользователи, ссылки и ключи сохранены.
func TestDataSurvivesReconnect(t *testing.T) {
	st, dsn := newStorage(t)
	owner := mustUser(t, st, "anna_k")
	if _, _, err := st.SaveURLWithKey("https://example.org/keep", "keep-1", owner, "tg-5001"); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	again, err := postgresql.New(dsn) // «перезапуск сервера»: схема не пересоздаётся, данные на месте
	if err != nil {
		t.Fatalf("повторное подключение: %v", err)
	}
	t.Cleanup(func() { _ = again.Close() })

	if u, err := again.GetUserByLogin("anna_k"); err != nil || u.ID != owner {
		t.Errorf("пользователь после перезапуска: %+v, %v", u, err)
	}
	if got, err := again.GetURL("keep-1"); err != nil || got != "https://example.org/keep" {
		t.Errorf("ссылка после перезапуска: %q, %v", got, err)
	}
	if alias, created, err := again.SaveURLWithKey("https://example.org/keep", "other-1", owner, "tg-5001"); err != nil || created || alias != "keep-1" {
		t.Errorf("ключ после перезапуска: %q, created=%v, %v", alias, created, err)
	}
}
