package save_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"short_url/internal/http-server/handlers/url/save"
	"short_url/internal/http-server/handlers/url/save/mocks"
	"short_url/internal/lib/auth"
	"short_url/internal/lib/logger/handlers/slogdiscard"
)

func doSave(h http.HandlerFunc, claims *auth.Claims, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/links", strings.NewReader(body))
	if claims != nil {
		req = req.WithContext(auth.WithClaims(req.Context(), *claims))
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

// Без входа — 401 и хранилище не вызывается.
func TestSaveWithoutAuth(t *testing.T) {
	m := mocks.NewURLSaver(t)
	rr := doSave(save.New(slogdiscard.NewDiscardLog(), m), nil, `{"url":"https://example.org"}`)
	require.Equal(t, http.StatusUnauthorized, rr.Code)
	require.JSONEq(t, `{"status":"Error","error":"unauthorized"}`, rr.Body.String())
}

// NFR-03: владелец берётся из токена; id из тела запроса игнорируется.
func TestSaveOwnerFromToken(t *testing.T) {
	m := mocks.NewURLSaver(t)
	m.On("SaveURL", "https://example.org", "mycode", int64(42)).Return(int64(1), nil).Once()

	rr := doSave(save.New(slogdiscard.NewDiscardLog(), m),
		&auth.Claims{UserID: 42, Login: "anna", Role: auth.RoleUser},
		`{"url":"https://example.org","alias":"mycode","owner_id":1}`)

	require.Equal(t, http.StatusOK, rr.Code)
	require.Contains(t, rr.Body.String(), `"alias":"mycode"`)
	m.AssertCalled(t, "SaveURL", "https://example.org", "mycode", int64(42))
	m.AssertNotCalled(t, "SaveURL", mock.Anything, mock.Anything, int64(1))
}
