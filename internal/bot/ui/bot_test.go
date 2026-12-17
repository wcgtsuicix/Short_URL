package ui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"short_url/internal/apiclient"
)

// Тесты связи бота с сервером: бот проверяется на заглушке Backend, которая отвечает
// так, как отвечал бы сервер (коды и ошибки по ЛР3, D.4). Сценарии на данных «сервера в памяти»
// находятся в demo_test.go.

type stubBackend struct {
	login  func(login, password string) (apiclient.LoginResult, error)
	create func(token, rawURL, alias string) (string, error)
	list   func(token string, page int, all bool) (apiclient.LinkPage, error)
	del    func(token, alias string) error

	pages      []int    // номера запрошенных страниц списка
	keys       []string // ключи Idempotency-Key, с которыми вызывалось создание ссылки
	noDeadline bool     // хотя бы один запрос ушёл без ограничения по времени (FR-61)
}

func (s *stubBackend) deadline(ctx context.Context) {
	if _, ok := ctx.Deadline(); !ok {
		s.noDeadline = true
	}
}

func (s *stubBackend) Register(ctx context.Context, login, password string) error {
	s.deadline(ctx)
	return nil
}

func (s *stubBackend) Login(ctx context.Context, login, password string) (apiclient.LoginResult, error) {
	s.deadline(ctx)
	if s.login == nil {
		return apiclient.LoginResult{}, errors.New("не ожидалось")
	}
	return s.login(login, password)
}

func (s *stubBackend) CreateLink(ctx context.Context, token, rawURL, alias string) (string, error) {
	s.deadline(ctx)
	s.keys = append(s.keys, apiclient.IdempotencyKey(ctx))
	if s.create == nil {
		return "", errors.New("не ожидалось")
	}
	return s.create(token, rawURL, alias)
}

func (s *stubBackend) ListLinks(ctx context.Context, token string, page int, all bool) (apiclient.LinkPage, error) {
	s.deadline(ctx)
	s.pages = append(s.pages, page)
	if s.list == nil {
		return apiclient.LinkPage{}, errors.New("не ожидалось")
	}
	return s.list(token, page, all)
}

func (s *stubBackend) DeleteLink(ctx context.Context, token, alias string) error {
	s.deadline(ctx)
	if s.del == nil {
		return errors.New("не ожидалось")
	}
	return s.del(token, alias)
}

const stubBase = "http://localhost:8080"

// loggedIn возвращает бота и чат, в котором уже выполнен вход с заданной ролью.
func loggedIn(t *testing.T, s *stubBackend, role string) (*Bot, *tChatB) {
	t.Helper()
	s.login = func(login, password string) (apiclient.LoginResult, error) {
		return apiclient.LoginResult{
			Token: "tok-1", Login: "anna_k", Role: role, ExpiresAt: time.Now().Add(time.Hour),
		}, nil
	}
	b := NewBot(s, stubBase, time.Second)
	c := &tChatB{b: b, id: 1}
	c.press("login")
	c.say("anna_k")
	r := c.say("pa55word-long")
	if !strings.Contains(msgText(r), "Вы вошли как anna_k") {
		t.Fatalf("вход не удался: %q", msgText(r))
	}
	return b, c
}

type tChatB struct {
	b  *Bot
	id int64
}

func (c *tChatB) say(text string) Reply   { return c.b.Handle(Update{ChatID: c.id, Text: text}) }
func (c *tChatB) press(data string) Reply { return c.b.Handle(Update{ChatID: c.id, Callback: data}) }

