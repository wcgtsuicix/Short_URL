// Package e2e — сквозная проверка: кнопки бота вызывают настоящие обработчики REST API.
// Запросы идут по HTTP (httptest) через apiclient. По умолчанию вместо PostgreSQL используется
// хранилище в памяти с теми же правилами (занятый код, мягкое удаление, владелец, роли);
// если задана переменная TEST_DATABASE_URL, те же сценарии выполняются на настоящей PostgreSQL.
// Telegram здесь не участвует: бот получает обновления так же, как от адаптера telegram.
package e2e

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"short_url/internal/apiclient"
	"short_url/internal/bot/ui"
	"short_url/internal/http-server/router"
	libauth "short_url/internal/lib/auth"
	"short_url/internal/lib/logger/handlers/slogdiscard"
	"short_url/internal/storage/memory"
	"short_url/internal/storage/postgresql"
	"short_url/internal/storage/postgresql/pgtest"
)

// стенд

// backend - хранилище стенда: PostgreSQL, если задана TEST_DATABASE_URL, иначе память.
// Сценарии одинаковы для обоих: так проверяется работа бота и с настоящей базой данных.
type backend interface {
	router.Storage
	SetUserRole(login, role string) error
}

func newBackend(t *testing.T) backend {
	t.Helper()
	if !pgtest.Enabled() {
		return memory.New()
	}
	st, err := postgresql.New(pgtest.SchemaDSN(t))
	if err != nil {
		t.Fatalf("postgresql.New: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

type stand struct {
	t     *testing.T
	store backend
	srv   *httptest.Server
	api   *apiclient.Client
	bot   *ui.Bot
}

// newStand поднимает маршрутизатор из пакета router (тот же, что у cmd/short_url): те же обработчики,
// защита от повторов и проверка токена.
func newStand(t *testing.T) *stand {
	t.Helper()
	st := newBackend(t)
	tokens, err := libauth.NewTokenManager(strings.Repeat("s", 40), time.Hour)
	if err != nil {
		t.Fatalf("NewTokenManager: %v", err)
	}

	srv := httptest.NewServer(router.New(slogdiscard.NewDiscardLog(), st, tokens, router.Options{}))
	t.Cleanup(srv.Close)
	api := apiclient.New(srv.URL, 5*time.Second)
	return &stand{t: t, store: st, srv: srv, api: api, bot: ui.NewBot(api, srv.URL, 5*time.Second)}
}

type chat struct {
	t  *testing.T
	b  *ui.Bot
	id int64
}

func (s *stand) chat(id int64) *chat { return &chat{t: s.t, b: s.bot, id: id} }

func (c *chat) say(text string) ui.Reply {
	return c.b.Handle(ui.Update{ChatID: c.id, Text: text})
}

func (c *chat) press(data string) ui.Reply {
	return c.b.Handle(ui.Update{ChatID: c.id, Callback: data})
}

func text(r ui.Reply) string {
	if len(r.Messages) == 0 {
		return ""
	}
	return r.Messages[0].Text
}

func hasButton(r ui.Reply, label string) bool {
	return countButtons(r, label) > 0
}

func countButtons(r ui.Reply, prefix string) int {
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

// register проходит «Регистрация» → логин → пароль.
func (c *chat) register(loginName, password string) ui.Reply {
	c.press("reg")
	c.say(loginName)
	return c.say(password)
}

// login проходит «Войти» → логин → пароль.
func (c *chat) login(loginName, password string) ui.Reply {
	c.press("login")
	c.say(loginName)
	return c.say(password)
}

// shorten проходит «Сократить ссылку» → адрес → свой код (пустой — «Создать автоматически»).
func (c *chat) shorten(rawURL, alias string) ui.Reply {
	c.press("shorten")
	c.say(rawURL)
	if alias == "" {
		return c.press("auto")
	}
	return c.say(alias)
}

// get открывает короткий адрес как браузер, но редирект не выполняет.
func (s *stand) get(alias string) *http.Response {
	s.t.Helper()
	client := &http.Client{
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Get(s.srv.URL + "/r/" + alias)
	if err != nil {
		s.t.Fatalf("GET /r/%s: %v", alias, err)
	}
	_ = resp.Body.Close()
	return resp
}

func (s *stand) createdAlias(r ui.Reply) string {
	s.t.Helper()
	prefix := "Ссылка создана:\n" + s.srv.URL + "/r/"
	if !strings.HasPrefix(text(r), prefix) {
		s.t.Fatalf("ожидали сообщение о создании ссылки, получили %q", text(r))
	}
	return strings.TrimPrefix(text(r), prefix)
}

// сценарии

// AT-02, AT-03: регистрация и вход кнопками, роль и имя берутся из ответа сервера.
func TestRegisterAndLoginThroughServer(t *testing.T) {
	s := newStand(t)
	c := s.chat(1)

	if r := c.register("Anna_K", "password123"); !strings.Contains(text(r), "Регистрация завершена") || !r.DeleteUserMsg {
		t.Fatalf("регистрация: %q", text(r))
	}
	// FR-08, FR-09: тот же логин в другом регистре занят — это решает сервер (409).
	if r := s.chat(2).register("ANNA_K", "password123"); !strings.Contains(text(r), "уже занят") {
		t.Errorf("повторный логин: %q", text(r))
	}
	// FR-18: неверный пароль и несуществующий логин — одно сообщение.
	wrong := text(c.login("Anna_K", "wrong-pass-1"))
	if wrong != "Неверный логин или пароль." || text(c.login("nobody_1", "password123")) != wrong {
		t.Errorf("отказ входа: %q", wrong)
	}

	r := c.login("anna_k", "password123") // регистр логина не важен, имя берётся с сервера
	if text(r) != "Вы вошли как Anna_K." || !r.DeleteUserMsg {
		t.Fatalf("вход: %q", text(r))
	}
	if !hasButton(r, "Сократить ссылку") || !hasButton(r, "Мои ссылки") || hasButton(r, "Все ссылки") {
		t.Error("меню обычного пользователя неверно")
	}
}

// AT-06, AT-16: создание ссылки с кодом от системы и со своим кодом; переход по короткому адресу.
func TestCreateLinkThroughServer(t *testing.T) {
	s := newStand(t)
	c := s.chat(1)
	c.register("anna_k", "password123")
	c.login("anna_k", "password123")

	const target = "https://example.org/docs?id=17#intro"
	alias := s.createdAlias(c.shorten(target, ""))
	if len(alias) != 7 {
		t.Errorf("код от системы %q: нужно 7 символов", alias)
	}
	if resp := s.get(alias); resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != target {
		t.Errorf("переход по короткому адресу: %d, Location %q", resp.StatusCode, resp.Header.Get("Location"))
	}

	if got := s.createdAlias(c.shorten("https://example.org/a", "my-code_1")); got != "my-code_1" {
		t.Errorf("свой код: %q", got)
	}
	// FR-66, FR-67: код занят — 409 с сервера; адрес вводить заново не нужно (FR-65).
	b := s.chat(2)
	b.register("bob_2", "password123")
	b.login("bob_2", "password123")
	b.press("shorten")
	b.say("https://example.org/other")
	if r := b.say("my-code_1"); !strings.Contains(text(r), "Код my-code_1 уже занят") || !hasButton(r, "Создать автоматически") {
		t.Errorf("занятый код: %q", text(r))
	}
	if got := s.createdAlias(b.say("my-code_2")); got != "my-code_2" {
		t.Errorf("после занятого кода: %q", got)
	}
}

// AT-10: списки по 10 ссылок, «Далее» и «Назад» по признакам сервера, только свои ссылки.
func TestListPagingThroughServer(t *testing.T) {
	s := newStand(t)
	a, b := s.chat(1), s.chat(2)
	a.register("anna_k", "password123")
	a.login("anna_k", "password123")
	b.register("bob_2", "password123")
	b.login("bob_2", "password123")

	for i := 0; i < 12; i++ {
		s.createdAlias(a.shorten("https://example.org/p"+string(rune('a'+i)), ""))
	}
	s.createdAlias(b.shorten("https://example.org/bob", "bob-only"))

	r := a.press("my")
	if !strings.Contains(text(r), "Мои ссылки, страница 1") || countButtons(r, "Удалить ") != 10 {
		t.Errorf("первая страница: %q, кнопок удаления %d", text(r), countButtons(r, "Удалить "))
	}
	if hasButton(r, "Назад") || !hasButton(r, "Далее") {
		t.Error("на первой странице нужна только «Далее»")
	}
	if strings.Contains(text(r), "bob-only") {
		t.Error("в списке Анны чужая ссылка")
	}
	r = a.press("next")
	if !strings.Contains(text(r), "страница 2") || countButtons(r, "Удалить ") != 2 || !r.Messages[0].Edit {
		t.Errorf("вторая страница: %q", text(r))
	}
	if !hasButton(r, "Назад") || hasButton(r, "Далее") {
		t.Error("на последней странице нужна только «Назад»")
	}
	if r := b.press("my"); !strings.Contains(text(r), "bob-only") || countButtons(r, "Удалить ") != 1 {
		t.Errorf("список Боба: %q", text(r))
	}
}

// AT-11: удаление кнопками; код удалённой ссылки остаётся занятым; чужую ссылку удалить нельзя.
func TestDeleteThroughServer(t *testing.T) {
	s := newStand(t)
	a, b := s.chat(1), s.chat(2)
	a.register("anna_k", "password123")
	a.login("anna_k", "password123")
	b.register("bob_2", "password123")
	b.login("bob_2", "password123")
	alias := s.createdAlias(a.shorten("https://example.org/a", "docs-2026"))

	// Чужая ссылка: 403 с сервера, ссылка жива.
	b.press("del:" + alias)
	if got := text(b.press("yes:" + alias)); got != "Недостаточно прав." {
		t.Errorf("чужая ссылка: %q", got)
	}
	if s.get(alias).StatusCode != http.StatusFound {
		t.Error("чужая ссылка удалена")
	}

	if got := text(a.press("del:" + alias)); !strings.Contains(got, "Удалить ссылку docs-2026?") {
		t.Errorf("подтверждение: %q", got)
	}
	if got := text(a.press("no")); got != "Удаление отменено. Ссылка docs-2026 осталась." {
		t.Errorf("отмена: %q", got)
	}
	a.press("del:" + alias)
	if got := text(a.press("yes:" + alias)); got != "Ссылка docs-2026 удалена." {
		t.Errorf("удаление: %q", got)
	}
	if s.get(alias).StatusCode != http.StatusNotFound {
		t.Error("удалённая ссылка должна давать 404")
	}
	if strings.Contains(text(a.press("my")), "docs-2026") {
		t.Error("удалённая ссылка осталась в списке")
	}
	a.press("del:" + alias)
	if got := text(a.press("yes:" + alias)); got != "Ссылки docs-2026 уже нет." {
		t.Errorf("повторное удаление: %q", got)
	}
	// FR-30: код удалённой ссылки повторно не выдаётся.
	a.press("shorten")
	a.say("https://example.org/z")
	if r := a.say("docs-2026"); !strings.Contains(text(r), "уже занят") {
		t.Errorf("код удалённой ссылки выдан повторно: %q", text(r))
	}
}

// AT-12: администратор видит все ссылки с владельцем и удаляет чужие; обычный пользователь — нет.
func TestAdminThroughServer(t *testing.T) {
	s := newStand(t)
	u, adm := s.chat(1), s.chat(2)
	u.register("anna_k", "password123")
	u.login("anna_k", "password123")
	s.createdAlias(u.shorten("https://example.org/a", "anna-link"))

	adm.register("boss_1", "password123")
	if err := s.store.SetUserRole("boss_1", "admin"); err != nil {
		s.t.Fatalf("SetUserRole: %v", err)
	} // как cmd/admin при подготовке стенда
	r := adm.login("boss_1", "password123")
	if !hasButton(r, "Все ссылки") {
		t.Fatal("в меню администратора нет «Все ссылки»")
	}
	r = adm.press("all")
	if !strings.Contains(text(r), "anna-link, владелец anna_k\n"+s.srv.URL+"/r/anna-link\nИсходная:") {
		t.Errorf("список администратора: %q", text(r))
	}
	if got := text(adm.press("del:anna-link")); !strings.Contains(got, "Удалить ссылку anna-link пользователя anna_k?") {
		t.Errorf("подтверждение: %q", got)
	}
	if got := text(adm.press("yes:anna-link")); got != "Ссылка anna-link удалена." {
		t.Errorf("удаление чужой ссылки администратором: %q", got)
	}

	// Обычный пользователь: бот не показывает кнопку, а сервер сам отвечает 403 (NFR-03).
	if got := text(u.press("all")); got != "Недостаточно прав." {
		t.Errorf("кнопка «Все ссылки» у пользователя: %q", got)
	}
	res, err := s.api.Login(context.Background(), "anna_k", "password123")
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if _, err := s.api.ListLinks(context.Background(), res.Token, 1, true); !errors.Is(err, apiclient.ErrForbidden) {
		t.Errorf("прямой запрос списка администратора: ошибка %v, ожидали отказ 403", err)
	}
}

// FR-60: сервер выключен — бот сообщает о недоступности и не рапортует об успехе.
func TestServerDownThroughBot(t *testing.T) {
	s := newStand(t)
	c := s.chat(1)
	c.register("anna_k", "password123")
	c.login("anna_k", "password123")
	s.srv.Close()

	r := c.press("my")
	if !strings.Contains(text(r), "сервис временно недоступен") {
		t.Errorf("список при выключенном сервере: %q", text(r))
	}
	c.press("shorten")
	c.say("https://example.org/a")
	r = c.press("auto")
	if !strings.Contains(text(r), "сервис временно недоступен") || strings.Contains(text(r), "Ссылка создана") {
		t.Errorf("создание при выключенном сервере: %q", text(r))
	}
}

// NFR-02, AT-13: если сервер не отвечает, бот сообщает об отказе в пределах срока ожидания,
// а не зависает. В работе срок 5 с (отказ не позже 6 с); в тесте он уменьшен до 300 мс.
func TestBotReportsSlowServerInTime(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-time.After(5 * time.Second):
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) }) // выполняется до srv.Close: зависшие запросы отпускаются

	const wait = 300 * time.Millisecond
	bot := ui.NewBot(apiclient.New(srv.URL, wait), srv.URL, wait)
	c := &chat{t: t, b: bot, id: 1}
	c.press("login")
	c.say("anna_k")

	start := time.Now()
	r := c.say("password123")
	elapsed := time.Since(start)

	if !strings.Contains(text(r), "Не получили ответ") {
		t.Errorf("ответ при зависшем сервере: %q", text(r))
	}
	if elapsed < wait || elapsed > wait+700*time.Millisecond {
		t.Errorf("отказ показан через %v, ожидали около %v", elapsed, wait)
	}
	if strings.Contains(text(r), "Вы вошли") {
		t.Error("при зависшем сервере нельзя сообщать об успехе")
	}
}

// FR-37: при повторной доставке одного и того же обновления Telegram ссылка создаётся один раз
// (бот пропускает повтор, а сервер защищён ключом tg-<номер обновления>).
func TestRedeliveredUpdateCreatesOneLink(t *testing.T) {
	s := newStand(t)
	c := s.chat(1)
	c.register("anna_k", "password123")
	c.login("anna_k", "password123")

	s.bot.Handle(ui.Update{ChatID: 1, Callback: "shorten", UpdateID: 900})
	s.bot.Handle(ui.Update{ChatID: 1, Text: "https://example.org/once", UpdateID: 901})
	first := s.bot.Handle(ui.Update{ChatID: 1, Callback: "auto", UpdateID: 902})
	again := s.bot.Handle(ui.Update{ChatID: 1, Callback: "auto", UpdateID: 902}) // повторная доставка

	alias := s.createdAlias(first)
	if len(again.Messages) != 0 {
		t.Errorf("повторное обновление должно быть пропущено, получили %q", text(again))
	}
	r := c.press("my")
	if countButtons(r, "Удалить ") != 1 || !strings.Contains(text(r), alias) {
		t.Errorf("после повторной доставки должна быть одна ссылка %s: %q", alias, text(r))
	}
}

// То же на уровне сервера: тот же ключ в повторном запросе даёт ту же ссылку, а не вторую.
func TestSameKeyReturnsSameLinkThroughServer(t *testing.T) {
	s := newStand(t)
	c := s.chat(1)
	c.register("anna_k", "password123")
	res, err := s.api.Login(context.Background(), "anna_k", "password123")
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	ctx := apiclient.WithIdempotencyKey(context.Background(), "tg-777")
	a1, err1 := s.api.CreateLink(ctx, res.Token, "https://example.org/k", "")
	a2, err2 := s.api.CreateLink(ctx, res.Token, "https://example.org/k", "")
	if err1 != nil || err2 != nil || a1 != a2 {
		t.Fatalf("ключ tg-777: %q (%v) и %q (%v); ожидали один код", a1, err1, a2, err2)
	}
	page, err := s.api.ListLinks(context.Background(), res.Token, 1, false)
	if err != nil || len(page.Links) != 1 {
		t.Errorf("в списке %d ссылок (%v), ожидали 1", len(page.Links), err)
	}
}
