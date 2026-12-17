package config

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Настройки без секретов - как в config/local.yaml в репозитории.
const yamlNoSecrets = `
env: "local"
storage:
  host: "dbhost"
  port: 5433
  user: "app"
  bdname: "short_url"
  sslmode: "disable"
http_server:
  address: "localhost:8080"
  timeout: 4s
`

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "cfg.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// DEF-11, NFR-06: секреты берутся только из окружения.
func TestSecretsComeFromEnvironment(t *testing.T) {
	t.Setenv("DB_PASSWORD", "s3cret-db")
	t.Setenv("JWT_SECRET", strings.Repeat("j", 40))

	cfg, err := Load(writeConfig(t, yamlNoSecrets))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Password != "s3cret-db" || cfg.JWTSecret != strings.Repeat("j", 40) {
		t.Error("пароль БД и секрет токенов должны прийти из переменных окружения")
	}
	if cfg.Host != "dbhost" || cfg.Port != 5433 || cfg.User != "app" || cfg.Timeout != 4*time.Second {
		t.Errorf("несекретные настройки должны прийти из файла: %+v", cfg.Storage)
	}
}

func TestMissingSecretsAreRejected(t *testing.T) {
	for _, name := range []string{"DB_PASSWORD", "JWT_SECRET"} {
		t.Setenv("DB_PASSWORD", "x-password")
		t.Setenv("JWT_SECRET", strings.Repeat("j", 40))
		t.Setenv(name, "")
		os.Unsetenv(name)
		if _, err := Load(writeConfig(t, yamlNoSecrets)); err == nil {
			t.Errorf("без %s настройки не должны загружаться", name)
		}
	}
}

func TestEnvironmentOverridesFile(t *testing.T) {
	t.Setenv("DB_PASSWORD", "x-password")
	t.Setenv("JWT_SECRET", strings.Repeat("j", 40))
	t.Setenv("DB_HOST", "otherhost")
	cfg, err := Load(writeConfig(t, yamlNoSecrets))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Host != "otherhost" {
		t.Errorf("DB_HOST важнее значения в файле: получили %q", cfg.Host)
	}
}

func TestDefaults(t *testing.T) {
	t.Setenv("DB_PASSWORD", "x-password")
	t.Setenv("JWT_SECRET", strings.Repeat("j", 40))
	cfg, err := Load(writeConfig(t, "env: \"local\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LoginMaxFails != 5 || cfg.LoginWindow != 15*time.Minute {
		t.Errorf("ограничение входа по умолчанию: %d за %v, ожидали 5 за 15m", cfg.LoginMaxFails, cfg.LoginWindow)
	}
	if cfg.KeyTTL != 48*time.Hour || cfg.CleanupInterval != time.Hour {
		t.Errorf("ключи повтора: %v и %v, ожидали 48h и 1h", cfg.KeyTTL, cfg.CleanupInterval)
	}
	if cfg.TokenTTL != 60*time.Minute {
		t.Errorf("срок токена %v, ожидали 60m", cfg.TokenTTL)
	}
}

// Пароль со спецсимволами не ломает строку подключения.
func TestDSNEscapesCredentials(t *testing.T) {
	s := Storage{Host: "localhost", Port: 5432, User: "us er", Password: "p@ss/w:rd%1", Bdname: "short_url", Sslmode: "disable"}
	u, err := url.Parse(s.DSN())
	if err != nil {
		t.Fatalf("DSN не разбирается: %v", err)
	}
	pass, _ := u.User.Password()
	if u.User.Username() != "us er" || pass != "p@ss/w:rd%1" || u.Host != "localhost:5432" || u.Path != "/short_url" || u.Query().Get("sslmode") != "disable" {
		t.Errorf("DSN разобран неверно: %v", u)
	}
}

func TestMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "nope.yaml")); err == nil {
		t.Error("для несуществующего файла нужна ошибка")
	}
}