// FR-21, NFR-03: токен от сервера хранится в сеансе и уходит в каждый защищённый запрос;
// пароль нигде не сохраняется (FR-72).
func TestBotKeepsAndSendsToken(t *testing.T) {
	var tokens []string
	s := &stubBackend{}
	b, c := loggedIn(t, s, "user")
	s.create = func(token, rawURL, alias string) (string, error) {
		tokens = append(tokens, token)
		return "Ab3xY7q", nil
	}
	s.list = func(token string, page int, all bool) (apiclient.LinkPage, error) {
		tokens = append(tokens, token)
		return apiclient.LinkPage{}, nil
	}
	s.del = func(token, alias string) error {
		tokens = append(tokens, token)
		return nil
	}

	c.press("shorten")
	c.say("https://example.org/a")
	c.press("auto")
	c.press("my")
	c.press("del:Ab3xY7q")
	c.press("yes:Ab3xY7q")
	if len(tokens) != 3 {
		t.Fatalf("запросов с токеном %d, ожидали 3", len(tokens))
	}
	for _, tok := range tokens {
		if tok != "tok-1" {
			t.Errorf("в запрос ушёл токен %q", tok)
		}
	}
	sess := b.sessions[1]
	if sess.Token != "tok-1" || sess.Pending != "" {
		t.Errorf("сеанс: токен %q, введённый логин %q", sess.Token, sess.Pending)
	}

	c.press("logout")
	if b.sessions[1].Token != "" {
		t.Error("после «Выйти» токен остался в сеансе")
	}
	if s.noDeadline {
		t.Error("запрос к серверу отправлен без ограничения по времени (FR-61)")
	}
}

// FR-20: сервер ответил 401 — токен не действует, бот просит войти заново.
func TestBotServerUnauthorizedEndsSession(t *testing.T) {
	steps := map[string]func(c *tChatB) Reply{
		"создание": func(c *tChatB) Reply {
			c.press("shorten")
			c.say("https://example.org/a")
			return c.press("auto")
		},
		"список": func(c *tChatB) Reply { return c.press("my") },
		"удаление": func(c *tChatB) Reply {
			c.press("del:Ab3xY7q")
			return c.press("yes:Ab3xY7q")
		},
	}
	for name, step := range steps {
		s := &stubBackend{
			create: func(string, string, string) (string, error) { return "", apiclient.ErrUnauthorized },
			list: func(string, int, bool) (apiclient.LinkPage, error) {
				return apiclient.LinkPage{}, apiclient.ErrUnauthorized
			},
			del: func(string, string) error { return apiclient.ErrUnauthorized },
		}
		b, c := loggedIn(t, s, "user")
		r := step(c)
		if msgText(r) != "Сеанс закончился. Войдите ещё раз." || !kbHas(r, "Войти") {
			t.Errorf("%s: ответ %q", name, msgText(r))
		}
		if sess := b.sessions[1]; sess.Role != RoleGuest || sess.Token != "" {
			t.Errorf("%s: сеанс не очищен: %+v", name, sess)
		}
	}
}

// FR-60-62: сбои сервера при входе — сообщение без ложного успеха, пароль удалён из чата.
func TestBotLoginServerFailures(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{apiclient.ErrTimeout, "Не получили ответ от сервиса"},
		{apiclient.ErrUnavailable, "сервис временно недоступен"},
		{apiclient.ErrServer, "сервис временно недоступен"},
		{apiclient.ErrUnauthorized, "Неверный логин или пароль."},
		{apiclient.ErrInvalid, "Неверный логин или пароль."},
	}
	for _, tc := range cases {
		tc := tc
		s := &stubBackend{login: func(string, string) (apiclient.LoginResult, error) {
			return apiclient.LoginResult{}, tc.err
		}}
		b := NewBot(s, stubBase, time.Second)
		c := &tChatB{b: b, id: 1}
		c.press("login")
		c.say("anna_k")
		r := c.say("pa55word-long")
		if !strings.Contains(msgText(r), tc.want) || !r.DeleteUserMsg {
			t.Errorf("%v: ответ %q, удаление пароля %v", tc.err, msgText(r), r.DeleteUserMsg)
		}
		if sess := b.sessions[1]; sess.Role != RoleGuest || sess.State != StateIdle {
			t.Errorf("%v: после сбоя входа сеанс %+v", tc.err, sess)
		}
	}
}

// FR-62: при неизвестном результате создания бот просит проверить «Мои ссылки».
func TestBotCreateTimeoutAsksToCheckList(t *testing.T) {
	s := &stubBackend{}
	_, c := loggedIn(t, s, "user")
	s.create = func(string, string, string) (string, error) { return "", apiclient.ErrTimeout }
	c.press("shorten")
	c.say("https://example.org/a")
	r := c.press("auto")
	if !strings.Contains(msgText(r), "Откройте «Мои ссылки»") || !kbHas(r, "Мои ссылки") || strings.Contains(msgText(r), "Ссылка создана") {
		t.Errorf("ответ %q", msgText(r))
	}
}

