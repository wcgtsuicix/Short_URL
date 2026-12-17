package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Модульные и сценарные тесты диалога бота (ui.Bot на сервере в памяти, fixture_test.go). Каждый тест соответствует
// приёмочной проверке AT-xx из SRS и перечисляет проверяемые FR/NFR.
// Данные (логины, коды ссылок) заданы в MemoryBackend.reset().

const testBase = "http://localhost:8080"

// tChat — один Telegram-чат в тестах.
type tChat struct {
	d  *Demo
	id int64
}

func newChat() (*tChat, *Demo) {
	d := NewDemo(testBase)
	return &tChat{d: d, id: 1}, d
}

func (c *tChat) other(id int64) *tChat { return &tChat{d: c.d, id: id} }

func (c *tChat) say(text string) Reply {
	return c.d.Handle(Update{ChatID: c.id, Text: text})
}

func (c *tChat) press(data string) Reply {
	return c.d.Handle(Update{ChatID: c.id, Callback: data})
}

// login выполняет «Войти» -> логин -> пароль и возвращает ответ на пароль.
func (c *tChat) login(login, password string) Reply {
	c.press("login")
	c.say(login)
	return c.say(password)
}

func msgText(r Reply) string {
	if len(r.Messages) == 0 {
		return ""
	}
	return r.Messages[0].Text
}

func kbHas(r Reply, text string) bool {
	for _, m := range r.Messages {
		for _, row := range m.Keyboard {
			for _, b := range row {
				if b.Text == text {
					return true
				}
			}
		}
	}
	return false
}

func kbCountPrefix(r Reply, prefix string) int {
	n := 0
	for _, m := range r.Messages {
		for _, row := range m.Keyboard {
			for _, b := range row {
				if strings.HasPrefix(b.Text, prefix) {
					n++
				}
			}
		}
	}
	return n
}

func countLinks(d *Demo) int {
	n := 0
	for _, l := range d.links {
		if !l.Deleted {
			n++
		}
	}
	return n
}

func isAlnum(s string) bool {
	for _, r := range s {
		if !strings.ContainsRune(aliasAlphabet, r) {
			return false
		}
	}
	return true
}

// aliasFromCreated достаёт код из сообщения «Ссылка создана:\n<BASE>/r/<код>».
func aliasFromCreated(t *testing.T, r Reply) string {
	t.Helper()
	prefix := "Ссылка создана:\n" + testBase + "/r/"
	got := msgText(r)
	if !strings.HasPrefix(got, prefix) {
		t.Fatalf("ожидали сообщение о создании ссылки, получили %q", got)
	}
	return strings.TrimPrefix(got, prefix)
}

// AT-01: FR-01, FR-02.
func TestGuestStartAndHelp(t *testing.T) {
	c, _ := newChat()
	r := c.say("/start")
	if !strings.Contains(msgText(r), "Short URL") {
		t.Errorf("в приветствии нет названия сервиса: %q", msgText(r))
	}
	for _, b := range []string{"Войти", "Регистрация", "Помощь"} {
		if !kbHas(r, b) {
			t.Errorf("в приветствии нет кнопки %q", b)
		}
	}
	r = c.press("help")
	if !strings.Contains(msgText(r), "/login") || kbHas(r, "Сократить ссылку") {
		t.Errorf("справка гостя неверна: %q", msgText(r))
	}
}

// AT-01: FR-03 — гость не может пользоваться функциями для вошедших.
func TestGuestCannotUseUserCommands(t *testing.T) {
	c, d := newChat()
	before := countLinks(d)
	for _, cmd := range []string{"/shorten", "/my", "/admin_links", "/logout"} {
		r := c.say(cmd)
		if msgText(r) != "Эта функция доступна после входа." || !kbHas(r, "Войти") {
			t.Errorf("%s: ответ %q", cmd, msgText(r))
		}
	}
	if countLinks(d) != before {
		t.Error("число ссылок изменилось")
	}
}

