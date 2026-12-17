package delete_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"short_url/internal/http-server/handlers/url/delete"
	"short_url/internal/http-server/handlers/url/delete/mocks"
	rpce "short_url/internal/lib/api/response"
	"short_url/internal/lib/auth"
	"short_url/internal/lib/logger/handlers/slogdiscard"
	"short_url/internal/storage"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"
)

func TestHandlerDelete(t *testing.T) {
	cases := []struct {
		name      string
		alias     string
		respError string
		mockError error
		code      int
	}{
		{
			name:  "Success",
			alias: "alias_test",
			code:  http.StatusOK,
		},
		{
			name:      "Url not found",
			alias:     "missing",
			respError: "url not found",
			mockError: storage.ErrURLNotFound,
			code:      http.StatusNotFound,
		},
		{
			name:      "DeleteURL error",
			alias:     "alias_test",
			respError: "failed to delete url",
			mockError: errors.New("unexpected error"),
			code:      http.StatusInternalServerError,
		},
	}

	for _, tc := range cases {
		tc := tc

		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			urlDeleterMock := mocks.NewURLDeleter(t)
			urlDeleterMock.On("DeleteURL", tc.alias, int64(1), false).
				Return(tc.mockError).
				Once()

			r := chi.NewRouter()
			r.Delete("/{alias}", delete.New(slogdiscard.NewDiscardLog(), urlDeleterMock))

			req := httptest.NewRequest(http.MethodDelete, "/"+tc.alias, nil)
			req = req.WithContext(auth.WithClaims(req.Context(), auth.Claims{UserID: 1, Login: "tester", Role: auth.RoleUser}))
			rr := httptest.NewRecorder()
			r.ServeHTTP(rr, req)

			require.Equal(t, tc.code, rr.Code)

			var resp rpce.Response
			require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))

			require.Equal(t, tc.respError, resp.Error)
			if tc.respError == "" {
				require.Equal(t, rpce.StatusOK, resp.Status)
			} else {
				require.Equal(t, rpce.StatusError, resp.Status)
			}
		})
	}
}

// Без {alias} в маршруте хранилище вызываться не должно (мок упадёт на лишнем вызове).
func TestHandlerDeleteEmptyAlias(t *testing.T) {
	urlDeleterMock := mocks.NewURLDeleter(t)

	handler := delete.New(slogdiscard.NewDiscardLog(), urlDeleterMock)

	req := httptest.NewRequest(http.MethodDelete, "/", nil)
	req = req.WithContext(auth.WithClaims(req.Context(), auth.Claims{UserID: 1, Login: "tester", Role: auth.RoleUser}))
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	require.Equal(t, http.StatusBadRequest, rr.Code)

	var resp rpce.Response
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	require.Equal(t, "request invalid", resp.Error)
}