// FR-66, FR-67: сервер ответил 409 на свой код — бот просит другой код, адрес вводить заново не нужно.
func TestBotAliasConflictKeepsDraft(t *testing.T) {
	s := &stubBackend{}
	b, c := loggedIn(t, s, "user")
	s.create = func(token, rawURL, alias string) (string, error) {
		if alias == "docs-2026" {
			return "", apiclient.ErrConflict
		}
		return alias, nil
	}
	c.press("shorten")
	c.say("https://example.org/a")
	r := c.say("docs-2026")
	if !strings.Contains(msgText(r), "Код docs-2026 уже занят") || !kbHas(r, "Создать автоматически") {
		t.Errorf("ответ %q", msgText(r))
	}
	if sess := b.sessions[1]; sess.State != StateAwaitAlias || sess.Draft != "https://example.org/a" {
		t.Errorf("сеанс после 409: %+v", sess)
	}
	r = c.say("docs-2027")
	if msgText(r) != "Ссылка создана:\n"+stubBase+"/r/docs-2027" {
		t.Errorf("второй код: %q", msgText(r))
	}
}

// FR-70, FR-71: сервер не нашёл свободный код — сообщение из макета М12, ссылка не создаётся.
func TestBotAliasGenerationFailed(t *testing.T) {
	s := &stubBackend{}
	_, c := loggedIn(t, s, "user")
	s.create = func(string, string, string) (string, error) { return "", apiclient.ErrAliasGeneration }
	c.press("shorten")
	c.say("https://example.org/a")
	if msgText(c.press("auto")) != "Не удалось создать ссылку. Попробуйте ещё раз." {
		t.Error("нет сообщения М12")
	}
}

// Сервер отклонил данные, которые бот уже проверил: бот не молчит и не пишет «Ссылка создана».
func TestBotServerRejectsInput(t *testing.T) {
	s := &stubBackend{}
	_, c := loggedIn(t, s, "user")
	s.create = func(string, string, string) (string, error) { return "", apiclient.ErrInvalid }
	c.press("shorten")
	c.say("https://example.org/a")
	r := c.press("auto")
	if !strings.Contains(msgText(r), "Сервер не принял данные") || strings.Contains(msgText(r), "Ссылка создана") {
		t.Errorf("ответ %q", msgText(r))
	}
}

// FR-24, FR-36: короткий адрес строится от BASE_URL; кнопка «Открыть» — для публичного адреса.
func TestBotShortURLUsesBaseURL(t *testing.T) {
	s := &stubBackend{}
	b, c := loggedIn(t, s, "user")
	b.baseURL = "https://short.example.org"
	s.create = func(string, string, string) (string, error) { return "Ab3xY7q", nil }
	c.press("shorten")
	c.say("https://example.org/a")
	r := c.press("auto")
	if msgText(r) != "Ссылка создана:\nhttps://short.example.org/r/Ab3xY7q" {
		t.Errorf("сообщение %q", msgText(r))
	}
	if got := r.Messages[0].Keyboard[0][0]; got.Text != "Открыть" || got.URL != "https://short.example.org/r/Ab3xY7q" {
		t.Errorf("кнопка «Открыть»: %+v", got)
	}
}

// FR-54: роль могли отозвать после входа; сервер ответил 403 — бот показывает отказ.
func TestBotAdminListForbiddenByServer(t *testing.T) {
	s := &stubBackend{}
	_, c := loggedIn(t, s, "admin")
	s.list = func(token string, page int, all bool) (apiclient.LinkPage, error) {
		return apiclient.LinkPage{}, apiclient.ErrForbidden
	}
	if got := msgText(c.press("all")); got != "Недостаточно прав." {
		t.Errorf("ответ %q", got)
	}
}

