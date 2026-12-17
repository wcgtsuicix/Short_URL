package save_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"short_url/internal/http-server/handlers/url/save"
	"short_url/internal/http-server/handlers/url/save/mocks"
	"short_url/internal/lib/auth"
	"short_url/internal/lib/logger/handlers/slogdiscard"
	"short_url/internal/validate"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestHandlerSave(t *testing.T) {
	cases := []struct {
		name      string
		alias     string
		url       string
		respError string
		mockError error
		code      int
	}{
		{

			name:  "Success",
			alias: "alias_test",
			url:   "https://google.com",
			code:  http.StatusOK,
		},
		{
			name:  "Empty alias",
			alias: "",
			url:   "https://google.com",
			code:  http.StatusOK,
		},
		{
			name:      "Empty url",
			alias:     "meow",
			url:       "",
			respError: "url is required",
			code:      http.StatusBadRequest,
		},
		{
			name:      "Invalid url",
			alias:     "meow",
			url:       "meow meow",
			respError: validate.ErrURLSpaces.Error(),
			code:      http.StatusBadRequest,
		},
		{
			name:      "SaveUrl Error",
			alias:     "alias_test",
			url:       "https://google.com",
			respError: "failed to add url",
			mockError: errors.New("unexpected error"),
			code:      http.StatusInternalServerError,
		},
	}

	for _, tc := range cases {
		tc := tc

		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			urlSaveMock := mocks.NewURLSaver(t)

			if tc.respError == "" || tc.mockError != nil {
				urlSaveMock.On("SaveURL", tc.url, mock.AnythingOfType("string"), int64(1)).
					Return(int64(1), tc.mockError).
					Once()
			}

			handler := save.New(slogdiscard.NewDiscardLog(), urlSaveMock)

			input := fmt.Sprintf(`{"url": "%s", "alias": "%s"}`, tc.url, tc.alias)

			req, err := http.NewRequest(http.MethodPost, "/save", bytes.NewReader([]byte(input)))
			require.NoError(t, err)
			req = req.WithContext(auth.WithClaims(req.Context(), auth.Claims{UserID: 1, Login: "tester", Role: auth.RoleUser}))

			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)

			require.Equal(t, tc.code, rr.Code)

			body := rr.Body.String()

			var resp save.Response

			require.NoError(t, json.Unmarshal([]byte(body), &resp))

			require.Equal(t, tc.respError, resp.Error)

		})
	}
}
