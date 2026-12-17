package delete_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"short_url/internal/http-server/handlers/url/delete"
	"short_url/internal/lib/logger/handlers/slogdiscard"

	"github.com/go-chi/chi/v5"
)

type deleterStub struct{ calls int }

func (d *deleterStub) DeleteURL(alias string, ownerID int64, isAdmin bool) error {
	d.calls++
	return nil
}

// DEF-05: FR-52, NFR-03 — удаление без входа должно отклоняться (401), (исправлено авторизацией).
// Запуск: go test -tags defects ./internal/http-server/handlers/url/delete/
func TestDefectDeleteRequiresAuth(t *testing.T) {
	stub := &deleterStub{}
	r := chi.NewRouter()
	r.Delete("/{alias}", delete.New(slogdiscard.NewDiscardLog(), stub))

	req := httptest.NewRequest(http.MethodDelete, "/alias_test", nil) // заголовка Authorization нет
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, req)

	if rr.Code != http.StatusUnauthorized || stub.calls != 0 {
		t.Errorf("удаление без входа: HTTP %d, вызовов хранилища %d (ожидали 401 и 0)", rr.Code, stub.calls)
	}
}
