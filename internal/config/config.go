// Package config читает настройки сервера: несекретные - из YAML-файла (CONFIG_PATH),
// секреты (пароль базы данных и секрет токенов) - только из переменных окружения,
// чтобы они не попадали в репозиторий (NFR-06, NFR-09, DEF-11). Переменная окружения
// важнее значения в файле.
package config

import (
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"strconv"
	"time"

	"github.com/ilyakaznacheev/cleanenv"
)

type Config struct {
	Env         string `yaml:"env" env:"APP_ENV" env-required:"true"`
	Storage     `yaml:"storage"`
	HTTPserver  `yaml:"http_server"`
	Auth        `yaml:"auth"`
	Security    `yaml:"security"`
	Idempotency `yaml:"idempotency"`
}

type Auth struct {
	// Секрет задаётся только переменной окружения JWT_SECRET. Минимум 32 символа.
	JWTSecret string        `yaml:"jwt_secret" env:"JWT_SECRET" env-required:"true"`
	TokenTTL  time.Duration `yaml:"token_ttl" env:"TOKEN_TTL" env-default:"60m"`
}

type Storage struct {
	Host     string `yaml:"host" env:"DB_HOST" env-default:"localhost"`
	Port     int    `yaml:"port" env:"DB_PORT" env-default:"5432"`
	User     string `yaml:"user" env:"DB_USER" env-default:"postgres"`
	Password string `yaml:"password" env:"DB_PASSWORD" env-required:"true"` // только из окружения
	Bdname   string `yaml:"bdname" env:"DB_NAME" env-default:"short_url"`
	Sslmode  string `yaml:"sslmode" env:"DB_SSLMODE" env-default:"disable"`
}

type HTTPserver struct {
	Address     string        `yaml:"address" env:"HTTP_ADDRESS" env-default:"localhost:8080"`
	Timeout     time.Duration `yaml:"timeout" env-default:"6s"`
	IdleTimeout time.Duration `yaml:"idle_timeout" env-default:"90s"`
}

// Security — ограничение неудачных попыток входа: не более LoginMaxFails за LoginWindow на логин.
// LoginMaxFails = 0 отключает ограничение.
type Security struct {
	LoginMaxFails int           `yaml:"login_max_fails" env:"LOGIN_MAX_FAILS" env-default:"5"`
	LoginWindow   time.Duration `yaml:"login_window" env:"LOGIN_WINDOW" env-default:"15m"`
}

// Idempotency — как долго хранятся ключи повтора (Telegram держит неполученные обновления
// не дольше суток, поэтому 48 часов, ЛР3 A.5) и как часто устаревшие ключи удаляются.
type Idempotency struct {
	KeyTTL          time.Duration `yaml:"key_ttl" env-default:"48h"`
	CleanupInterval time.Duration `yaml:"cleanup_interval" env-default:"1h"`
}

// DSN возвращает строку подключения к PostgreSQL. Логин и пароль экранируются, поэтому
// в пароле допустимы любые символы («@», «/», «:», «%»).
func (s Storage) DSN() string {
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(s.User, s.Password),
		Host:     net.JoinHostPort(s.Host, strconv.Itoa(s.Port)),
		Path:     "/" + s.Bdname,
		RawQuery: url.Values{"sslmode": {s.Sslmode}}.Encode(),
	}
	return u.String()
}

// Load читает настройки из YAML-файла и переменных окружения.
func Load(path string) (*Config, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("файл настроек %q: %w", path, err)
	}
	var cfg Config
	if err := cleanenv.ReadConfig(path, &cfg); err != nil {
		return nil, fmt.Errorf("чтение настроек: %w", err)
	}
	return &cfg, nil
}

// MustLoad читает настройки из файла CONFIG_PATH и завершает программу при ошибке.
// В сообщении об ошибке значения секретов не показываются.
func MustLoad() *Config {
	path := os.Getenv("CONFIG_PATH")
	if path == "" {
		log.Fatal("не задана переменная CONFIG_PATH (например, ./config/local.yaml)")
	}
	cfg, err := Load(path)
	if err != nil {
		log.Fatal(err)
	}
	return cfg
}
