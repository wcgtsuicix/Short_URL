// Package list — списки ссылок: «Мои ссылки» (FR-41-46) и «Все ссылки» для администратора (FR-53-56).
package list

import (
	"log/slog"
	"net/http"
	"strconv"
	"time"

	rpce "short_url/internal/lib/api/response"
	"short_url/internal/lib/auth"
	"short_url/internal/lib/logger/sslog"
	"short_url/internal/storage"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/render"
)

const (
	PageSize = 10     // FR-42
	maxPage  = 100000 // защита от огромного OFFSET
)

type OwnLister interface {
	ListLinksByOwner(ownerID int64, limit, offset int) ([]storage.Link, error)
}

type AllLister interface {
	ListAllLinks(limit, offset int) ([]storage.Link, error)
}

type Item struct {
	Alias     string    `json:"alias"`
	URL       string    `json:"url"`
	CreatedAt time.Time `json:"created_at"`
	Owner     string    `json:"owner,omitempty"` // только в списке администратора
}

type Response struct {
	rpce.Response
	Links   []Item `json:"links"`
	Page    int    `json:"page"`
	HasNext bool   `json:"has_next"` // «Далее» показывается, только если есть следующая страница (FR-43)
	HasPrev bool   `json:"has_prev"`
}

// New — GET /api/links?page=N: только ссылки вошедшего пользователя.
func New(log *slog.Logger, st OwnLister) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		const op = "short_url.internal.http-server.handlers.url.list.New"
		log := log.With(slog.String("op", op), slog.String("request_id", middleware.GetReqID(r.Context())))

		claims, ok := auth.FromContext(r.Context())
		if !ok {
			fail(w, r, http.StatusUnauthorized, "unauthorized")
			return
		}
		page, ok := parsePage(r)
		if !ok {
			fail(w, r, http.StatusBadRequest, "invalid page")
			return
		}

		links, err := st.ListLinksByOwner(claims.UserID, PageSize+1, (page-1)*PageSize)
		if err != nil {
			log.Error("failed to list links", sslog.Err(err))
			fail(w, r, http.StatusInternalServerError, "failed to list links")
			return
		}
		render.JSON(w, r, build(links, page, false))
	}
}

// NewAdmin — GET /api/admin/links?page=N: ссылки всех пользователей, только для администратора.
func NewAdmin(log *slog.Logger, st AllLister) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		const op = "short_url.internal.http-server.handlers.url.list.NewAdmin"
		log := log.With(slog.String("op", op), slog.String("request_id", middleware.GetReqID(r.Context())))

		claims, ok := auth.FromContext(r.Context())
		if !ok {
			fail(w, r, http.StatusUnauthorized, "unauthorized")
			return
		}
		// Проверка роли на сервере, а не только в кнопках бота (FR-54, NFR-03).
		if !claims.IsAdmin() {
			log.Info("admin list forbidden", slog.Int64("user_id", claims.UserID))
			fail(w, r, http.StatusForbidden, "forbidden")
			return
		}
		page, ok := parsePage(r)
		if !ok {
			fail(w, r, http.StatusBadRequest, "invalid page")
			return
		}

		links, err := st.ListAllLinks(PageSize+1, (page-1)*PageSize)
		if err != nil {
			log.Error("failed to list links", sslog.Err(err))
			fail(w, r, http.StatusInternalServerError, "failed to list links")
			return
		}
		render.JSON(w, r, build(links, page, true))
	}
}

func parsePage(r *http.Request) (int, bool) {
	v := r.URL.Query().Get("page")
	if v == "" {
		return 1, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > maxPage {
		return 0, false
	}
	return n, true
}

// build получает на одну запись больше страницы: так видно, есть ли следующая.
func build(links []storage.Link, page int, withOwner bool) Response {
	hasNext := len(links) > PageSize
	if hasNext {
		links = links[:PageSize]
	}
	items := make([]Item, 0, len(links))
	for _, l := range links {
		it := Item{Alias: l.Alias, URL: l.URL, CreatedAt: l.CreatedAt}
		if withOwner {
			it.Owner = l.OwnerLogin
		}
		items = append(items, it)
	}
	return Response{
		Response: rpce.OK(),
		Links:    items,
		Page:     page,
		HasNext:  hasNext,
		HasPrev:  page > 1,
	}
}

func fail(w http.ResponseWriter, r *http.Request, code int, msg string) {
	render.Status(r, code)
	render.JSON(w, r, rpce.Error(msg))
}
