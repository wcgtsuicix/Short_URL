package login

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/render"

	rpce "short_url/internal/lib/api/response"
	"short_url/internal/lib/auth"
	"short_url/internal/lib/logger/sslog"
	"short_url/internal/storage"
)

type Request struct {
	Login    string `json:"login"`
	Password string `json:"password"`
}

type Response struct {
	rpce.Response
	Token     string `json:"token,omitempty"`
	ExpiresIn int64  `json:"expires_in,omitempty"` // секунд до окончания токена
}

//go:generate go run github.com/vektra/mockery/v2@v2.53.7 --name=UserProvider
type UserProvider interface {
	GetUserByLogin(login string) (storage.User, error)
}

type TokenIssuer interface {
	Issue(c auth.Claims) (string, time.Time, error)
}

const (
	msgInvalidCreds = "invalid login or password" // одинаково для обоих случаев (FR-18)
	msgTooMany      = "too many failed login attempts, try again later"
)

// Limiter ограничивает число неудачных попыток входа под одним логином (см. пакет loginlimit).
type Limiter interface {
	Allow(login string) (ok bool, retryAfter time.Duration)
	Fail(login string)
	Reset(login string)
}

type noLimiter struct{}

func (noLimiter) Allow(string) (bool, time.Duration) { return true, 0 }
func (noLimiter) Fail(string)                        {}
func (noLimiter) Reset(string)                       {}

// Option настраивает обработчик входа.
type Option func(*options)

type options struct{ limiter Limiter }

// WithLimiter включает ограничение попыток входа: после исчерпания лимита ответ 429 с заголовком Retry-After.
func WithLimiter(l Limiter) Option { return func(o *options) { o.limiter = l } }

// Хеш для сравнения, когда логина нет: время ответа не выдаёт, существует ли логин.
var dummyHash, _ = auth.HashPassword("dummy-password-for-timing")

func New(log *slog.Logger, users UserProvider, tokens TokenIssuer, opts ...Option) http.HandlerFunc {
	o := options{limiter: noLimiter{}}
	for _, opt := range opts {
		opt(&o)
	}
	lim := o.limiter

	return func(w http.ResponseWriter, r *http.Request) {
		const op = "short_url.internal.http-server.handlers.auth.login.New"

		log := log.With(
			slog.String("op", op),
			slog.String("request_id", middleware.GetReqID(r.Context())),
		)

		var req Request
		r.Body = http.MaxBytesReader(w, r.Body, 1<<14)
		if err := render.DecodeJSON(r.Body, &req); err != nil {
			log.Info("error decode request")
			fail(w, r, http.StatusBadRequest, "error decode request")
			return
		}
		if req.Login == "" || req.Password == "" {
			fail(w, r, http.StatusBadRequest, "login and password are required")
			return
		}

		// Лимит проверяется до обращения к базе и до хеширования: перебор не должен нагружать сервер.
		if ok, wait := lim.Allow(req.Login); !ok {
			secs := int(wait.Round(time.Second).Seconds())
			if secs < 1 {
				secs = 1
			}
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			log.Info("login blocked: too many failed attempts")
			fail(w, r, http.StatusTooManyRequests, msgTooMany)
			return
		}

		u, err := users.GetUserByLogin(req.Login)
		if errors.Is(err, storage.ErrUserNotFound) {
			auth.CheckPassword(dummyHash, req.Password)
			lim.Fail(req.Login) // несуществующий логин считается так же, как неверный пароль (FR-18)
			log.Info("login failed")
			fail(w, r, http.StatusUnauthorized, msgInvalidCreds)
			return
		}
		if err != nil {
			log.Error("failed to get user", sslog.Err(err))
			fail(w, r, http.StatusInternalServerError, "internal error")
			return
		}

		if !auth.CheckPassword(u.PasswordHash, req.Password) {
			lim.Fail(req.Login)
			log.Info("login failed", slog.Int64("user_id", u.ID))
			fail(w, r, http.StatusUnauthorized, msgInvalidCreds)
			return
		}

		token, exp, err := tokens.Issue(auth.Claims{UserID: u.ID, Login: u.Login, Role: auth.Role(u.Role)})
		if err != nil {
			log.Error("failed to issue token", sslog.Err(err))
			fail(w, r, http.StatusInternalServerError, "internal error")
			return
		}

		lim.Reset(req.Login)
		log.Info("user logged in", slog.Int64("user_id", u.ID))
		render.JSON(w, r, Response{
			Response:  rpce.OK(),
			Token:     token,
			ExpiresIn: int64(time.Until(exp).Seconds()),
		})
	}
}

func fail(w http.ResponseWriter, r *http.Request, code int, msg string) {
	render.Status(r, code)
	render.JSON(w, r, rpce.Error(msg))
}