// AT-02: FR-06, FR-09, FR-11, FR-13, FR-14, FR-72, FR-08.
func TestRegistration(t *testing.T) {
	c, d := newChat()
	c.press("reg")
	r := c.say("newuser_1")
	if !strings.Contains(msgText(r), "пароль") {
		t.Errorf("после логина бот должен просить пароль: %q", msgText(r))
	}
	r = c.say("password123")
	if !r.DeleteUserMsg {
		t.Error("сообщение с паролем не помечено на удаление (FR-72)")
	}
	if !strings.Contains(msgText(r), "Регистрация завершена. Теперь войдите в аккаунт") || !kbHas(r, "Войти") {
		t.Errorf("ответ после регистрации: %q", msgText(r))
	}
	if u := d.users["newuser_1"]; u == nil || u.Role != RoleUser {
		t.Fatalf("учётная запись не создана или роль не «Пользователь»: %+v", u)
	}

	// FR-08, FR-09: тот же логин в другом регистре считается занятым.
	n := len(d.users)
	c.press("reg")
	c.say("NewUser_1")
	r = c.say("password123")
	if !strings.Contains(msgText(r), "уже занят") || len(d.users) != n {
		t.Errorf("повторный логин: ответ %q, пользователей %d (было %d)", msgText(r), len(d.users), n)
	}
}

// AT-02: FR-07, FR-10, FR-12.
func TestRegistrationValidation(t *testing.T) {
	for _, bad := range []string{"ab", strings.Repeat("a", 33), "user!", "имя_юзера", "a b"} {
		c, d := newChat()
		c.press("reg")
		r := c.say(bad)
		if !strings.Contains(msgText(r), "Логин может содержать") {
			t.Errorf("логин %q: ответ %q", bad, msgText(r))
		}
		if d.sessions[1].State != StateRegUser {
			t.Errorf("логин %q: бот должен остаться на шаге ввода логина", bad)
		}
	}

	badPasswords := []string{"1234567", strings.Repeat("я", 129)}
	for i, p := range badPasswords {
		c, d := newChat()
		login := fmt.Sprintf("badpass_%d", i)
		c.press("reg")
		c.say(login)
		r := c.say(p)
		if !strings.Contains(msgText(r), "Пароль должен быть от 8 до 128") || !r.DeleteUserMsg {
			t.Errorf("пароль из %d символов: ответ %q", len([]rune(p)), msgText(r))
		}
		if _, ok := d.users[login]; ok {
			t.Errorf("учётная запись создана с недопустимым паролем из %d символов", len([]rune(p)))
		}
	}

	goodPasswords := []string{"12345678", strings.Repeat("я", 128), strings.Repeat("a", 100)}
	for i, p := range goodPasswords {
		c, d := newChat()
		login := fmt.Sprintf("goodpass_%d", i)
		c.press("reg")
		c.say(login)
		c.say(p)
		if _, ok := d.users[login]; !ok {
			t.Errorf("пароль из %d символов должен приниматься", len([]rune(p)))
		}
	}
}

