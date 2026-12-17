package validate

import (
	"errors"
	"strings"
	"testing"
)

// Граничные значения и классы эквивалентности для правил из ЛР3, таблица 11.
// Покрывают FR-07, FR-10, FR-12, FR-25-27, FR-64, NFR-08, NFR-15 (AT-02, AT-07, AT-16).

func TestLoginBoundary(t *testing.T) {
	cases := []struct {
		name string
		in   string
		ok   bool
	}{
		{"пустая строка", "", false},
		{"2 символа", "ab", false},
		{"3 символа", "abc", true},
		{"32 символа", strings.Repeat("a", 32), true},
		{"33 символа", strings.Repeat("a", 33), false},
		{"цифры и подчёркивание", "user_2026", true},
		{"смешанный регистр", "AnNa", true},
		{"дефис не допускается", "a-b", false},
		{"кириллица", "анна", false},
		{"пробел внутри", "a b", false},
		{"восклицательный знак", "ab!", false},
		{"арабско-индийские цифры", "١٢٣", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := Login(c.in)
			if (err == nil) != c.ok {
				t.Fatalf("Login(%q): err = %v, ожидали успех = %v", c.in, err, c.ok)
			}
			if !c.ok && !errors.Is(err, ErrLoginFormat) {
				t.Errorf("Login(%q): ошибка %v, ожидали ErrLoginFormat", c.in, err)
			}
		})
	}
}

func TestPasswordBoundary(t *testing.T) {
	cases := []struct {
		name string
		in   string
		ok   bool
	}{
		{"пустой", "", false},
		{"7 символов", "1234567", false},
		{"8 символов", "12345678", true},
		{"100 символов", strings.Repeat("a", 100), true},
		{"128 символов", strings.Repeat("a", 128), true},
		{"129 символов", strings.Repeat("a", 129), false},
		{"128 русских символов", strings.Repeat("я", 128), true},
		{"129 русских символов", strings.Repeat("я", 129), false},
		{"пароль с пробелами", "my long pass 1", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := Password(c.in)
			if (err == nil) != c.ok {
				t.Fatalf("Password(%d символов): err = %v, ожидали успех = %v", len([]rune(c.in)), err, c.ok)
			}
			if !c.ok && !errors.Is(err, ErrPasswordLen) {
				t.Errorf("ошибка %v, ожидали ErrPasswordLen", err)
			}
		})
	}
}

func TestAliasBoundary(t *testing.T) {
	cases := []struct {
		name string
		in   string
		ok   bool
	}{
		{"пустой", "", false},
		{"2 символа", "ab", false},
		{"3 символа", "abc", true},
		{"32 символа", strings.Repeat("z", 32), true},
		{"33 символа", strings.Repeat("a", 33), false},
		{"пробел внутри", "my code", false},
		{"кириллица", "код123", false},
		{"восклицательный знак", "a!b", false},
		{"точка", "docs.ru", false},
		{"допустимые знаки _ и -", "docs-2026_v2", true},
		{"регистр важен: Docs", "Docs", true},
		{"регистр важен: docs", "docs", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := Alias(c.in)
			if (err == nil) != c.ok {
				t.Fatalf("Alias(%q): err = %v, ожидали успех = %v", c.in, err, c.ok)
			}
			if !c.ok && !errors.Is(err, ErrAliasFormat) {
				t.Errorf("ошибка %v, ожидали ErrAliasFormat", err)
			}
		})
	}
}

func TestURLBoundary(t *testing.T) {
	const prefix = "https://example.org/" // 20 символов
	cases := []struct {
		name string
		in   string
		want error // nil — адрес должен быть принят
	}{
		{"http", "http://example.org", nil},
		{"путь, запрос и фрагмент", "https://example.org/docs?id=17#intro", nil},
		{"схема в верхнем регистре", "HTTP://Example.org", nil},
		{"порт", "http://localhost:8080/x", nil},
		{"IPv4", "http://127.0.0.1/x", nil},
		{"ровно 2048 символов", prefix + strings.Repeat("a", 2028), nil},
		{"2049 символов", prefix + strings.Repeat("a", 2029), ErrURLTooLong},
		{"пустая строка", "", ErrURLScheme},
		{"без схемы", "example.org/docs", ErrURLScheme},
		{"ftp", "ftp://example.org", ErrURLScheme},
		{"javascript", "javascript:alert(1)", ErrURLScheme},
		{"mailto", "mailto:a@b.c", ErrURLScheme},
		{"нет имени сервера", "https://", ErrURLHost},
		{"пробел внутри", "https://exa mple.org", ErrURLSpaces},
		{"табуляция внутри", "https://example.org/a\tb", ErrURLSpaces},
		{"перевод строки внутри", "https://example.org/a\nb", ErrURLSpaces},
		{"логин и пароль", "https://user:pass@example.org", ErrURLUserinfo},
		{"только логин", "https://user@example.org", ErrURLUserinfo},
		{"адрес не разбирается", "http://[::1", ErrURLFormat},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := URL(c.in)
			if c.want == nil {
				if err != nil {
					t.Fatalf("URL отклонил допустимый адрес: %v", err)
				}
				return
			}
			if !errors.Is(err, c.want) {
				t.Fatalf("URL: ошибка %v, ожидали %v", err, c.want)
			}
		})
	}
}

// FR-27: пробелы по краям отбрасываются и не входят в длину; FR-33: адрес сохраняется без изменений.
func TestURLTrimAndKeep(t *testing.T) {
	got, err := URL("  \t https://example.org/x \n ")
	if err != nil || got != "https://example.org/x" {
		t.Errorf("URL с пробелами по краям: %q, %v", got, err)
	}

	raw := "https://example.org/a?b=c&d=%D0%B0#frag"
	got, err = URL(raw)
	if err != nil || got != raw {
		t.Errorf("URL изменил адрес: %q, %v", got, err)
	}

	padded := strings.Repeat(" ", 100) + "https://example.org/" + strings.Repeat("a", 2028) + strings.Repeat(" ", 100)
	if _, err := URL(padded); err != nil {
		t.Errorf("адрес из 2048 символов с пробелами по краям должен приниматься: %v", err)
	}
}
