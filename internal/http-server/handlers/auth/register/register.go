package register

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/render"

	rpce "short_url/internal/lib/api/response"
	"short_url/internal/lib/auth"
	"short_url/internal/lib/logger/sslog"
	"short_url/internal/storage"
	"short_url/internal/validate"
)

// Поля role в запросе нет намеренно: роль «admin» через регистрацию получить нельзя (NFR-07).
type Request struct {
	Login    string `json:"login"`
	Password string `json:"password"`
}

//go:generate go run github.com/vektra/mockery/v2@v2.53.7 --name=UserSaver
type UserSaver interface {
	SaveUser(login, passwordHash string) (int64, error)
}

func New(log *slog.Logger, users UserSaver) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		const op = "short_url.internal.http-server.handlers.auth.register.New"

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

		// Пароль и его хеш в журнал не пишем (NFR-06).
		if err := validate.Login(req.Login); err != nil {
			fail(w, r, http.StatusBadRequest, err.Error())
			return
		}
		if err := validate.Password(req.Password); err != nil {
			fail(w, r, http.StatusBadRequest, err.Error())
			return
		}

		hash, err := auth.HashPassword(req.Password)
		if err != nil {
			log.Error("failed to hash password", sslog.Err(err))
			fail(w, r, http.StatusInternalServerError, "failed to register")
			return
		}

		id, err := users.SaveUser(req.Login, hash)
		if errors.Is(err, storage.ErrUserExists) {
			log.Info("login already taken", slog.String("login", req.Login))
			fail(w, r, http.StatusConflict, "login already taken")
			return
		}
		if err != nil {
			log.Error("failed to save user", sslog.Err(err))
			fail(w, r, http.StatusInternalServerError, "failed to register")
			return
		}

		log.Info("user registered", slog.Int64("id", id))
		render.Status(r, http.StatusCreated)
		render.JSON(w, r, rpce.OK())
	}
}

func fail(w http.ResponseWriter, r *http.Request, code int, msg string) {
	render.Status(r, code)
	render.JSON(w, r, rpce.Error(msg))
}