// AT-03: FR-15-18, FR-23, FR-72.
func TestLoginLogout(t *testing.T) {
	c, d := newChat()

	r1 := c.login("anna_k", "wrong-password-1")
	r2 := c.login("no_such_user", "wrong-password-1")
	if msgText(r1) != "Неверный логин или пароль." || msgText(r2) != msgText(r1) {
		t.Errorf("сообщения об ошибке входа различаются: %q и %q", msgText(r1), msgText(r2))
	}
	if !r1.DeleteUserMsg || !r2.DeleteUserMsg {
		t.Error("сообщение с паролем не помечено на удаление (FR-72)")
	}

	r := c.login("anna_k", "pa55word-long")
	if msgText(r) != "Вы вошли как anna_k." {
		t.Errorf("ответ при входе: %q", msgText(r))
	}
	for _, b := range []string{"Сократить ссылку", "Мои ссылки", "Помощь", "Выйти"} {
		if !kbHas(r, b) {
			t.Errorf("в меню пользователя нет кнопки %q", b)
		}
	}
	if kbHas(r, "Все ссылки") {
		t.Error("обычному пользователю показана кнопка «Все ссылки» (FR-54)")
	}

	r = c.press("logout")
	if msgText(r) != "Вы вышли из аккаунта." || !kbHas(r, "Войти") || kbHas(r, "Мои ссылки") {
		t.Errorf("ответ при выходе: %q", msgText(r))
	}
	if d.sessions[1].Role != RoleGuest {
		t.Error("после «Выйти» роль должна стать гостевой")
	}
	if msgText(c.press("my")) != "Эта функция доступна после входа." {
		t.Error("после выхода «Мои ссылки» должны быть недоступны")
	}

	// Логин не зависит от регистра (FR-08); у администратора есть «Все ссылки» (FR-53).
	if r := c.other(2).login("ANNA_K", "pa55word-long"); msgText(r) != "Вы вошли как anna_k." {
		t.Errorf("вход с другим регистром логина: %q", msgText(r))
	}
	if r := c.other(3).login("admin", "admin-2026"); !kbHas(r, "Все ссылки") {
		t.Error("в меню администратора нет кнопки «Все ссылки»")
	}
}

// AT-04: FR-21, FR-73.
func TestAlreadyLoggedIn(t *testing.T) {
	c, d := newChat()
	c.login("anna_k", "pa55word-long")
	for _, cmd := range []string{"/login", "/register"} {
		r := c.say(cmd)
		if msgText(r) != "Вы уже вошли как anna_k." || !kbHas(r, "Выйти") {
			t.Errorf("%s: ответ %q", cmd, msgText(r))
		}
	}
	if d.sessions[1].Login != "anna_k" {
		t.Error("сеанс изменился")
	}
	c.press("logout")
	if r := c.login("student_01", "student-2026"); !strings.Contains(msgText(r), "Вы вошли как student_01") {
		t.Errorf("вход под другим логином после выхода: %q", msgText(r))
	}
}

// AT-04: FR-19 — сеанс действует 60 минут.
func TestSessionLifetime(t *testing.T) {
	c, d := newChat()
	c.login("anna_k", "pa55word-long")
	left := time.Until(d.sessions[1].ExpiresAt)
	if left < 59*time.Minute || left > 61*time.Minute {
		t.Errorf("до конца сеанса %v, ожидали около 60 минут", left)
	}
}

// AT-04: FR-20 — после окончания сеанса бот просит войти заново.
func TestSessionExpiredOnList(t *testing.T) {
	c, d := newChat()
	c.login("anna_k", "pa55word-long")
	d.sessions[1].ExpiresAt = time.Now().Add(-time.Minute)
	r := c.press("my")
	if msgText(r) != "Сеанс закончился. Войдите ещё раз." || !kbHas(r, "Войти") {
		t.Errorf("ответ после окончания сеанса: %q", msgText(r))
	}
	if d.sessions[1].Role != RoleGuest {
		t.Error("после окончания сеанса роль должна стать гостевой")
	}
}

// AT-04: FR-22 — сеансы разных Telegram-аккаунтов не смешиваются.
func TestSessionsAreIsolated(t *testing.T) {
	a, d := newChat()
	b := a.other(2)
	a.login("admin", "admin-2026")
	if msgText(b.press("all")) != "Эта функция доступна после входа." {
		t.Error("гость получил доступ к функции вошедшего")
	}
	b.login("anna_k", "pa55word-long")
	if msgText(b.press("all")) != "Недостаточно прав." {
		t.Error("обычный пользователь получил доступ к «Все ссылки»")
	}
	if d.sessions[1].Role != RoleAdmin {
		t.Error("сеанс администратора изменился")
	}
	if !strings.Contains(msgText(a.press("all")), "Все ссылки") {
		t.Error("администратор потерял доступ к «Все ссылки»")
	}
}

