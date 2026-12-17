package random

import (
	"strings"
	"testing"
)

const allowedAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

// FR-29, A-03: код от системы — 7 символов, только латинские буквы и цифры.
func TestNewRandomStringAlphabet(t *testing.T) {
	for i := 0; i < 1000; i++ {
		s := NewRandomString(7)
		if len(s) != 7 {
			t.Fatalf("длина кода %d, ожидали 7: %q", len(s), s)
		}
		for _, r := range s {
			if !strings.ContainsRune(allowedAlphabet, r) {
				t.Fatalf("недопустимый символ %q в коде %q", r, s)
			}
		}
	}
}

func TestNewRandomStringZeroSize(t *testing.T) {
	if got := NewRandomString(0); got != "" {
		t.Errorf("NewRandomString(0) = %q, ожидали пустую строку", got)
	}
}