// Страница опустела, пока список был открыт: бот показывает первую, а не пустое сообщение.
func TestBotListFallsBackToFirstPage(t *testing.T) {
	s := &stubBackend{}
	_, c := loggedIn(t, s, "user")
	s.list = func(token string, page int, all bool) (apiclient.LinkPage, error) {
		if page == 2 {
			return apiclient.LinkPage{Page: 2, HasPrev: true}, nil
		}
		return apiclient.LinkPage{
			Page: 1, HasNext: true,
			Links: []apiclient.Link{{Alias: "Ab3xY7q", URL: "https://example.org/a", CreatedAt: time.Now()}},
		}, nil
	}
	r := c.press("my")
	if !strings.Contains(msgText(r), "Мои ссылки, страница 1") || !kbHas(r, "Далее") {
		t.Fatalf("первая страница: %q", msgText(r))
	}
	r = c.press("next")
	if !strings.Contains(msgText(r), "Мои ссылки, страница 1") || !r.Messages[0].Edit {
		t.Errorf("после опустевшей страницы: %q", msgText(r))
	}
	if len(s.pages) != 3 || s.pages[0] != 1 || s.pages[1] != 2 || s.pages[2] != 1 {
		t.Errorf("запрошены страницы %v, ожидали [1 2 1]", s.pages)
	}
}

// FR-43: «Далее» зависит от признака сервера, «Назад» — от номера страницы.
func TestBotListNavigationFollowsServer(t *testing.T) {
	s := &stubBackend{}
	_, c := loggedIn(t, s, "user")
	one := []apiclient.Link{{Alias: "Ab3xY7q", URL: "https://example.org/a", CreatedAt: time.Now()}}
	s.list = func(token string, page int, all bool) (apiclient.LinkPage, error) {
		return apiclient.LinkPage{Page: page, HasNext: page < 3, HasPrev: page > 1, Links: one}, nil
	}
	r := c.press("my")
	if kbHas(r, "Назад") || !kbHas(r, "Далее") {
		t.Error("страница 1: нужна только «Далее»")
	}
	r = c.press("next")
	if !kbHas(r, "Назад") || !kbHas(r, "Далее") {
		t.Error("страница 2: нужны «Назад» и «Далее»")
	}
	r = c.press("next")
	if !kbHas(r, "Назад") || kbHas(r, "Далее") {
		t.Error("страница 3: нужна только «Назад»")
	}
}

// FR-57: в подтверждении администратор видит владельца чужой ссылки; своя ссылка — без имени.
func TestBotAdminConfirmNamesOwner(t *testing.T) {
	s := &stubBackend{}
	_, c := loggedIn(t, s, "admin")
	s.list = func(token string, page int, all bool) (apiclient.LinkPage, error) {
		return apiclient.LinkPage{Page: 1, Links: []apiclient.Link{
			{Alias: "Ab3xY7q", URL: "https://example.org/a", Owner: "student_01", CreatedAt: time.Now()},
			{Alias: "Own1234", URL: "https://example.org/b", Owner: "ANNA_K", CreatedAt: time.Now()},
		}}, nil
	}
	r := c.press("all")
	if !strings.Contains(msgText(r), "владелец student_01") {
		t.Fatalf("список: %q", msgText(r))
	}
	if got := msgText(c.press("del:Ab3xY7q")); !strings.Contains(got, "Удалить ссылку Ab3xY7q пользователя student_01?") {
		t.Errorf("подтверждение чужой ссылки: %q", got)
	}
	if got := msgText(c.press("del:Own1234")); strings.Contains(got, "пользователя") {
		t.Errorf("для своей ссылки имя владельца не нужно: %q", got)
	}
}

// FR-51, FR-52, FR-60: ответы сервера на удаление.
func TestBotDeleteServerAnswers(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{nil, "Ссылка Ab3xY7q удалена."},
		{apiclient.ErrNotFound, "Ссылки Ab3xY7q уже нет."},
		{apiclient.ErrForbidden, "Недостаточно прав."},
		{apiclient.ErrUnavailable, "сервис временно недоступен"},
		{apiclient.ErrTimeout, "Не получили ответ от сервиса"},
	}
	for _, tc := range cases {
		tc := tc
		s := &stubBackend{}
		_, c := loggedIn(t, s, "user")
		s.del = func(string, string) error { return tc.err }
		c.press("del:Ab3xY7q")
		r := c.press("yes:Ab3xY7q")
		if !strings.Contains(msgText(r), tc.want) {
			t.Errorf("%v: ответ %q, ожидали %q", tc.err, msgText(r), tc.want)
		}
		if tc.err != nil && strings.Contains(msgText(r), "удалена") {
			t.Errorf("%v: ложный успех: %q", tc.err, msgText(r))
		}
	}
}