// AT-05: FR-05.
func TestCancel(t *testing.T) {
	c, d := newChat()
	c.login("anna_k", "pa55word-long")
	before := countLinks(d)
	c.press("shorten")
	c.say("https://example.org/x")
	r := c.press("cancel")
	if msgText(r) != "Действие отменено." {
		t.Errorf("ответ на «Отмена»: %q", msgText(r))
	}
	if s := d.sessions[1]; s.State != StateIdle || s.Draft != "" {
		t.Errorf("после отмены остались данные: %+v", s)
	}
	if r := c.press("auto"); len(r.Messages) != 0 {
		t.Error("после отмены кнопка «Создать автоматически» не должна ничего делать")
	}
	if countLinks(d) != before {
		t.Error("после отмены создана ссылка")
	}

	g := c.other(2)
	g.press("reg")
	g.say("cancel_user")
	g.say("/cancel")
	if _, ok := d.users["cancel_user"]; ok {
		t.Error("после отмены регистрации создана учётная запись")
	}
	if d.sessions[2].State != StateIdle {
		t.Error("после /cancel бот должен выйти из режима ввода")
	}
}

// AT-06: FR-24, FR-25, FR-29, FR-31-33, FR-36.
func TestCreateLinkAutoAlias(t *testing.T) {
	c, d := newChat()
	c.login("anna_k", "pa55word-long")
	raw := "https://example.org/docs?id=17#intro"
	before := countLinks(d)

	c.press("shorten")
	r := c.say(raw)
	if !strings.Contains(msgText(r), "Адрес принят") || !kbHas(r, "Создать автоматически") || !kbHas(r, "Отмена") {
		t.Fatalf("после адреса ожидали запрос кода: %q", msgText(r))
	}
	r = c.press("auto")
	alias := aliasFromCreated(t, r)
	if len(alias) != 7 || !isAlnum(alias) {
		t.Errorf("код от системы %q: нужно 7 латинских букв и цифр", alias)
	}
	l := d.find(alias)
	if l == nil {
		t.Fatal("ссылка не сохранена")
	}
	if l.URL != raw {
		t.Errorf("исходный адрес изменён: %q", l.URL)
	}
	if l.Owner != "anna_k" {
		t.Errorf("владелец %q, ожидали anna_k", l.Owner)
	}
	if !kbHas(r, "Открыть") || !kbHas(r, "Мои ссылки") {
		t.Error("после создания нет кнопок «Открыть» и «Мои ссылки»")
	}

	// FR-31: тот же адрес — новая ссылка с новым кодом.
	c.press("shorten")
	c.say(raw)
	alias2 := aliasFromCreated(t, c.press("auto"))
	if alias2 == alias {
		t.Error("для одного адреса выдан одинаковый код")
	}
	if countLinks(d) != before+2 {
		t.Errorf("создано %d ссылок, ожидали 2", countLinks(d)-before)
	}
}

