package redirect_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"short_url/internal/storage"
)

// FR-39: нет кода или ссылка удалена — страница «Ссылка не найдена», без перенаправления.
func TestRedirectNotFoundPage(t *testing.T) {
	g := &getterStub{err: storage.ErrURLNotFound}
	rr := serve(g, "/nope")

	require.Equal(t, http.StatusNotFound, rr.Code)
	require.True(t, strings.HasPrefix(rr.Header().Get("Content-Type"), "text/html"))
	require.Contains(t, rr.Body.String(), "Ссылка не найдена")
	require.Empty(t, rr.Header().Get("Location"))
	require.NotContains(t, rr.Body.String(), "nope", "введённый код в страницу не подставляется")
}

// FR-60: сбой хранилища — не «не найдена» (404) и не перенаправление.
func TestRedirectStorageFailurePage(t *testing.T) {
	g := &getterStub{err: errors.New("pq: password authentication failed")}
	rr := serve(g, "/docs-2026")

	require.Equal(t, http.StatusInternalServerError, rr.Code)
	require.Empty(t, rr.Header().Get("Location"))
	require.NotContains(t, rr.Body.String(), "password")
	require.NotContains(t, rr.Body.String(), "Ссылка не найдена")
}

func TestRedirectSuccessIs302(t *testing.T) {
	g := &getterStub{url: "https://example.org/a?b=1#c"}
	rr := serve(g, "/abc")
	require.Equal(t, http.StatusFound, rr.Code)
	require.Equal(t, "https://example.org/a?b=1#c", rr.Header().Get("Location"))
}
