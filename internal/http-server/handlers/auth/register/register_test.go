package register_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"short_url/internal/http-server/handlers/auth/register"
	"short_url/internal/lib/auth"
	"short_url/internal/lib/logger/handlers/slogdiscard"
	"short_url/internal/storage"
)

type saverStub struct {
	calls int
	login string
	hash  string
	err   error
}

func (s *saverStub) SaveUser(login, hash string) (int64, error) {
	s.calls++
	s.login, s.hash = login, hash
	if s.err != nil {
		return 0, s.err
	}
	return 1, nil
}

func post(stub *saverStub, body string) *httptest.ResponseRecorder {
	h := register.New(slogdiscard.NewDiscardLog(), stub)
	req := httptest.NewRequest(http.MethodPost, "/api/auth/register", strings.NewReader(body))
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestRegisterSuccess(t *testing.T) {
	stub := &saverStub{}
	rr := post(stub, `{"login":"Anna_1","password":"secret-pass"}`)

	require.Equal(t, http.StatusCreated, rr.Code)
	require.JSONEq(t, `{"status":"OK"}`, rr.Body.String())
	require.Equal(t, 1, stub.calls)
	require.Equal(t, "Anna_1", stub.login)
	// в хранилище уходит хеш, а не пароль (NFR-05)
	require.NotEqual(t, "secret-pass", stub.hash)
	require.True(t, auth.CheckPassword(stub.hash, "secret-pass"))
	require.NotContains(t, rr.Body.String(), "secret-pass")
}

func TestRegisterPasswordBoundaries(t *testing.T) {
	cases := []struct {
		name string
		pass string
		code int
	}{
		{"7 символов", strings.Repeat("a", 7), http.StatusBadRequest},
		{"8 символов", strings.Repeat("a", 8), http.StatusCreated},
		{"128 символов", strings.Repeat("я", 128), http.StatusCreated},
		{"129 символов", strings.Repeat("a", 129), http.StatusBadRequest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			stub := &saverStub{}
			rr := post(stub, `{"login":"anna","password":"`+c.pass+`"}`)
			require.Equal(t, c.code, rr.Code)
			if c.code != http.StatusCreated {
				require.Zero(t, stub.calls)
			}
		})
	}
}

func TestRegisterLoginBoundaries(t *testing.T) {
	cases := map[string]int{
		"ab":                    http.StatusBadRequest,
		"abc":                   http.StatusCreated,
		strings.Repeat("a", 32): http.StatusCreated,
		strings.Repeat("a", 33): http.StatusBadRequest,
		"anna!":                 http.StatusBadRequest,
		"анна":                  http.StatusBadRequest,
		"with space":            http.StatusBadRequest,
		"":                      http.StatusBadRequest,
	}
	for login, code := range cases {
		t.Run(login, func(t *testing.T) {
			stub := &saverStub{}
			rr := post(stub, `{"login":"`+login+`","password":"12345678"}`)
			require.Equal(t, code, rr.Code)
		})
	}
}

func TestRegisterLoginTaken(t *testing.T) {
	stub := &saverStub{err: storage.ErrUserExists}
	rr := post(stub, `{"login":"anna","password":"12345678"}`)
	require.Equal(t, http.StatusConflict, rr.Code)
	require.JSONEq(t, `{"status":"Error","error":"login already taken"}`, rr.Body.String())
}

func TestRegisterBrokenJSON(t *testing.T) {
	stub := &saverStub{}
	rr := post(stub, `{"login": `)
	require.Equal(t, http.StatusBadRequest, rr.Code)
	require.Zero(t, stub.calls)
}

// NFR-06: внутренние подробности ошибки наружу не попадают.
func TestRegisterInternalErrorHidden(t *testing.T) {
	stub := &saverStub{err: assertErr("pq: connection refused at 10.0.0.5")}
	rr := post(stub, `{"login":"anna","password":"12345678"}`)
	require.Equal(t, http.StatusInternalServerError, rr.Code)
	require.NotContains(t, rr.Body.String(), "10.0.0.5")
	require.JSONEq(t, `{"status":"Error","error":"failed to register"}`, rr.Body.String())
}

// NFR-07 / AT-02: поле role в запросе игнорируется, роль задаёт только хранилище (по умолчанию user).
func TestRegisterIgnoresRoleField(t *testing.T) {
	stub := &saverStub{}
	rr := post(stub, `{"login":"anna","password":"12345678","role":"admin"}`)
	require.Equal(t, http.StatusCreated, rr.Code)
	require.Equal(t, 1, stub.calls) // SaveUser(login, hash) не принимает роль вообще
}

type assertErr string

func (e assertErr) Error() string { return string(e) }