// AT-16: FR-63-68.
func TestCreateLinkCustomAlias(t *testing.T) {
	c, d := newChat()
	c.login("anna_k", "pa55word-long")
	create := func(raw, alias string) Reply {
		c.press("shorten")
		c.say(raw)
		return c.say(alias)
	}

	r := create("https://example.org/a", "my-code_1")
	if msgText(r) != "Ссылка создана:\n"+testBase+"/r/my-code_1" || d.find("my-code_1") == nil {
		t.Errorf("свой код не использован: %q", msgText(r))
	}

	for _, a := range []string{"abc", strings.Repeat("z", 32), "Docs-Case", "docs-case"} {
		if r := create("https://example.org/b", a); !strings.HasPrefix(msgText(r), "Ссылка создана") {
			t.Errorf("допустимый код %q не принят: %q", a, msgText(r))
		}
	}

	// Занятый код: seed-ссылка docs-2026 (FR-66, FR-67); адрес повторно вводить не нужно (FR-65).
	r = create("https://example.org/busy", "docs-2026")
	if !strings.Contains(msgText(r), "Код docs-2026 уже занят") || !kbHas(r, "Создать автоматически") {
		t.Errorf("ответ на занятый код: %q", msgText(r))
	}
	r = c.say("Docs-2026") // регистр важен: это другой код
	if !strings.HasPrefix(msgText(r), "Ссылка создана") {
		t.Errorf("код Docs-2026 должен приниматься: %q", msgText(r))
	}
	if l := d.find("Docs-2026"); l == nil || l.URL != "https://example.org/busy" {
		t.Error("ссылка Docs-2026 сохранена с неверным адресом")
	}
}

// AT-16: недопустимые коды не создают ссылку и не требуют вводить адрес заново.
func TestCreateLinkInvalidAlias(t *testing.T) {
	c, d := newChat()
	c.login("anna_k", "pa55word-long")
	c.press("shorten")
	c.say("https://example.org/c")
	before := countLinks(d)
	for _, a := range []string{"ab", strings.Repeat("a", 33), "my code", "код123", "a!b"} {
		r := c.say(a)
		if !strings.Contains(msgText(r), "Код может содержать") || !kbHas(r, "Создать автоматически") {
			t.Errorf("код %q: ответ %q", a, msgText(r))
		}
		if s := d.sessions[1]; s.State != StateAwaitAlias || s.Draft != "https://example.org/c" {
			t.Errorf("код %q: бот не сохранил адрес и режим ввода кода", a)
		}
	}
	if countLinks(d) != before {
		t.Error("недопустимый код создал ссылку")
	}
}

// AT-07: FR-26-28.
func TestCreateLinkInvalidURL(t *testing.T) {
	c, d := newChat()
	c.login("anna_k", "pa55word-long")
	c.press("shorten")
	before := countLinks(d)
	const generic = "Это не похоже на ссылку"
	cases := []struct{ in, want string }{
		{"", generic},
		{"   ", generic},
		{"ftp://example.org/file", generic},
		{"javascript:alert(1)", generic},
		{"example.org/docs", generic},
		{"https://", generic},
		{"https://exa mple.org", "пробелов"},
		{"https://user:pass@example.org", "логина и пароля"},
		{"https://example.org/" + strings.Repeat("a", 2030), "слишком длинный"},
	}
	for _, c2 := range cases {
		r := c.say(c2.in)
		txt := msgText(r)
		if !strings.Contains(txt, c2.want) || !strings.Contains(txt, "Отправьте ссылку ещё раз") {
			t.Errorf("адрес %.40q: ответ %q", c2.in, txt)
		}
		if d.sessions[1].State != StateAwaitURL {
			t.Errorf("адрес %.40q: бот должен ждать адрес снова", c2.in)
		}
	}
	if countLinks(d) != before {
		t.Error("недопустимый адрес создал ссылку")
	}
}

// AT-06: допустимые адреса принимаются, пробелы по краям отбрасываются.
func TestCreateLinkValidURLs(t *testing.T) {
	c, d := newChat()
	c.login("anna_k", "pa55word-long")
	for _, u := range []string{
		"http://example.org",
		"https://example.org/a?x=1&y=2#frag",
		"https://example.org/" + strings.Repeat("a", 2028), // ровно 2048
	} {
		c.press("shorten")
		if r := c.say(u); !strings.Contains(msgText(r), "Адрес принят") {
			t.Errorf("адрес %.40q не принят: %q", u, msgText(r))
		}
	}
	c.press("shorten")
	c.say("  https://example.org/trim  ")
	if d.sessions[1].Draft != "https://example.org/trim" {
		t.Errorf("пробелы по краям не отброшены: %q", d.sessions[1].Draft)
	}
}

