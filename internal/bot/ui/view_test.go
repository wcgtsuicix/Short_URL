package ui

import (
	"strings"
	"testing"
)

// callback_data в Telegram — не больше 64 байт (ЛР3, H.4).
func TestCallbackDataLimit(t *testing.T) {
	v := View{}
	alias := strings.Repeat("a", 32)
	var kbs []Keyboard
	for _, role := range []Role{RoleGuest, RoleUser, RoleAdmin} {
		kbs = append(kbs, v.Menu(role))
	}
	kbs = append(kbs,
		v.ConfirmDelete(alias, "").Keyboard,
		v.LinksPage([]LinkItem{{Alias: alias, ShortURL: "http://localhost:8080/r/" + alias, OriginalURL: "https://example.org"}}, 1, true, false).Keyboard,
		v.LinksPage([]LinkItem{{Alias: alias, OwnerLogin: "student_01", OriginalURL: "https://example.org"}}, 1, true, true).Keyboard,
	)
	for _, kb := range kbs {
		for _, r := range kb {
			for _, b := range r {
				if len(b.Data) > 64 {
					t.Errorf("callback_data %q длиннее 64 байт", b.Data)
				}
				if b.Data == "" && b.URL == "" {
					t.Errorf("у кнопки %q нет ни data, ни url", b.Text)
				}
			}
		}
	}
}

func TestTruncateURL(t *testing.T) {
	long := "https://example.org/" + strings.Repeat("a", 200)
	got := TruncateURL(long)
	if len([]rune(got)) != 100 || !strings.HasSuffix(got, "...") {
		t.Errorf("TruncateURL: длина %d, хвост %q", len([]rune(got)), got[len(got)-3:])
	}
	if s := "https://example.org"; TruncateURL(s) != s {
		t.Error("короткий адрес не должен меняться")
	}
}

func TestDemoFlow(t *testing.T) {
	d := NewDemo("http://localhost:8080")
	say := func(text string) Reply { return d.Handle(Update{ChatID: 1, Text: text}) }
	press := func(data string) Reply { return d.Handle(Update{ChatID: 1, Callback: data}) }

	press("login")
	say("anna_k")
	if r := say("wrong-password"); !r.DeleteUserMsg || !strings.Contains(r.Messages[0].Text, "Неверный логин или пароль") {
		t.Fatalf("ожидали отказ входа и удаление пароля: %+v", r)
	}
	press("login")
	say("anna_k")
	if r := say("pa55word-long"); !strings.Contains(r.Messages[0].Text, "Вы вошли как anna_k") {
		t.Fatalf("вход не удался: %+v", r)
	}
	if r := press("all"); r.Messages[0].Text != "Недостаточно прав." {
		t.Fatalf("«Все ссылки» должны быть закрыты для пользователя: %+v", r)
	}
	press("shorten")
	say("https://example.org/x")
	if r := say("docs-2026"); !strings.Contains(r.Messages[0].Text, "уже занят") {
		t.Fatalf("код docs-2026 должен быть занят: %+v", r)
	}
	if r := press("auto"); !strings.HasPrefix(r.Messages[0].Text, "Ссылка создана") {
		t.Fatalf("автоматическое создание не удалось: %+v", r)
	}
}
