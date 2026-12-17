package list_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"short_url/internal/http-server/handlers/url/list"
	"short_url/internal/lib/auth"
	"short_url/internal/lib/logger/handlers/slogdiscard"
	"short_url/internal/storage"
)

type fakeStore struct {
	links               []storage.Link
	err                 error
	gotOwner            int64
	gotLimit, gotOffset int
	calls               int
}

func (f *fakeStore) ListLinksByOwner(owner int64, limit, offset int) ([]storage.Link, error) {
	f.calls++
	f.gotOwner, f.gotLimit, f.gotOffset = owner, limit, offset
	return f.page(limit, offset)
}

func (f *fakeStore) ListAllLinks(limit, offset int) ([]storage.Link, error) {
	f.calls++
	f.gotLimit, f.gotOffset = limit, offset
	return f.page(limit, offset)
}

func (f *fakeStore) page(limit, offset int) ([]storage.Link, error) {
	if f.err != nil {
		return nil, f.err
	}
	if offset >= len(f.links) {
		return nil, nil
	}
	end := offset + limit
	if end > len(f.links) {
		end = len(f.links)
	}
	return f.links[offset:end], nil
}

func mk(n int) []storage.Link {
	out := make([]storage.Link, n)
	for i := range out {
		out[i] = storage.Link{
			Alias:      fmt.Sprintf("code%02d", i),
			URL:        "https://example.org/" + fmt.Sprint(i),
			CreatedAt:  time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			OwnerLogin: "anna",
		}
	}
	return out
}

func call(h http.HandlerFunc, target string, c *auth.Claims) (*httptest.ResponseRecorder, list.Response) {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if c != nil {
		req = req.WithContext(auth.WithClaims(req.Context(), *c))
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	var resp list.Response
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	return rr, resp
}

var user = &auth.Claims{UserID: 7, Login: "anna", Role: auth.RoleUser}
var admin = &auth.Claims{UserID: 1, Login: "root", Role: auth.RoleAdmin}

func TestListWithoutAuth(t *testing.T) {
	f := &fakeStore{}
	rr, _ := call(list.New(slogdiscard.NewDiscardLog(), f), "/api/links", nil)
	require.Equal(t, http.StatusUnauthorized, rr.Code)
	require.Zero(t, f.calls)
}

// FR-46: запрашиваются ссылки владельца из токена, а не из запроса.
func TestListUsesOwnerFromToken(t *testing.T) {
	f := &fakeStore{links: mk(3)}
	rr, resp := call(list.New(slogdiscard.NewDiscardLog(), f), "/api/links?owner_id=99", user)
	require.Equal(t, http.StatusOK, rr.Code)
	require.Equal(t, int64(7), f.gotOwner)
	require.Len(t, resp.Links, 3)
	require.False(t, resp.HasNext)
	require.False(t, resp.HasPrev)
	require.NotContains(t, rr.Body.String(), `"owner"`, "в «Моих ссылках» логин владельца не нужен")
}

// FR-45: пустой список — пустой массив, а не null.
func TestListEmptyIsArray(t *testing.T) {
	rr, _ := call(list.New(slogdiscard.NewDiscardLog(), &fakeStore{}), "/api/links", user)
	require.Equal(t, http.StatusOK, rr.Code)
	require.Contains(t, rr.Body.String(), `"links":[]`)
}

// FR-42, FR-43: по 10 на странице, «Далее» только если есть следующая, «Назад» только со 2-й.
func TestListPaging(t *testing.T) {
	cases := []struct {
		total, page int
		wantLen     int
		next, prev  bool
	}{
		{10, 1, 10, false, false},
		{11, 1, 10, true, false},
		{11, 2, 1, false, true},
		{25, 2, 10, true, true},
		{25, 3, 5, false, true},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("total=%d page=%d", c.total, c.page), func(t *testing.T) {
			f := &fakeStore{links: mk(c.total)}
			rr, resp := call(list.New(slogdiscard.NewDiscardLog(), f), fmt.Sprintf("/api/links?page=%d", c.page), user)
			require.Equal(t, http.StatusOK, rr.Code)
			require.Len(t, resp.Links, c.wantLen)
			require.Equal(t, c.next, resp.HasNext)
			require.Equal(t, c.prev, resp.HasPrev)
			require.Equal(t, c.page, resp.Page)
			require.Equal(t, (c.page-1)*10, f.gotOffset)
		})
	}
}

func TestListInvalidPage(t *testing.T) {
	for _, p := range []string{"0", "-1", "abc", "1.5", "99999999999"} {
		t.Run(p, func(t *testing.T) {
			f := &fakeStore{}
			rr, _ := call(list.New(slogdiscard.NewDiscardLog(), f), "/api/links?page="+p, user)
			require.Equal(t, http.StatusBadRequest, rr.Code)
			require.Zero(t, f.calls)
		})
	}
}

func TestListStorageErrorHidden(t *testing.T) {
	f := &fakeStore{err: errors.New("pq: relation url does not exist")}
	rr, _ := call(list.New(slogdiscard.NewDiscardLog(), f), "/api/links", user)
	require.Equal(t, http.StatusInternalServerError, rr.Code)
	require.NotContains(t, rr.Body.String(), "relation")
}

// FR-54, FR-74: обычному пользователю «Все ссылки» недоступны, данные не запрашиваются.
func TestAdminListForbiddenForUser(t *testing.T) {
	f := &fakeStore{links: mk(3)}
	rr, resp := call(list.NewAdmin(slogdiscard.NewDiscardLog(), f), "/api/admin/links", user)
	require.Equal(t, http.StatusForbidden, rr.Code)
	require.Zero(t, f.calls)
	require.Empty(t, resp.Links)
}

func TestAdminListWithoutAuth(t *testing.T) {
	f := &fakeStore{}
	rr, _ := call(list.NewAdmin(slogdiscard.NewDiscardLog(), f), "/api/admin/links", nil)
	require.Equal(t, http.StatusUnauthorized, rr.Code)
	require.Zero(t, f.calls)
}

// FR-55: администратор видит ссылки всех с логином владельца; пароли и токены не отдаются (FR-56).
func TestAdminListShowsOwners(t *testing.T) {
	f := &fakeStore{links: mk(12)}
	rr, resp := call(list.NewAdmin(slogdiscard.NewDiscardLog(), f), "/api/admin/links?page=1", admin)
	require.Equal(t, http.StatusOK, rr.Code)
	require.Len(t, resp.Links, 10)
	require.True(t, resp.HasNext)
	require.Equal(t, "anna", resp.Links[0].Owner)
	require.NotContains(t, rr.Body.String(), "password")
	require.NotContains(t, rr.Body.String(), "token")
}