// Срок ожидания ответа сервера по умолчанию — 5 секунд (FR-61).
func TestBotDefaultTimeout(t *testing.T) {
	if b := NewBot(&stubBackend{}, stubBase, 0); b.timeout != 5*time.Second {
		t.Errorf("срок ожидания %v, ожидали 5s", b.timeout)
	}
	if b := NewBot(&stubBackend{}, stubBase+"/", 3*time.Second); b.timeout != 3*time.Second || b.baseURL != stubBase {
		t.Errorf("срок %v, адрес %q", b.timeout, b.baseURL)
	}
}

// Команды /fail и /reset только для скриншотов: сбой срабатывает один раз и только там, где нужно.
func TestFaultBackendCodegenOnlyForAutoAlias(t *testing.T) {
	c, d := newChat()
	c.login("anna_k", "pa55word-long")
	d.SetFail("codegen")

	c.press("shorten")
	c.say("https://example.org/own")
	if r := c.say("my-own-code"); !strings.HasPrefix(msgText(r), "Ссылка создана") {
		t.Fatalf("свой код не должен попадать под сбой codegen: %q", msgText(r))
	}
	c.press("shorten")
	c.say("https://example.org/auto")
	if r := c.press("auto"); msgText(r) != "Не удалось создать ссылку. Попробуйте ещё раз." {
		t.Errorf("автоматический код: %q", msgText(r))
	}
	c.press("shorten")
	c.say("https://example.org/auto2")
	if r := c.press("auto"); !strings.HasPrefix(msgText(r), "Ссылка создана") {
		t.Errorf("сбой должен сработать один раз: %q", msgText(r))
	}
}

func TestFaultBackendExpiredDoesNotAffectGuestLogin(t *testing.T) {
	c, d := newChat()
	d.SetFail("expired")
	if r := c.login("anna_k", "pa55word-long"); !strings.Contains(msgText(r), "Вы вошли как anna_k") {
		t.Fatalf("вход гостя не должен тратить сбой expired: %q", msgText(r))
	}
	if r := c.press("my"); msgText(r) != "Сеанс закончился. Войдите ещё раз." {
		t.Errorf("первое защищённое действие должно получить сбой: %q", msgText(r))
	}
}

func TestBotResetClearsSessionsAndFault(t *testing.T) {
	c, d := newChat()
	c.login("anna_k", "pa55word-long")
	d.SetFail("timeout")
	d.Reset()
	if r := c.press("my"); msgText(r) != "Эта функция доступна после входа." {
		t.Errorf("после сброса бот должен считать чат гостевым: %q", msgText(r))
	}
	if r := c.login("anna_k", "pa55word-long"); !strings.Contains(msgText(r), "Вы вошли как anna_k") {
		t.Errorf("после сброса назначенный сбой должен быть снят: %q", msgText(r))
	}
}

// Навигация: на экранах со списками есть «В главное меню», а переход показывает экран
// на месте предыдущего сообщения (Edit), а не добавляет новое в чат.
func TestListScreensHaveMainMenuButton(t *testing.T) {
	c, _ := newChat()
	c.login("admin", "admin-2026")
	for _, action := range []string{"my", "all"} {
		r := c.press(action)
		if !kbHas(r, "В главное меню") || !r.Messages[0].Edit {
			t.Errorf("%s: нужна кнопка «В главное меню» и замена сообщения, получили %q (Edit=%v)", action, msgText(r), r.Messages[0].Edit)
		}
	}
	// На второй странице кнопка тоже есть.
	c.press("all")
	if r := c.press("next"); !kbHas(r, "В главное меню") || !kbHas(r, "Назад") {
		t.Error("на следующей странице нет «В главное меню» или «Назад»")
	}
}

// Пустые экраны не оставляют человека без выхода: рядом с «Сократить ссылку» есть возврат в меню.
func TestEmptyListsOfferMainMenu(t *testing.T) {
	c, _ := newChat()
	c.login("newbie", "newbie-2026")
	r := c.press("my")
	if msgText(r) != "У вас пока нет ссылок." || !kbHas(r, "Сократить ссылку") || !kbHas(r, "В главное меню") || !r.Messages[0].Edit {
		t.Errorf("пустой список: %q", msgText(r))
	}

	s := &stubBackend{}
	_, a := loggedIn(t, s, "admin")
	s.list = func(string, int, bool) (apiclient.LinkPage, error) { return apiclient.LinkPage{Page: 1}, nil }
	r = a.press("all")
	if msgText(r) != "Ссылок пока нет." || !kbHas(r, "В главное меню") || !r.Messages[0].Edit {
		t.Errorf("пустой список администратора: %q", msgText(r))
	}
}

