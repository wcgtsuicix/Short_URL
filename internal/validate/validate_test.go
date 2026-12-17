package validate

import (
	"strings"
	"testing"
)

func TestLogin(t *testing.T) {
	for _, s := range []string{"anna_k", "Anna", "abc", "A_1"} {
		if err := Login(s); err != nil {
			t.Errorf("Login(%q) = %v, want nil", s, err)
		}
	}
	for _, s := range []string{"", "ab", "имя", "a b", "with-dash", strings.Repeat("a", 33)} {
		if err := Login(s); err == nil {
			t.Errorf("Login(%q) = nil, want error", s)
		}
	}
}

func TestPassword(t *testing.T) {
	if err := Password("12345678"); err != nil {
		t.Errorf("8 символов должны подходить: %v", err)
	}
	if err := Password("1234567"); err == nil {
		t.Error("7 символов не должны подходить")
	}
	if err := Password(strings.Repeat("я", 129)); err == nil {
		t.Error("129 символов не должны подходить")
	}
}

func TestAlias(t *testing.T) {
	for _, s := range []string{"docs-2026", "Ab3xY7q", "a_b", "abc"} {
		if err := Alias(s); err != nil {
			t.Errorf("Alias(%q) = %v, want nil", s, err)
		}
	}
	for _, s := range []string{"my code!", "ab", "точка.ru", strings.Repeat("a", 33)} {
		if err := Alias(s); err == nil {
			t.Errorf("Alias(%q) = nil, want error", s)
		}
	}
}

func TestURL(t *testing.T) {
	good := []string{"https://example.org/docs?id=17#intro", "HTTP://Example.org", "  https://example.org  "}
	for _, s := range good {
		if _, err := URL(s); err != nil {
			t.Errorf("URL(%q) = %v, want nil", s, err)
		}
	}
	bad := []string{"example.org/docs", "ftp://example.org", "https://user:pass@example.org", "https://exa mple.org", "http://", ""}
	for _, s := range bad {
		if _, err := URL(s); err == nil {
			t.Errorf("URL(%q) = nil, want error", s)
		}
	}
}
