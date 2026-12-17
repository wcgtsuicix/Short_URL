package redirect

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"short_url/internal/lib/logger/sslog"
	"short_url/internal/storage"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

//go:generate go run github.com/vektra/mockery/v2@v2.53.7 --name=URLGetter
type URLGetter interface {
	GetURL(alias string) (string, error)
}

const pageTemplate = `<!doctype html>
<html lang="ru">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>%s</title>
</head>
<body>
<h1>%s</h1>
<p>%s</p>
</body>
</html>
`

// writePage отдаёт простую HTML-страницу (тексты статические, подставлять в них ввод пользователя нельзя).
func writePage(w http.ResponseWriter, code int, title, text string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(fmt.Sprintf(pageTemplate, title, title, text)))
}

func New(log *slog.Logger, urlGet URLGetter) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		const op = "short_url.internal.http-server.handler.redirect"

		log := log.With(
			slog.String("op", op),
			slog.String("request_id", middleware.GetReqID(r.Context())),
		)

		notFound := func() {
			writePage(w, http.StatusNotFound, "Ссылка не найдена", "Такой короткой ссылки нет или она была удалена.")
		}

		alias := chi.URLParam(r, "alias")
		if alias == "" {
			log.Info("empty alias")
			notFound()
			return
		}

		resURL, err := urlGet.GetURL(alias)

		// Нет кода или ссылка удалена: страница «Ссылка не найдена», без перенаправления (FR-39).
		if errors.Is(err, storage.ErrURLNotFound) {
			log.Info("url not found", "alias", alias)
			notFound()
			return
		}
		if err != nil {
			log.Error("fail get url", sslog.Err(err))
			writePage(w, http.StatusInternalServerError, "Сервис временно недоступен", "Попробуйте открыть ссылку позже.")
			return
		}

		log.Info("got url", slog.String("alias", alias))

		http.Redirect(w, r, resURL, http.StatusFound)
	}
}
