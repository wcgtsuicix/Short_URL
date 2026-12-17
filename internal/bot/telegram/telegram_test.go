package telegram

import (
	"errors"
	"strings"
	"testing"

	"short_url/internal/bot/ui"
)

func TestTelegramURL(t *testing.T) {
	cases := map[string]bool{
		"https://short.example.org/r/Ab3xY7q": true,
		"http://localhost:8080/r/Ab3xY7q":     false,
		"http://127.0.0.1:8080/r/x":           false,
		"http://192.168.1.5:8080/r/x":         false,
		"http://myserver/r/x":                 false,
		"ftp://example.org/x":                 false,
	}
	for raw, want := range cases {
		if got := telegramURL(raw); got != want {
			t.Errorf("telegramURL(%q) = %v, ожидали %v", raw, got, want)
		}
	}
}

func TestMarkupSkipsLocalhostButtons(t *testing.T) {
	kb := ui.View{}.LinkCreated(ui.LinkItem{Alias: "Ab3xY7q", ShortURL: "http://localhost:8080/r/Ab3xY7q"}).Keyboard
	m := markup(kb)
	if m == nil || len(m.Rows) != 1 {
		t.Fatalf("ожидали один ряд (только «Мои ссылки»): %+v", m)
	}
	if b := m.Rows[0][0]; b.Text != "Мои ссылки" || b.CallbackData != "my" || b.URL != "" {
		t.Errorf("неверная кнопка: %+v", b)
	}

	kb = ui.View{}.LinkCreated(ui.LinkItem{Alias: "Ab3xY7q", ShortURL: "https://short.example.org/r/Ab3xY7q"}).Keyboard
	if m := markup(kb); m == nil || len(m.Rows) != 2 || m.Rows[0][0].URL == "" {
		t.Errorf("с публичным адресом должны быть «Открыть» и «Мои ссылки»: %+v", m)
	}
	if markup(nil) != nil {
		t.Error("пустая клавиатура должна давать nil")
	}
}

func TestScrubHidesToken(t *testing.T) {
	b := New("123456:SECRET", nil, false, nil)
	got := b.scrub(errors.New(`Post "https://api.telegram.org/bot123456:SECRET/getMe": EOF`))
	if strings.Contains(got, "SECRET") {
		t.Errorf("токен попал в текст ошибки: %s", got)
	}
}
