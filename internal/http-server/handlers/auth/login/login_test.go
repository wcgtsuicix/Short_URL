package login_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"short_url/internal/http-server/handlers/auth/login"
	"short_url/internal/lib/auth"
	"short_url/internal/lib/logger/handlers/slogdiscard"
	"short_url/internal/storage"
)

type usersStub struct {
	user storage.User
	err  error
}

func (u usersStub) GetUserByLogin(string) (storage.User, error) { return u.user, u.err }

type issuerStub struct {
	got auth.Claims
	err error
}

func (i *issuerStub) Issue(c auth.Claims) (string, time.Time, error) {
	i.got = c
	if i.err != nil {
		return "", time.Time{}, i.err
	}
	return "jwt-token", time.Now().Add(60 * time.Minute), nil
}

func post(t *testing.T, users usersStub, iss *issuerStub, body string) *httptest.ResponseRecorder {
	t.Helper()
	h := login.New(slogdiscard.NewDiscardLog(), users, iss)
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(body))
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func userWithPassword(t *testing.T, role, pass string) storage.User {
	t.Helper()
	h, err := auth.HashPassword(pass)
	require.NoError(t, err)
	return storage.User{ID: 5, Login: "anna", PasswordHash: h, Role: role}
}

func TestLoginSuccess(t *testing.T) {
	iss := &issuerStub{}
	rr := post(t, usersStub{user: userWithPassword(t, "user", "secret-pass")}, iss,
		`{"login":"ANNA","password":"secret-pass"}`)

	require.Equal(t, http.StatusOK, rr.Code)
	body := rr.Body.String()
	require.Contains(t, body, `"status":"OK"`)
	require.Contains(t, body, `"token":"jwt-token"`)
	require.Contains(t, body, `"expires_in"`)
	require.NotContains(t, body, "secret-pass")
	require.NotContains(t, body, "$2a$") // хеш не отдаётся
	require.Equal(t, auth.Claims{UserID: 5, Login: "anna", Role: auth.RoleUser}, iss.got)
}

func TestLoginAdminRoleInToken(t *testing.T) {
	iss := &issuerStub{}
	rr := post(t, usersStub{user: userWithPassword(t, "admin", "secret-pass")}, iss,
		`{"login":"anna","password":"secret-pass"}`)
	require.Equal(t, http.StatusOK, rr.Code)
	require.Equal(t, auth.RoleAdmin, iss.got.Role)
}

// FR-18: одинаковый ответ для неверного пароля и несуществующего логина.
func TestLoginSameErrorForWrongPasswordAndUnknownUser(t *testing.T) {
	wrongPass := post(t, usersStub{user: userWithPassword(t, "user", "secret-pass")}, &issuerStub{},
		`{"login":"anna","password":"wrong-pass"}`)
	unknown := post(t, usersStub{err: storage.ErrUserNotFound}, &issuerStub{},
		`{"login":"nobody","password":"wrong-pass"}`)

	require.Equal(t, http.StatusUnauthorized, wrongPass.Code)
	require.Equal(t, http.StatusUnauthorized, unknown.Code)
	require.Equal(t, wrongPass.Body.String(), unknown.Body.String())
	require.NotContains(t, wrongPass.Body.String(), "token")
}

func TestLoginBadRequests(t *testing.T) {
	for name, body := range map[string]string{
		"битый JSON":    `{"login": `,
		"нет пароля":    `{"login":"anna"}`,
		"нет логина":    `{"password":"12345678"}`,
		"пустой объект": `{}`,
	} {
		t.Run(name, func(t *testing.T) {
			rr := post(t, usersStub{}, &issuerStub{}, body)
			require.Equal(t, http.StatusBadRequest, rr.Code)
		})
	}
}

func TestLoginStorageErrorHidden(t *testing.T) {
	rr := post(t, usersStub{err: errors.New("pq: password authentication failed for user postgres")}, &issuerStub{},
		`{"login":"anna","password":"12345678"}`)
	require.Equal(t, http.StatusInternalServerError, rr.Code)
	require.NotContains(t, rr.Body.String(), "postgres")
}

func TestLoginIssueError(t *testing.T) {
	rr := post(t, usersStub{user: userWithPassword(t, "user", "secret-pass")},
		&issuerStub{err: errors.New("sign failed")}, `{"login":"anna","password":"secret-pass"}`)
	require.Equal(t, http.StatusInternalServerError, rr.Code)
	require.NotContains(t, rr.Body.String(), "token")
}

// NFR-15: пароль, отличающийся только концом длинной строки, не подходит.
func TestLoginLongPasswordFullyCompared(t *testing.T) {
	base := strings.Repeat("a", 100)
	u := userWithPassword(t, "user", base+"X")
	ok := post(t, usersStub{user: u}, &issuerStub{}, `{"login":"anna","password":"`+base+`X"}`)
	bad := post(t, usersStub{user: u}, &issuerStub{}, `{"login":"anna","password":"`+base+`Y"}`)
	require.Equal(t, http.StatusOK, ok.Code)
	require.Equal(t, http.StatusUnauthorized, bad.Code)
}