// «В главное меню» заменяет текущий экран меню по роли и прерывает ввод.
func TestMainMenuButtonReturnsMenu(t *testing.T) {
	c, d := newChat()
	c.login("admin", "admin-2026")
	c.press("my")
	r := c.press("menu")
	if msgText(r) != "Вы вошли как admin. Выберите действие." || !r.Messages[0].Edit ||
		!kbHas(r, "Все ссылки") || !kbHas(r, "Сократить ссылку") {
		t.Errorf("меню администратора: %q (Edit=%v)", msgText(r), r.Messages[0].Edit)
	}

	c.press("shorten")
	c.press("menu")
	if st := d.sessions[1].State; st != StateIdle {
		t.Errorf("после «В главное меню» состояние %v, ожидали Idle", st)
	}
	if r := c.say("https://example.org/x"); !strings.Contains(msgText(r), "Не понял") {
		t.Errorf("адрес после возврата в меню не должен приниматься: %q", msgText(r))
	}

	g := c.other(2) // гость
	if r := g.press("menu"); !kbHas(r, "Войти") || kbHas(r, "Мои ссылки") {
		t.Errorf("меню гостя: %q", msgText(r))
	}
}

func TestMainMenuButtonChecksSession(t *testing.T) {
	c, d := newChat()
	c.login("anna_k", "pa55word-long")
	d.sessions[1].ExpiresAt = time.Now().Add(-time.Minute)
	if r := c.press("menu"); msgText(r) != "Сеанс закончился. Войдите ещё раз." {
		t.Errorf("ответ %q", msgText(r))
	}
}

// Список администратора: вторая строка каждой ссылки — полный короткий адрес (BASE_URL/r/код).
func TestAdminListShowsFullShortURL(t *testing.T) {
	c, _ := newChat()
	c.login("admin", "admin-2026")
	r := c.press("all")
	want := "1. Ab3xY7q, владелец student_01\n" + testBase + "/r/Ab3xY7q\nИсходная: "
	if !strings.Contains(msgText(r), want) {
		t.Errorf("в списке администратора нет полного короткого адреса:\n%s", msgText(r))
	}
}

// После удаления предлагается вернуться в тот список, откуда удаляли, или в главное меню;
// сообщение с подтверждением заменяется результатом (кнопки «Да, удалить» не остаются).
func TestAfterDeleteOffersSameListAndMenu(t *testing.T) {
	// Администратор удаляет из «Все ссылки».
	c, _ := newChat()
	c.login("admin", "admin-2026")
	c.press("all")
	c.press("del:Ab3xY7q")
	r := c.press("yes:Ab3xY7q")
	if msgText(r) != "Ссылка Ab3xY7q удалена." || !r.Messages[0].Edit {
		t.Fatalf("результат удаления: %q (Edit=%v)", msgText(r), r.Messages[0].Edit)
	}
	if !kbHas(r, "Все ссылки") || !kbHas(r, "В главное меню") || kbHas(r, "Мои ссылки") || kbHas(r, "Да, удалить") {
		t.Error("после удаления из «Все ссылки» нужны «Все ссылки» и «В главное меню»")
	}

	// Пользователь удаляет из «Мои ссылки».
	u := c.other(2)
	u.login("student_01", "student-2026")
	u.press("my")
	u.press("del:x7Qw2Zk")
	r = u.press("yes:x7Qw2Zk")
	if !kbHas(r, "Мои ссылки") || !kbHas(r, "В главное меню") || kbHas(r, "Все ссылки") {
		t.Error("после удаления из «Мои ссылки» нужны «Мои ссылки» и «В главное меню»")
	}

	// Тот же выбор после отмены, «ссылки уже нет» и отказа.
	u.press("del:x7Qw2Zk")
	if r := u.press("yes:x7Qw2Zk"); !kbHas(r, "Мои ссылки") || !kbHas(r, "В главное меню") || !r.Messages[0].Edit {
		t.Error("«ссылки уже нет»: нет кнопок возврата")
	}
	u.press("del:Kp92LmT")
	if r := u.press("no"); !kbHas(r, "Мои ссылки") || !kbHas(r, "В главное меню") {
		t.Error("после отмены удаления нет кнопок возврата")
	}
	u.press("del:Kp92LmT")
	if r := u.press("yes:Kp92LmT"); msgText(r) != "Недостаточно прав." || !kbHas(r, "В главное меню") {
		t.Errorf("отказ при удалении чужой ссылки: %q", msgText(r))
	}
}

