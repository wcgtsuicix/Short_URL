package redirect_test

import (
	"net/http"
	"strings"
	"testing"

	"short_url/internal/storage"
)

// DEF-04: для неизвестного или удалённого кода FR-39 требует страницу «Ссылка не найдена»,
// а обработчик отвечает кодом 200 и JSON.
// Запуск: go test -tags defects ./internal/http-server/handlers/redirect/
func TestDefectRedirectUnknownAliasPage(t *testing.T) {
	rr := serve(&getterStub{err: storage.ErrURLNotFound}, "/nope")
	if rr.Code != http.StatusNotFound {
		t.Errorf("код ответа %d, ожидали 404", rr.Code)
	}
	if ct := rr.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type %q, ожидали страницу text/html", ct)
	}
	if rr.Header().Get("Location") != "" {
		t.Error("для неизвестного кода выполнено перенаправление")
	}
}
