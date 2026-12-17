package redirect_test

import (
	"net/http/httptest"
	"testing"

	"short_url/internal/http-server/handlers/redirect"
	"short_url/internal/http-server/handlers/redirect/mocks"
	"short_url/internal/lib/api"
	"short_url/internal/lib/logger/handlers/slogdiscard"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"
)

func TestHandlerGet(t *testing.T) {
	cases := []struct {
		name      string
		alias     string
		url       string
		respError string
		mockError error
	}{
		{

			name:  "Success",
			alias: "alias_test",
			url:   "https://google.com",
		},
	}

	for _, tc := range cases {

		t.Run(tc.name, func(t *testing.T) {

			urlGetMock := mocks.NewURLGetter(t)

			if tc.respError == "" || tc.mockError != nil {
				urlGetMock.On("GetURL", tc.alias).
					Return(tc.url, tc.mockError).
					Once()
			}

			r := chi.NewRouter()
			r.Get("/{alias}", redirect.New(slogdiscard.NewDiscardLog(), urlGetMock))
			ts := httptest.NewServer(r)
			defer ts.Close()

			redirectedToUrl, err := api.GetRedirect(ts.URL + "/" + tc.alias)

			require.NoError(t, err)

			require.Equal(t, tc.url, redirectedToUrl)

		})
	}
}
