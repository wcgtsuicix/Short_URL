package redirect_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"short_url/internal/http-server/handlers/redirect"
	"short_url/internal/lib/logger/handlers/slogdiscard"

	"github.com/go-chi/chi/v5"
)

// getterStub — заглушка хранилища (URLGetter), запоминает, какой код у неё спросили.
type getterStub struct {
	url   string
	err   error
	alias string
	calls int
}

func (g *getterStub) GetURL(alias string) (string, error) {
	g.calls++
	g.alias = alias
	return g.url, g.err
}

func serve(g *getterStub, path string) *httptest.ResponseRecorder {
	r := chi.NewRouter()
	r.Get("/{alias}", redirect.New(slogdiscard.NewDiscardLog(), g))
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
	return rr
}

// AT-09: FR-33, FR-38 — переход без входа, исходный адрес с «?» и «#» отдаётся без изменений.
func TestRedirectKeepsQueryAndFragment(t *testing.T) {
	want := "https://example.org/docs?id=17&x=a%20b#intro"
	g := &getterStub{url: want}
	rr := serve(g, "/docs-2026")
	if rr.Code != http.StatusFound {
		t.Fatalf("код ответа %d, ожидали 302", rr.Code)
	}
	if got := rr.Header().Get("Location"); got != want {
		t.Errorf("Location = %q, ожидали %q", got, want)
	}
}

// FR-64: регистр кода важен — обработчик передаёт хранилищу код без изменений.
func TestRedirectPassesAliasCaseSensitive(t *testing.T) {
	g := &getterStub{url: "https://example.org"}
	serve(g, "/Docs-2026")
	if g.alias != "Docs-2026" {
		t.Errorf("хранилищу передан код %q, ожидали Docs-2026", g.alias)
	}
}

// FR-60: при сбое хранилища перенаправления нет.
func TestRedirectStorageFailure(t *testing.T) {
	g := &getterStub{err: errors.New("db down")}
	rr := serve(g, "/docs-2026")
	if rr.Code == http.StatusFound || rr.Header().Get("Location") != "" {
		t.Errorf("при сбое хранилища выполнено перенаправление: %d %q", rr.Code, rr.Header().Get("Location"))
	}
}
