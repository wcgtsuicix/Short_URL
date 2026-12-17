package random

import "math/rand"

var chars = []rune("ABCDEFGHIJKLMNOPQRSTUVWXYZ" +
	"abcdefghijklmnopqrstuvwxyz" +
	"0123456789")

// NewRandomString generates random string with given size.
// Используется общий генератор math/rand (в Go 1.20+ он сам засеивается и безопасен для горутин);
// раньше на каждый вызов создавался новый генератор от времени, и быстрые повторные вызовы могли давать одинаковый код.
func NewRandomString(size int) string {
	b := make([]rune, size)
	for i := range b {
		b[i] = chars[rand.Intn(len(chars))]
	}

	return string(b)
}