// Выход с любого экрана: на каждом сообщении бота есть «В главное меню», «Отмена» или само
// главное меню (кнопка «Помощь»). Проходим по гостевому и пользовательскому диалогу и по сбоям.
func TestEveryScreenHasExit(t *testing.T) {
	c, d := newChat()
	check := func(step string, r Reply) {
		t.Helper()
		for _, m := range r.Messages {
			ok := false
			for _, row := range m.Keyboard {
				for _, b := range row {
					switch b.Data {
					case "menu", "cancel", "no", "help":
						ok = true
					}
				}
			}
			if !ok {
				t.Errorf("%s: на экране %q нет выхода («В главное меню» или «Отмена»)", step, m.Text)
			}
		}
	}

	// гость
	check("старт", c.press("start"))
	check("справка", c.press("help"))
	check("функция только для вошедших", c.press("my"))
	check("запрос логина", c.press("login"))
	check("запрос пароля", c.say("nobody_x"))
	check("неверные данные входа", c.say("wrong-pass-1"))
	check("регистрация: запрос логина", c.press("reg"))
	check("регистрация: плохой логин", c.say("bad login!"))
	check("регистрация: запрос пароля", c.say("anna_k"))
	check("регистрация: плохой пароль", c.say("short"))
	check("регистрация: логин занят", c.say("password123"))
	check("отмена", c.press("cancel"))
	check("регистрация завершена", func() Reply {
		c.press("reg")
		c.say("fresh_user")
		return c.say("password123")
	}())

	// пользователь
	check("вход", c.login("anna_k", "pa55word-long"))
	check("уже вошли", c.press("login"))
	check("запрос адреса", c.press("shorten"))
	check("плохой адрес", c.say("ftp://x"))
	check("запрос кода", c.say("https://example.org/a"))
	check("плохой код", c.say("bad alias!"))
	check("код занят", c.say("docs-2026"))
	check("ссылка создана", c.press("auto"))
	check("мои ссылки", c.press("my"))
	check("все ссылки пользователю", c.press("all"))
	check("подтверждение удаления", c.press("del:Kp92LmT"))
	check("ссылка удалена", c.press("yes:Kp92LmT"))
	c.press("del:Kp92LmT")
	check("ссылки уже нет", c.press("yes:Kp92LmT"))
	c.press("del:Ab3xY7q")
	check("отмена удаления", c.press("no"))
	check("непонятный ввод", c.say("абракадабра"))

	// сбои
	d.SetFail("timeout")
	check("нет ответа сервера", c.press("my"))
	d.SetFail("unavailable")
	check("сервис недоступен", c.press("my"))
	d.SetFail("codegen")
	c.press("shorten")
	c.say("https://example.org/b")
	check("не нашёлся свободный код", c.press("auto"))
	d.SetFail("expired")
	check("сеанс закончился", c.press("my"))
}

// Само главное меню и экраны с «Отменой» не получают лишней кнопки «В главное меню».
func TestMainMenuHasNoExtraMenuButton(t *testing.T) {
	c, _ := newChat()
	if r := c.press("start"); kbHas(r, "В главное меню") {
		t.Error("у главного меню гостя лишняя кнопка «В главное меню»")
	}
	r := c.login("anna_k", "pa55word-long")
	if kbHas(r, "В главное меню") || !kbHas(r, "Сократить ссылку") {
		t.Error("у главного меню пользователя лишняя кнопка «В главное меню»")
	}
	if r := c.press("shorten"); kbHas(r, "В главное меню") || !kbHas(r, "Отмена") {
		t.Error("у запроса адреса должна быть только «Отмена»")
	}
}

