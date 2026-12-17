package auth_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	mw "short_url/internal/http-server/middleware/auth"
	libauth "short_url/internal/lib/auth"
)

type parserStub struct{ valid string }

func (p parserStub) Parse(tok string) (libauth.Claims, error) {
	if tok == p.valid {
		return libauth.Claims{UserID: 7, Login: "anna", Role: libauth.RoleUser}, nil
	}
	return libauth.Claims{}, errors.New("bad")
}

func run(header string) (*httptest.ResponseRecorder, *libauth.Claims) {
	var got *libauth.Claims
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, ok := libauth.FromContext(r.Context()); ok {
			got = &c
		}
		w.WriteHeader(http.StatusOK)
	})
	h := mw.RequireAuth(parserStub{valid: "good"})(next)

	req := httptest.NewRequest(http.MethodPost, "/api/links", nil)
	if header != "" {
		req.Header.Set("Authorization", header)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr, got
}

func TestRequireAuthAllows(t *testing.T) {
	for _, h := range []string{"Bearer good", "bearer good", "Bearer   good  "} {
		rr, c := run(h)
		require.Equal(t, http.StatusOK, rr.Code, h)
		require.NotNil(t, c)
		require.Equal(t, int64(7), c.UserID)
	}
}

func TestRequireAuthRejects(t *testing.T) {
	for name, h := range map[string]string{
		"нет заголовка":   "",
		"неверный токен":  "Bearer bad",
		"Basic вместо":    "Basic Z29vZDpnb29k",
		"только Bearer":   "Bearer ",
		"токен без схемы": "good",
	} {
		t.Run(name, func(t *testing.T) {
			rr, c := run(h)
			require.Equal(t, http.StatusUnauthorized, rr.Code)
			require.Nil(t, c, "следующий обработчик не должен вызываться")
			require.Equal(t, "Bearer", rr.Header().Get("WWW-Authenticate"))
			require.JSONEq(t, `{"status":"Error","error":"unauthorized"}`, rr.Body.String())
		})
	}
}
