// Package router собирает маршрутизатор REST API. Им пользуются и сервер (cmd/short_url),
// и тесты: проверки идут через тот же набор обработчиков и промежуточных слоёв, что в работе.
package router

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"short_url/internal/http-server/handlers/auth/login"
	"short_url/internal/http-server/handlers/auth/register"
	"short_url/internal/http-server/handlers/redirect"
	urldelete "short_url/internal/http-server/handlers/url/delete"
	"short_url/internal/http-server/handlers/url/list"
	"short_url/internal/http-server/handlers/url/save"
	mwAuth "short_url/internal/http-server/middleware/auth"
	mwLogger "short_url/internal/http-server/middleware/logger"
	"short_url/internal/http-server/middleware/secure"
	"short_url/internal/lib/loginlimit"
)

// Storage — всё, что серверу нужно от хранилища (PostgreSQL или память в тестах).
// Если хранилище умеет ещё и save.KeyedURLSaver, включается защита от повторов Idempotency-Key.
type Storage interface {
	register.UserSaver
	login.UserProvider
	save.URLSaver
	list.OwnLister
	list.AllLister
	urldelete.URLDeleter
	redirect.URLGetter
}

// Tokens выдаёт и проверяет токены входа.
type Tokens interface {
	login.TokenIssuer
	mwAuth.TokenParser
}

// Options — необязательные настройки маршрутизатора.
type Options struct {
	// AccessLog включает построчный журнал запросов в стандартный вывод (в тестах не нужен).
	AccessLog bool
	// LoginMaxFails и LoginWindow: не более LoginMaxFails неудачных попыток входа под одним
	// логином за LoginWindow, затем ответ 429. Ноль - без ограничения.
	LoginMaxFails int
	LoginWindow   time.Duration
}

// New возвращает маршрутизатор со всеми адресами REST API (ЛР3, раздел G).
func New(log *slog.Logger, st Storage, tokens Tokens, opts Options) http.Handler {
	r := chi.NewRouter()

	r.Use(middleware.RequestID) // номер запроса для журнала
	if opts.AccessLog {
		r.Use(middleware.Logger)
	}
	r.Use(mwLogger.New(log))
	r.Use(middleware.Recoverer) // паника в обработчике не должна ронять сервер
	r.Use(middleware.URLFormat)
	r.Use(secure.Headers)

	var loginOpts []login.Option
	if opts.LoginMaxFails > 0 && opts.LoginWindow > 0 {
		loginOpts = append(loginOpts, login.WithLimiter(loginlimit.New(opts.LoginMaxFails, opts.LoginWindow)))
	}

	// Регистрация и вход - без токена.
	r.Post("/api/auth/register", register.New(log, st))
	r.Post("/api/auth/login", login.New(log, st, tokens, loginOpts...))

	// Остальное - только с токеном входа; права проверяет сам обработчик (401, 403).
	r.Group(func(r chi.Router) {
		r.Use(mwAuth.RequireAuth(tokens))
		r.Post("/api/links", save.New(log, st))
		r.Get("/api/links", list.New(log, st))
		r.Delete("/api/links/{alias}", urldelete.New(log, st))
		r.Get("/api/admin/links", list.NewAdmin(log, st))
	})

	// Переход по короткой ссылке открыт всем: BASE_URL/r/<код>.
	r.Get("/r/{alias}", redirect.New(log, st))

	return r
}