// FR-37, AT-08: повторно доставленное обновление пропускается, сервер второй раз не вызывается.
func TestDuplicateUpdateIsSkipped(t *testing.T) {
	s := &stubBackend{}
	b, _ := loggedIn(t, s, "user")
	calls := 0
	s.create = func(string, string, string) (string, error) {
		calls++
		return "Ab3xY7q", nil
	}

	b.Handle(Update{ChatID: 1, Callback: "shorten", UpdateID: 100})
	b.Handle(Update{ChatID: 1, Text: "https://example.org/a", UpdateID: 101})
	first := b.Handle(Update{ChatID: 1, Callback: "auto", UpdateID: 102})
	again := b.Handle(Update{ChatID: 1, Callback: "auto", UpdateID: 102}) // Telegram доставил то же обновление ещё раз

	if calls != 1 {
		t.Errorf("сервер вызван %d раз, ожидали 1", calls)
	}
	if len(first.Messages) != 1 || len(again.Messages) != 0 {
		t.Errorf("первый ответ %d сообщений, повторный %d; ожидали 1 и 0", len(first.Messages), len(again.Messages))
	}
}

// ЛР3, G.1: ключ повтора - tg-<номер обновления>, в том числе при вводе своего кода; без номера ключа нет.
func TestIdempotencyKeyFollowsUpdate(t *testing.T) {
	s := &stubBackend{}
	b, c := loggedIn(t, s, "user")
	s.create = func(token, rawURL, alias string) (string, error) {
		if alias == "" {
			return "Ab3xY7q", nil
		}
		return alias, nil
	}

	b.Handle(Update{ChatID: 1, Callback: "shorten", UpdateID: 200})
	b.Handle(Update{ChatID: 1, Text: "https://example.org/a", UpdateID: 201})
	b.Handle(Update{ChatID: 1, Callback: "auto", UpdateID: 202})

	b.Handle(Update{ChatID: 1, Callback: "shorten", UpdateID: 203})
	b.Handle(Update{ChatID: 1, Text: "https://example.org/b", UpdateID: 204})
	b.Handle(Update{ChatID: 1, Text: "my-code", UpdateID: 205})

	c.press("shorten") // обновления без номера: ключ не отправляется
	c.say("https://example.org/c")
	c.press("auto")

	want := []string{"tg-202", "tg-205", ""}
	if len(s.keys) != len(want) {
		t.Fatalf("создание вызвано %d раз, ожидали %d: %v", len(s.keys), len(want), s.keys)
	}
	for i, k := range want {
		if s.keys[i] != k {
			t.Errorf("запрос %d: ключ %q, ожидали %q", i+1, s.keys[i], k)
		}
	}
}

// ЛР3, A.3: бот помнит последние 32 номера обновлений на чат, память не растёт.
func TestRecentUpdatesAreBounded(t *testing.T) {
	b := NewBot(&stubBackend{}, stubBase, time.Second)
	for i := 1; i <= 100; i++ {
		b.Handle(Update{ChatID: 1, Text: "/start", UpdateID: int64(i)})
	}
	if n := len(b.recent[1]); n != 32 {
		t.Errorf("запомнено %d номеров, ожидали 32", n)
	}
	if r := b.Handle(Update{ChatID: 1, Text: "/start", UpdateID: 100}); len(r.Messages) != 0 {
		t.Error("недавнее обновление должно пропускаться")
	}
	if r := b.Handle(Update{ChatID: 1, Text: "/start", UpdateID: 1}); len(r.Messages) != 1 {
		t.Error("очень старый номер уже забыт, обновление обрабатывается как новое")
	}
}

// Сервер закрыл вход после серии неудач (429): бот объясняет это, пароль удаляется, сеанса нет.
func TestBotLoginTooManyAttempts(t *testing.T) {
	s := &stubBackend{login: func(string, string) (apiclient.LoginResult, error) {
		return apiclient.LoginResult{}, apiclient.ErrTooManyRequests
	}}
	b := NewBot(s, stubBase, time.Second)
	c := &tChatB{b: b, id: 1}
	c.press("login")
	c.say("anna_k")
	r := c.say("pa55word-long")
	if !strings.Contains(msgText(r), "Слишком много неудачных попыток входа") || !r.DeleteUserMsg {
		t.Errorf("ответ %q, удаление пароля %v", msgText(r), r.DeleteUserMsg)
	}
	if sess := b.sessions[1]; sess.Role != RoleGuest || sess.Token != "" {
		t.Errorf("сеанс после отказа: %+v", sess)
	}
}