// FR-37: повторное нажатие «Создать автоматически» не создаёт вторую ссылку.
func TestDuplicateButtonPressCreatesOneLink(t *testing.T) {
	c, d := newChat()
	c.login("anna_k", "pa55word-long")
	before := countLinks(d)
	c.press("shorten")
	c.say("https://example.org/dup")
	first := c.press("auto")
	second := c.press("auto")
	if !strings.HasPrefix(msgText(first), "Ссылка создана") {
		t.Fatalf("первое нажатие: %q", msgText(first))
	}
	if len(second.Messages) != 0 {
		t.Errorf("повторное нажатие дало ответ: %q", msgText(second))
	}
	if countLinks(d) != before+1 {
		t.Errorf("создано %d ссылок, ожидали 1", countLinks(d)-before)
	}
}

// AT-10: FR-41-43. У student_01 13 ссылок, всего в демо-данных 23.
func TestListPaging(t *testing.T) {
	c, _ := newChat()
	c.login("student_01", "student-2026")
	r := c.press("my")
	if !strings.Contains(msgText(r), "Мои ссылки, страница 1\n") || !strings.Contains(msgText(r), "1. Ab3xY7q") {
		t.Errorf("первая страница: %q", msgText(r))
	}
	if n := kbCountPrefix(r, "Удалить "); n != 10 {
		t.Errorf("на первой странице %d кнопок удаления, ожидали 10", n)
	}
	if kbHas(r, "Назад") || !kbHas(r, "Далее") {
		t.Error("на первой странице должна быть только кнопка «Далее»")
	}

	r = c.press("next")
	if !r.Messages[0].Edit || !strings.Contains(msgText(r), "страница 2\n") {
		t.Errorf("вторая страница: %q", msgText(r))
	}
	if n := kbCountPrefix(r, "Удалить "); n != 3 {
		t.Errorf("на второй странице %d кнопок удаления, ожидали 3", n)
	}
	if !kbHas(r, "Назад") || kbHas(r, "Далее") {
		t.Error("на последней странице должна быть только кнопка «Назад»")
	}

	r = c.press("prev")
	if !strings.Contains(msgText(r), "страница 1\n") {
		t.Errorf("возврат на первую страницу: %q", msgText(r))
	}
}

// AT-10: FR-45, FR-46.
func TestListOwnLinksAndEmpty(t *testing.T) {
	c, d := newChat()
	c.login("anna_k", "pa55word-long")
	r := c.press("my")
	txt := msgText(r)
	if !strings.Contains(txt, "Мои ссылки, страница 1\n") || kbHas(r, "Далее") {
		t.Errorf("список anna_k: %q", txt)
	}
	for _, l := range d.links {
		if l.Owner != "anna_k" && strings.Contains(txt, l.Alias) {
			t.Errorf("в списке anna_k чужая ссылка %s (владелец %s)", l.Alias, l.Owner)
		}
	}

	n := c.other(2)
	n.login("newbie", "newbie-2026")
	r = n.press("my")
	if msgText(r) != "У вас пока нет ссылок." || !kbHas(r, "Сократить ссылку") {
		t.Errorf("пустой список: %q", msgText(r))
	}
}

// AT-10: FR-75 — длинный исходный адрес показывается сокращённо, сохранённый не меняется.
func TestListTruncatesLongURL(t *testing.T) {
	c, d := newChat()
	c.login("anna_k", "pa55word-long")
	txt := msgText(c.press("my"))
	limit := len([]rune("Исходная: ")) + MaxURLShown
	cut := false
	for _, line := range strings.Split(txt, "\n") {
		if strings.HasPrefix(line, "Исходная: ") {
			if len([]rune(line)) > limit {
				t.Errorf("строка длиннее %d символов: %q", limit, line)
			}
			if strings.HasSuffix(line, "...") {
				cut = true
			}
		}
	}
	if !cut {
		t.Error("длинный адрес не сокращён")
	}
	if l := d.find("docs-2026"); l == nil || len([]rune(l.URL)) <= MaxURLShown {
		t.Error("сохранённый адрес должен остаться полным")
	}
}

