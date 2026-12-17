package save

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	rpce "short_url/internal/lib/api/response"
	"short_url/internal/lib/auth"
	"short_url/internal/lib/logger/sslog"
	"short_url/internal/lib/random"
	"short_url/internal/storage"
	"short_url/internal/validate"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/render"
)

type Request struct {
	URL   string `json:"url"`
	Alias string `json:"alias,omitempty"`
}

const (
	aliasLen     = 7       // длина кода, который выбирает система (FR-29)
	maxAttempts  = 3       // не более 3 попыток, если выбранный системой код занят (FR-69)
	maxBodyBytes = 1 << 15 // адрес до 2048 символов + запас
)

type Response struct {
	rpce.Response
	Alias string `json:"alias,omitempty"`
}

//go:generate go run github.com/vektra/mockery/v2@v2.53.7 --name=URLSaver
type URLSaver interface {
	SaveURL(urlToSave, alias string, ownerID int64) (int64, error)
}

// KeyedURLSaver — хранилище, которое умеет создать ссылку и запомнить ключ идемпотентности
// одной операцией (одна транзакция, ЛР3 C.2 и F.5). Если для пары (владелец, ключ) ссылка уже
// создана, возвращает её код и created=false. Обработчик пользуется этим, только если хранилище
// реализует интерфейс и в запросе есть заголовок Idempotency-Key.
type KeyedURLSaver interface {
	URLSaver
	SaveURLWithKey(urlToSave, alias string, ownerID int64, key string) (storedAlias string, created bool, err error)
}

const (
	// IdempotencyHeader — заголовок с ключом повтора; бот отправляет tg-<номер обновления Telegram> (ЛР3, G.1).
	IdempotencyHeader = "Idempotency-Key"
	// ReplayedHeader в ответе говорит, что это повтор прежнего запроса: новая ссылка не создавалась.
	ReplayedHeader = "Idempotent-Replayed"
	maxKeyLen      = 64
)

var errBadKey = errors.New("invalid Idempotency-Key")

// idempotencyKey читает ключ из заголовка: до 64 печатных символов ASCII без пробелов.
func idempotencyKey(r *http.Request) (string, error) {
	key := strings.TrimSpace(r.Header.Get(IdempotencyHeader))
	if key == "" {
		return "", nil
	}
	if len(key) > maxKeyLen {
		return "", errBadKey
	}
	for _, c := range key {
		if c < 0x21 || c > 0x7e {
			return "", errBadKey
		}
	}
	return key, nil
}

func New(log *slog.Logger, urlSav URLSaver) http.HandlerFunc {
	keyed, hasKeyed := urlSav.(KeyedURLSaver)

	return func(w http.ResponseWriter, r *http.Request) {
		const op = "short_url.internal.http-server.hanlers.url.save.New"

		log := log.With(
			slog.String("op", op),
			slog.String("request_id", middleware.GetReqID(r.Context())),
		)

		// Владелец берётся только из токена, а не из тела запроса (NFR-03, FR-32).
		claims, ok := auth.FromContext(r.Context())
		if !ok {
			fail(w, r, http.StatusUnauthorized, "unauthorized")
			return
		}

		key, err := idempotencyKey(r)
		if err != nil {
			fail(w, r, http.StatusBadRequest, err.Error())
			return
		}
		useKey := key != "" && hasKeyed

		var req Request
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		if err := render.DecodeJSON(r.Body, &req); err != nil {
			log.Info("error decode request", sslog.Err(err))
			fail(w, r, http.StatusBadRequest, "error decode request")
			return
		}

		if strings.TrimSpace(req.URL) == "" {
			fail(w, r, http.StatusBadRequest, "url is required")
			return
		}
		target, err := validate.URL(req.URL) // FR-25-27, NFR-08
		if err != nil {
			log.Info("invalid url", sslog.Err(err))
			fail(w, r, http.StatusBadRequest, err.Error())
			return
		}

		// store сохраняет ссылку: с ключом идемпотентности одной операцией, без ключа - как раньше.
		store := func(alias string) (stored string, created bool, err error) {
			if useKey {
				return keyed.SaveURLWithKey(target, alias, claims.UserID, key)
			}
			if _, err := urlSav.SaveURL(target, alias, claims.UserID); err != nil {
				return "", false, err
			}
			return alias, true, nil
		}

		// Свой код: проверяем формат (FR-64); занят -> 409 без повторов (FR-66).
		if req.Alias != "" {
			if err := validate.Alias(req.Alias); err != nil {
				log.Info("invalid alias", sslog.Err(err))
				fail(w, r, http.StatusBadRequest, err.Error())
				return
			}

			stored, created, err := store(req.Alias)
			if errors.Is(err, storage.ErrURLExists) {
				log.Info("alias already taken", slog.String("alias", req.Alias))
				fail(w, r, http.StatusConflict, "alias already taken")
				return
			}
			if err != nil {
				log.Error("failed to add url", sslog.Err(err))
				fail(w, r, http.StatusInternalServerError, "failed to add url")
				return
			}

			log.Info("url added", slog.String("alias", stored), slog.Bool("replayed", !created))
			responseOK(w, r, stored, !created)
			return
		}

		// Код выбирает система: при занятом коде пробуем другой, но не более maxAttempts раз (FR-69-71).
		for attempt := 1; attempt <= maxAttempts; attempt++ {
			alias := random.NewRandomString(aliasLen)

			stored, created, err := store(alias)
			if err == nil {
				log.Info("url added", slog.String("alias", stored), slog.Int("attempt", attempt), slog.Bool("replayed", !created))
				responseOK(w, r, stored, !created)
				return
			}
			if !errors.Is(err, storage.ErrURLExists) {
				log.Error("failed to add url", sslog.Err(err))
				fail(w, r, http.StatusInternalServerError, "failed to add url")
				return
			}
			log.Info("generated alias is taken", slog.Int("attempt", attempt))
		}

		log.Error("all generated aliases are taken")
		fail(w, r, http.StatusInternalServerError, "failed to generate unique alias")
	}
}

func fail(w http.ResponseWriter, r *http.Request, code int, msg string) {
	render.Status(r, code)
	render.JSON(w, r, rpce.Error(msg))
}

// responseOK отвечает кодом ссылки; replayed=true - это повтор прежнего запроса (заголовок Idempotent-Replayed).
func responseOK(w http.ResponseWriter, r *http.Request, alias string, replayed bool) {
	if replayed {
		w.Header().Set(ReplayedHeader, "true")
	}
	render.JSON(w, r, Response{
		Response: rpce.OK(),
		Alias:    alias,
	})
}
