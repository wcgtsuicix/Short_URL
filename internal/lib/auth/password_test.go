package auth

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHashAndCheckPassword(t *testing.T) {
	h, err := HashPassword("correct-horse")
	require.NoError(t, err)
	require.NotEqual(t, "correct-horse", h)
	require.True(t, CheckPassword(h, "correct-horse"))
	require.False(t, CheckPassword(h, "correct-horsE"))
	require.False(t, CheckPassword(h, ""))
}

func TestHashIsSalted(t *testing.T) {
	h1, err := HashPassword("same-password")
	require.NoError(t, err)
	h2, err := HashPassword("same-password")
	require.NoError(t, err)
	require.NotEqual(t, h1, h2, "одинаковые пароли должны давать разные хеши (соль)")
}

// NFR-15: пароль учитывается целиком, bcrypt без предобработки обрезал бы его на 72 байтах.
func TestLongPasswordNotTruncated(t *testing.T) {
	base := strings.Repeat("a", 100)
	h, err := HashPassword(base + "X")
	require.NoError(t, err)
	require.True(t, CheckPassword(h, base+"X"))
	require.False(t, CheckPassword(h, base+"Y"), "пароли, различающиеся только концом, не должны совпадать")
	require.False(t, CheckPassword(h, base))
}

func TestPassword128Cyrillic(t *testing.T) {
	p := strings.Repeat("я", 128)
	h, err := HashPassword(p)
	require.NoError(t, err)
	require.True(t, CheckPassword(h, p))
}

func TestCheckPasswordGarbageHash(t *testing.T) {
	require.False(t, CheckPassword("not-a-hash", "whatever"))
}