// AT-11: FR-47-51, FR-30.
func TestDeleteOwnLink(t *testing.T) {
	c, d := newChat()
	c.login("anna_k", "pa55word-long")

	r := c.press("del:Kp92LmT")
	if !strings.Contains(msgText(r), "Удалить ссылку Kp92LmT?") || !kbHas(r, "Да, удалить") || !kbHas(r, "Отмена") {
		t.Errorf("подтверждение удаления: %q", msgText(r))
	}
	r = c.press("no")
	if msgText(r) != "Удаление отменено. Ссылка Kp92LmT осталась." || d.find("Kp92LmT").Deleted {
		t.Errorf("после «Отмена» ссылка должна остаться: %q", msgText(r))
	}

	c.press("del:Kp92LmT")
	r = c.press("yes:Kp92LmT")
	if msgText(r) != "Ссылка Kp92LmT удалена." || !d.find("Kp92LmT").Deleted {
		t.Errorf("удаление: %q", msgText(r))
	}
	if strings.Contains(msgText(c.press("my")), "Kp92LmT") {
		t.Error("удалённая ссылка осталась в списке «Мои ссылки»")
	}
	// Ссылка уже удалена: подтверждение бот показывает, а ответ «ссылки уже нет» даёт сервер (UC-06).
	c.press("del:Kp92LmT")
	if got := msgText(c.press("yes:Kp92LmT")); got != "Ссылки Kp92LmT уже нет." {
		t.Errorf("повторное удаление: %q", got)
	}
	if got := msgText(c.press("yes:Kp92LmT")); got != "Ссылки Kp92LmT уже нет." {
		t.Errorf("повторное подтверждение: %q", got)
	}

	// FR-30: код удалённой ссылки остаётся занятым.
	c.press("shorten")
	c.say("https://example.org/z")
	if r := c.say("Kp92LmT"); !strings.Contains(msgText(r), "уже занят") {
		t.Errorf("код удалённой ссылки выдан повторно: %q", msgText(r))
	}
}

// AT-11: FR-52 — чужую ссылку удалить нельзя: права проверяет сервер при подтверждении (UC-06).
func TestDeleteForeignLinkForbidden(t *testing.T) {
	c, d := newChat()
	c.login("student_01", "student-2026")
	if got := msgText(c.press("del:Kp92LmT")); !strings.Contains(got, "Удалить ссылку Kp92LmT?") {
		t.Errorf("del: ответ %q", got)
	}
	if d.find("Kp92LmT").Deleted {
		t.Error("ссылка удалена до подтверждения")
	}
	if got := msgText(c.press("yes:Kp92LmT")); got != "Недостаточно прав." {
		t.Errorf("yes: ответ %q", got)
	}
	if d.find("Kp92LmT").Deleted {
		t.Error("чужая ссылка удалена")
	}
}

