// Package validate — общие правила проверки ввода (ЛР3, раздел G.4, таблица 10).
// Пакет без внешних зависимостей: его используют и бот, и сервер.
package validate

import (
	"errors"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxURLLen = 2048

var (
	ErrLoginFormat = errors.New("login: 3-32 символа, латинские буквы, цифры и _")
	ErrPasswordLen = errors.New("password: 8-128 символов")
	ErrAliasFormat = errors.New("alias: 3-32 символа, латинские буквы, цифры, _ и -")

	ErrURLTooLong  = errors.New("url: длиннее 2048 символов")
	ErrURLSpaces   = errors.New("url: пробелы или управляющие символы внутри адреса")
	ErrURLFormat   = errors.New("url: адрес не разбирается")
	ErrURLScheme   = errors.New("url: схема должна быть http или https")
	ErrURLHost     = errors.New("url: нет имени сервера")
	ErrURLUserinfo = errors.New("url: логин и пароль в адресе не допускаются")
)

func isLatinOrDigit(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

// Login: 3-32 символа, латинские буквы, цифры и «_» (FR-07, FR-10).
func Login(s string) error {
	n := utf8.RuneCountInString(s)
	if n < 3 || n > 32 {
		return ErrLoginFormat
	}
	for _, r := range s {
		if !isLatinOrDigit(r) && r != '_' {
			return ErrLoginFormat
		}
	}
	return nil
}

// Password: 8-128 символов, учитывается целиком (FR-12, NFR-15).
func Password(s string) error {
	n := utf8.RuneCountInString(s)
	if n < 8 || n > 128 {
		return ErrPasswordLen
	}
	return nil
}

// Alias — свой короткий код: 3-32 символа, латинские буквы, цифры, «_» и «-» (FR-64).
func Alias(s string) error {
	n := utf8.RuneCountInString(s)
	if n < 3 || n > 32 {
		return ErrAliasFormat
	}
	for _, r := range s {
		if !isLatinOrDigit(r) && r != '_' && r != '-' {
			return ErrAliasFormat
		}
	}
	return nil
}

// URL проверяет исходный адрес (FR-25-27) и возвращает его без пробелов по краям.
// Сайт не открывается (NFR-08, FR-35).
func URL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if utf8.RuneCountInString(s) > MaxURLLen {
		return "", ErrURLTooLong
	}
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", ErrURLSpaces
		}
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", ErrURLFormat
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return "", ErrURLScheme
	}
	if u.Hostname() == "" {
		return "", ErrURLHost
	}
	if u.User != nil {
		return "", ErrURLUserinfo
	}
	return s, nil
}
