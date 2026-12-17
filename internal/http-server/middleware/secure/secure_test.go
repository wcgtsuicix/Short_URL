package secure_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"short_url/internal/http-server/middleware/secure"
)

func TestHeaders(t *testing.T) {
	h := secure.Headers(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	want := map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
	}
	for k, v := range want {
		if got := rec.Header().Get(k); got != v {
			t.Errorf("заголовок %s = %q, ожидали %q", k, got, v)
		}
	}
	if rec.Code != http.StatusNoContent {
		t.Errorf("код ответа %d: middleware не должен менять ответ обработчика", rec.Code)
	}
}
