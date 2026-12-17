package delete

import (
	"errors"
	"log/slog"
	"net/http"

	rpce "short_url/internal/lib/api/response"
	"short_url/internal/lib/auth"
	"short_url/internal/lib/logger/sslog"
	"short_url/internal/storage"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/render"
)

//go:generate go run github.com/vektra/mockery/v2@v2.53.7 --name=URLDeleter
type URLDeleter interface {
	DeleteURL(alias string, ownerID int64, isAdmin bool) error
}

func New(log *slog.Logger, urlDel URLDeleter) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		const op = "short_url.internal.http-server.handlers.url.delete.New"

		log := log.With(
			slog.String("op", op),
			slog.String("request_id", middleware.GetReqID(r.Context())),
		)

		claims, ok := auth.FromContext(r.Context())
		if !ok {
			render.Status(r, http.StatusUnauthorized)
			render.JSON(w, r, rpce.Error("unauthorized"))
			return
		}

		alias := chi.URLParam(r, "alias")
		if alias == "" {
			log.Info("empty alias")
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, rpce.Error("request invalid"))
			return
		}

		err := urlDel.DeleteURL(alias, claims.UserID, claims.IsAdmin())

		if errors.Is(err, storage.ErrForbidden) {
			log.Info("delete forbidden", slog.String("alias", alias), slog.Int64("user_id", claims.UserID))
			render.Status(r, http.StatusForbidden)
			render.JSON(w, r, rpce.Error("forbidden"))
			return
		}
		if errors.Is(err, storage.ErrURLNotFound) {
			log.Info("url not found", slog.String("alias", alias))
			render.Status(r, http.StatusNotFound)
			render.JSON(w, r, rpce.Error("url not found"))
			return
		}
		if err != nil {
			log.Error("failed to delete url", sslog.Err(err))
			render.Status(r, http.StatusInternalServerError)
			render.JSON(w, r, rpce.Error("failed to delete url"))
			return
		}

		log.Info("url deleted", slog.String("alias", alias))

		render.JSON(w, r, rpce.OK())
	}
}
