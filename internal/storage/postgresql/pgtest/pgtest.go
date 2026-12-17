// Package pgtest — вспомогательный код для тестов на настоящей PostgreSQL.
//
// Тесты используют отдельную схему внутри тестовой базы: схема создаётся перед тестом и
// удаляется после него, поэтому рабочие данные не затрагиваются. Тестовая база задаётся
// переменной окружения TEST_DATABASE_URL (адрес вида postgres://user:pass@localhost:5432/short_url_test?sslmode=disable).
// Если переменная не задана, тесты на PostgreSQL пропускаются, а остальные работают с хранилищем в памяти.
package pgtest

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"net/url"
	"os"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// EnvVar — имя переменной окружения с адресом тестовой базы.
const EnvVar = "TEST_DATABASE_URL"

// Enabled сообщает, задана ли тестовая база.
func Enabled() bool { return os.Getenv(EnvVar) != "" }

// SchemaDSN создаёт отдельную схему в тестовой базе и возвращает адрес подключения, в котором
// search_path указывает на неё. По окончании теста схема удаляется. Если тестовая база не задана,
// тест пропускается.
func SchemaDSN(t testing.TB) string {
	t.Helper()
	base := os.Getenv(EnvVar)
	if base == "" {
		t.Skipf("не задана переменная %s: тест на настоящей PostgreSQL пропущен", EnvVar)
	}

	admin, err := sql.Open("pgx", base)
	if err != nil {
		t.Fatalf("открытие тестовой базы: %v", err)
	}
	if err := admin.Ping(); err != nil {
		_ = admin.Close()
		t.Fatalf("нет связи с тестовой базой (%s): %v", EnvVar, err)
	}

	var rnd [4]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		_ = admin.Close()
		t.Fatalf("rand: %v", err)
	}
	schema := "it_" + hex.EncodeToString(rnd[:]) // только буквы и цифры: в запрос подставляется безопасно
	if _, err := admin.Exec("CREATE SCHEMA " + schema); err != nil {
		_ = admin.Close()
		t.Fatalf("создание схемы %s: %v", schema, err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec("DROP SCHEMA " + schema + " CASCADE")
		_ = admin.Close()
	})

	u, err := url.Parse(base)
	if err != nil {
		t.Fatalf("%s должна быть адресом вида postgres://...: %v", EnvVar, err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}
