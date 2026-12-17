package delete_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"short_url/internal/http-server/handlers/url/delete"
	"short_url/internal/http-server/handlers/url/delete/mocks"
	"short_url/internal/lib/auth"
	"short_url/internal/lib/logger/handlers/slogdiscard"
	"short_url/internal/storage"
)

func doDelete(h http.HandlerFunc, claims *auth.Claims) *httptest.ResponseRecorder {
	r := chi.NewRouter()
	r.Delete("/{alias}", h)
	req := httptest.NewRequest(http.MethodDelete, "/gh", nil)
	if claims != nil {
		req = req.WithContext(auth.WithClaims(req.Context(), *claims))
	}
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, req)
	return rr
}

// FR-52, NFR-03: без входа — 401, хранилище не вызывается (мок упадёт на лишнем вызове).
func TestDeleteWithoutAuth(t *testing.T) {
	m := mocks.NewURLDeleter(t)
	rr := doDelete(delete.New(slogdiscard.NewDiscardLog(), m), nil)
	require.Equal(t, http.StatusUnauthorized, rr.Code)
	require.JSONEq(t, `{"status":"Error","error":"unauthorized"}`, rr.Body.String())
}

// FR-52: чужая ссылка — 403.
func TestDeleteForeignLinkForbidden(t *testing.T) {
	m := mocks.NewURLDeleter(t)
	m.On("DeleteURL", "gh", int64(2), false).Return(storage.ErrForbidden).Once()

	rr := doDelete(delete.New(slogdiscard.NewDiscardLog(), m),
		&auth.Claims{UserID: 2, Login: "bob", Role: auth.RoleUser})

	require.Equal(t, http.StatusForbidden, rr.Code)
	require.JSONEq(t, `{"status":"Error","error":"forbidden"}`, rr.Body.String())
}

// Владелец удаляет свою ссылку: в хранилище уходит его id и isAdmin=false.
func TestDeleteOwnLink(t *testing.T) {
	m := mocks.NewURLDeleter(t)
	m.On("DeleteURL", "gh", int64(1), false).Return(nil).Once()

	rr := doDelete(delete.New(slogdiscard.NewDiscardLog(), m),
		&auth.Claims{UserID: 1, Login: "anna", Role: auth.RoleUser})

	require.Equal(t, http.StatusOK, rr.Code)
	require.JSONEq(t, `{"status":"OK"}`, rr.Body.String())
}

// Администратор: isAdmin=true.
func TestDeleteAsAdmin(t *testing.T) {
	m := mocks.NewURLDeleter(t)
	m.On("DeleteURL", "gh", int64(9), true).Return(nil).Once()

	rr := doDelete(delete.New(slogdiscard.NewDiscardLog(), m),
		&auth.Claims{UserID: 9, Login: "root", Role: auth.RoleAdmin})

	require.Equal(t, http.StatusOK, rr.Code)
}
