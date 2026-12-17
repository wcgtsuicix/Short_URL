package auth

import (
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

const testSecret = "0123456789abcdef0123456789abcdef"

func newTM(t *testing.T, ttl time.Duration) *TokenManager {
	t.Helper()
	m, err := NewTokenManager(testSecret, ttl)
	require.NoError(t, err)
	return m
}

func TestNewTokenManagerValidation(t *testing.T) {
	_, err := NewTokenManager("short", time.Hour)
	require.Error(t, err)
	_, err = NewTokenManager(testSecret, 0)
	require.Error(t, err)
}

func TestIssueParseRoundTrip(t *testing.T) {
	m := newTM(t, time.Hour)
	want := Claims{UserID: 42, Login: "anna", Role: RoleAdmin}

	tok, exp, err := m.Issue(want)
	require.NoError(t, err)
	require.WithinDuration(t, time.Now().Add(time.Hour), exp, 5*time.Second)

	got, err := m.Parse(tok)
	require.NoError(t, err)
	require.Equal(t, want, got)
}

// FR-19: сеанс 60 минут, потом токен недействителен.
func TestTokenExpires(t *testing.T) {
	m := newTM(t, 60*time.Minute)
	base := time.Now()
	m.now = func() time.Time { return base }
	tok, _, err := m.Issue(Claims{UserID: 1, Login: "u", Role: RoleUser})
	require.NoError(t, err)

	m.now = func() time.Time { return base.Add(59 * time.Minute) }
	_, err = m.Parse(tok)
	require.NoError(t, err)

	m.now = func() time.Time { return base.Add(61 * time.Minute) }
	_, err = m.Parse(tok)
	require.ErrorIs(t, err, ErrInvalidToken)
}

func TestParseRejectsBadTokens(t *testing.T) {
	m := newTM(t, time.Hour)
	good, _, err := m.Issue(Claims{UserID: 1, Login: "u", Role: RoleUser})
	require.NoError(t, err)

	other, err := NewTokenManager("ffffffffffffffffffffffffffffffff", time.Hour)
	require.NoError(t, err)
	foreign, _, _ := other.Issue(Claims{UserID: 1, Login: "u", Role: RoleAdmin})

	parts := strings.Split(good, ".")
	tampered := parts[0] + "." + parts[1] + "x." + parts[2]

	// алгоритм none
	none, err := jwt.NewWithClaims(jwt.SigningMethodNone, jwtClaims{
		Role: "admin",
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   "1",
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}).SignedString(jwt.UnsafeAllowNoneSignatureType)
	require.NoError(t, err)

	// другой алгоритм HMAC с тем же секретом
	hs512, err := jwt.NewWithClaims(jwt.SigningMethodHS512, jwtClaims{
		Role: "user",
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   "1",
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}).SignedString([]byte(testSecret))
	require.NoError(t, err)

	// без срока действия
	noExp, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwtClaims{
		Role:             "user",
		RegisteredClaims: jwt.RegisteredClaims{Subject: "1"},
	}).SignedString([]byte(testSecret))
	require.NoError(t, err)

	// неизвестная роль
	badRole, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwtClaims{
		Role: "root",
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   "1",
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}).SignedString([]byte(testSecret))
	require.NoError(t, err)

	cases := map[string]string{
		"пустой":           "",
		"мусор":            "abc.def.ghi",
		"подделанное тело": tampered,
		"чужой секрет":     foreign,
		"alg=none":         none,
		"alg=HS512":        hs512,
		"без exp":          noExp,
		"неизвестная роль": badRole,
	}
	for name, tok := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := m.Parse(tok)
			require.ErrorIs(t, err, ErrInvalidToken)
		})
	}
}

func TestClaimsContext(t *testing.T) {
	_, ok := FromContext(t.Context())
	require.False(t, ok)

	c := Claims{UserID: 5, Login: "x", Role: RoleUser}
	got, ok := FromContext(WithClaims(t.Context(), c))
	require.True(t, ok)
	require.Equal(t, c, got)
	require.False(t, c.IsAdmin())
	require.True(t, Claims{Role: RoleAdmin}.IsAdmin())
}