// AT-12: FR-53-58, FR-74.
func TestAdminActions(t *testing.T) {
	a, d := newChat()
	a.login("admin", "admin-2026")
	r := a.press("all")
	if !strings.Contains(msgText(r), "Все ссылки, страница 1\n") || !strings.Contains(msgText(r), "владелец") {
		t.Errorf("список администратора: %q", msgText(r))
	}
	for _, secret := range []string{"pa55word", "student-2026", "admin-2026", "newbie-2026"} {
		if strings.Contains(msgText(r), secret) {
			t.Errorf("в списке администратора виден пароль %q", secret)
		}
	}
	r = a.press("del:Ab3xY7q")
	if !strings.Contains(msgText(r), "Удалить ссылку Ab3xY7q пользователя student_01?") {
		t.Errorf("подтверждение администратора: %q", msgText(r))
	}
	if got := msgText(a.press("yes:Ab3xY7q")); got != "Ссылка Ab3xY7q удалена." || !d.find("Ab3xY7q").Deleted {
		t.Errorf("удаление чужой ссылки администратором: %q", got)
	}

	u := a.other(2)
	u.login("anna_k", "pa55word-long")
	for _, step := range []func() Reply{func() Reply { return u.say("/admin_links") }, func() Reply { return u.press("all") }} {
		got := step()
		if msgText(got) != "Недостаточно прав." || strings.Contains(msgText(got), "владелец") {
			t.Errorf("обычному пользователю открыт список всех ссылок: %q", msgText(got))
		}
	}
}

// AT-13: FR-60-62, FR-71, FR-19.
func TestFailureModes(t *testing.T) {
	c, d := newChat()
	c.login("anna_k", "pa55word-long")
	start := func() {
		c.press("shorten")
		c.say("https://example.org/f")
	}
	before := countLinks(d)

	start()
	d.SetFail("unavailable")
	r := c.press("auto")
	if !strings.Contains(msgText(r), "сервис временно недоступен") || strings.Contains(msgText(r), "Ссылка создана") {
		t.Errorf("сервис недоступен: %q", msgText(r))
	}

	start()
	d.SetFail("timeout")
	r = c.press("auto")
	if !strings.Contains(msgText(r), "Откройте «Мои ссылки»") || !kbHas(r, "Мои ссылки") {
		t.Errorf("нет ответа сервера: %q", msgText(r))
	}

	start()
	d.SetFail("codegen")
	r = c.press("auto")
	if msgText(r) != "Не удалось создать ссылку. Попробуйте ещё раз." {
		t.Errorf("не нашёлся свободный код: %q", msgText(r))
	}
	if countLinks(d) != before {
		t.Error("при сбое создана ссылка")
	}

	start()
	if r := c.press("auto"); !strings.HasPrefix(msgText(r), "Ссылка создана") {
		t.Errorf("после сбоя новая попытка должна проходить: %q", msgText(r))
	}

	d.SetFail("expired")
	r = c.press("my")
	if msgText(r) != "Сеанс закончился. Войдите ещё раз." || d.sessions[1].Role != RoleGuest {
		t.Errorf("сеанс закончился: %q", msgText(r))
	}
}

// AT-14: NFR-13 — неизвестный ввод не меняет данные и не останавливает бота.
func TestUnknownInputIsHarmless(t *testing.T) {
	g, d := newChat()
	u := g.other(2)
	u.login("anna_k", "pa55word-long")
	links, users := countLinks(d), len(d.users)
	for _, c := range []*tChat{g, u} {
		for _, step := range []func() Reply{
			func() Reply { return c.say("/nonexistent") },
			func() Reply { return c.say("абракадабра") },
			func() Reply { return c.say("???") },
		} {
			if r := step(); !strings.Contains(msgText(r), "Не понял") {
				t.Errorf("чат %d: ответ на неизвестный ввод %q", c.id, msgText(r))
			}
		}
	}
	// Неизвестная кнопка у вошедшего пользователя.
	if r := u.press("bogus"); !strings.Contains(msgText(r), "Не понял") {
		t.Errorf("ответ на неизвестную кнопку: %q", msgText(r))
	}
	if countLinks(d) != links || len(d.users) != users {
		t.Error("неизвестный ввод изменил данные")
	}
}

// FR-29, A-03: код от системы — 7 символов [A-Za-z0-9] (white-box для newAlias).
func TestNewAliasFormat(t *testing.T) {
	for i := 0; i < 1000; i++ {
		a := newAlias(7)
		if len(a) != 7 || !isAlnum(a) {
			t.Fatalf("newAlias(7) = %q", a)
		}
	}
}
