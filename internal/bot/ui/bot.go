package ui

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"short_url/internal/apiclient"
	"short_url/internal/validate"
)

// DefaultTimeout — сколько бот ждёт ответ сервера (FR-61, NFR-02: об отказе сообщаем не позже чем через 6 с).
const DefaultTimeout = 5 * time.Second

// State — состояние диалога (ЛР3, A.3: DialogState).
type State int

const (
	StateIdle       State = iota
	StateLoginUser        // ждём логин при входе
	StateLoginPass        // ждём пароль при входе
	StateRegUser          // ждём логин при регистрации
	StateRegPass          // ждём пароль при регистрации
	StateAwaitURL         // ждём адрес для сокращения
	StateAwaitAlias       // ждём свой код или «Создать автоматически»
)

// Session — сеанс одного Telegram-аккаунта (ЛР3, A.3). Хранится только в памяти бота:
// после перезапуска бота нужно войти заново (SRS, раздел 5.1).
type Session struct {
	State     State
	Role      Role
	Login     string
	Token     string            // токен входа (JWT); в сообщения и журналы не попадает (NFR-06)
	Pending   string            // введённый логин до ввода пароля
	Draft     string            // принятый адрес, пока не выбран код
	DelAlias  string            // код ссылки, ждущей подтверждения удаления
	ListAll   bool              // открыт список администратора
	Page      int               // номер показанной страницы списка
	Owners    map[string]string // код -> владелец на странице «Все ссылки» (для подтверждения удаления, FR-57)
	ExpiresAt time.Time
}

// Update — то, что приходит от Telegram: текст или нажатие кнопки.
type Update struct {
	ChatID   int64  `json:"chat_id"`
	Text     string `json:"text"`
	Callback string `json:"callback"`
	// UpdateID - номер обновления Telegram (0 - неизвестен). По нему бот пропускает повторно
	// доставленное обновление и формирует ключ Idempotency-Key = tg-<номер> (FR-37, ЛР3 A.5).
	UpdateID int64 `json:"update_id,omitempty"`
}

// recentLimit - сколько последних обработанных номеров обновлений помнит бот на каждый чат (ЛР3, A.3).
const recentLimit = 32

// Out — исходящее сообщение. Edit=true — показать на месте предыдущего экрана. Адаптер Telegram
// всегда держит в чате одно сообщение-экран и редактирует его, поэтому признак ему не нужен;
// он остаётся для других адаптеров и тестов.
type Out struct {
	Message
	Edit bool `json:"edit,omitempty"`
}

// Reply — ответ бота на одно обновление.
type Reply struct {
	Messages      []Out `json:"messages"`
	DeleteUserMsg bool  `json:"delete_user_msg,omitempty"` // удалить сообщение с паролем (FR-72)
}

func send(m Message) Reply { return Reply{Messages: []Out{{Message: m}}} }

// editMsg заменяет сообщение, под которым нажали кнопку, новым экраном, а не добавляет
// ещё одно сообщение в чат. Если сообщения с кнопкой нет (команда, набранная текстом),
// адаптер Telegram просто отправит новое.
func editMsg(m Message) Reply { return Reply{Messages: []Out{{Message: m, Edit: true}}} }

func withDelete(r Reply) Reply {
	r.DeleteUserMsg = true
	return r
}

// Bot — диалог бота: принимает обновления Telegram, ведёт состояния по каждому аккаунту
// и выполняет действия запросами к серверу через Backend. Данных пользователей и ссылок
// бот не хранит: они находятся на сервере в PostgreSQL.
type Bot struct {
	mu       sync.Mutex
	view     View
	baseURL  string
	api      Backend
	faults   *FaultBackend
	timeout  time.Duration
	sessions map[int64]*Session
	recent   map[int64][]int64 // чат -> номера последних обработанных обновлений (RecentUpdates)
	key      string            // ключ повтора для обновления, которое сейчас обрабатывается
}

// NewBot создаёт бота. baseURL — адрес, из которого строятся короткие адреса
// (BASE_URL + "/r/" + код); timeout — ожидание ответа сервера (0 — DefaultTimeout).
func NewBot(api Backend, baseURL string, timeout time.Duration) *Bot {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	f := newFaultBackend(api)
	return &Bot{
		baseURL:  strings.TrimRight(baseURL, "/"),
		api:      f,
		faults:   f,
		timeout:  timeout,
		sessions: map[int64]*Session{},
		recent:   map[int64][]int64{},
	}
}

// seen запоминает номер обновления и сообщает, обрабатывалось ли оно уже. Вызывать под блокировкой.
func (b *Bot) seen(chat, updateID int64) bool {
	ids := b.recent[chat]
	for _, id := range ids {
		if id == updateID {
			return true
		}
	}
	if len(ids) >= recentLimit {
		ids = ids[1:]
	}
	b.recent[chat] = append(ids, updateID)
	return false
}

// SetFail назначает имитацию сбоя на следующее обращение к серверу (команда /fail, только для скриншотов).
func (b *Bot) SetFail(mode string) { b.faults.set(mode) }

// Reset сбрасывает все сеансы и назначенный сбой (команда /reset, только для скриншотов).
// Данные на сервере не затрагиваются.
func (b *Bot) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sessions = map[int64]*Session{}
	b.recent = map[int64][]int64{}
	b.faults.set("")
}

func (b *Bot) ctx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), b.timeout)
}

func (b *Bot) item(l apiclient.Link) LinkItem {
	return LinkItem{
		Alias:       l.Alias,
		ShortURL:    b.baseURL + "/r/" + l.Alias,
		OriginalURL: l.URL,
		CreatedAt:   l.CreatedAt,
		OwnerLogin:  l.Owner,
	}
}

// Handle обрабатывает одно обновление и возвращает ответ бота.
func (b *Bot) Handle(u Update) Reply {
	b.mu.Lock()
	defer b.mu.Unlock()

	// Повторно доставленное обновление пропускается: сервер второй раз не вызывается (FR-37).
	if u.UpdateID != 0 {
		if b.seen(u.ChatID, u.UpdateID) {
			return Reply{}
		}
		b.key = "tg-" + strconv.FormatInt(u.UpdateID, 10)
	} else {
		b.key = ""
	}

	s := b.sessions[u.ChatID]
	if s == nil {
		s = &Session{Role: RoleGuest}
		b.sessions[u.ChatID] = s
	}

	var r Reply
	switch {
	case u.Callback != "":
		action, arg, _ := strings.Cut(u.Callback, ":")
		r = b.act(s, action, arg)
	case strings.HasPrefix(u.Text, "/"):
		r = b.onCommand(s, u.Text)
	default:
		r = b.onText(s, u.Text)
	}
	// На каждом экране есть выход: «В главное меню» или «Отмена».
	for i := range r.Messages {
		r.Messages[i].Keyboard = withNav(r.Messages[i].Keyboard)
	}
	return r
}

func (b *Bot) onCommand(s *Session, text string) Reply {
	cmd := strings.Fields(text)[0]
	cmd, _, _ = strings.Cut(cmd, "@")
	actions := map[string]string{
		"/start": "start", "/help": "help", "/login": "login", "/register": "reg",
		"/shorten": "shorten", "/my": "my", "/admin_links": "all",
		"/logout": "logout", "/cancel": "cancel",
	}
	if a, ok := actions[cmd]; ok {
		return b.act(s, a, "")
	}
	return send(b.view.Unknown(s.Role))
}

// act — действия, которые вызываются и кнопкой (callback_data), и командой.
func (b *Bot) act(s *Session, action, arg string) Reply {
	switch action {
	case "start":
		s.State = StateIdle
		return send(b.view.Start(s.Role, s.Login))
	case "help":
		return editMsg(b.view.Help(s.Role))
	case "menu":
		// «В главное меню»: прерывает ввод и заменяет экран меню (список, пустой список...).
		if r, expired := b.checkExpiry(s); expired {
			return r
		}
		s.State, s.Pending, s.Draft = StateIdle, "", ""
		return editMsg(b.view.Start(s.Role, s.Login))
	case "cancel":
		s.State, s.Pending, s.Draft = StateIdle, "", ""
		return editMsg(b.view.Cancelled(s.Role))
	case "login", "reg":
		if s.Role != RoleGuest { // FR-73
			return send(b.view.AlreadyLoggedIn(s.Login))
		}
		s.Pending = ""
		s.State = StateLoginUser
		if action == "reg" {
			s.State = StateRegUser
		}
		return send(b.view.AskLogin(action == "reg"))
	case "logout":
		if s.Role == RoleGuest {
			return send(b.view.NeedLogin())
		}
		// Токен у сервера не хранится: выход — это забыть токен в боте (ЛР3, таблица 6).
		*s = Session{Role: RoleGuest}
		return send(b.view.LoggedOut())
	}

	// Дальше — только для вошедших (FR-03).
	if s.Role == RoleGuest {
		return send(b.view.NeedLogin())
	}
	// Срок сеанса проверяется при любом нажатии, а не только при обращении к серверу (FR-19, FR-20).
	if action != "no" {
		if r, expired := b.checkExpiry(s); expired {
			return r
		}
	}

	switch action {
	case "shorten":
		s.State, s.Draft = StateAwaitURL, ""
		return send(b.view.AskURL())
	case "auto":
		if s.State != StateAwaitAlias { // повторное нажатие кнопки (FR-37)
			return Reply{}
		}
		return b.createLink(s, "")
	case "my":
		return b.showList(s, false, 1)
	case "all":
		if s.Role != RoleAdmin { // FR-54, FR-74; сервер проверит роль ещё раз
			return send(b.view.Forbidden())
		}
		return b.showList(s, true, 1)
	case "next":
		return b.showList(s, s.ListAll, s.Page+1)
	case "prev":
		return b.showList(s, s.ListAll, s.Page-1)
	case "del":
		return b.askDelete(s, arg)
	case "yes":
		return b.doDelete(s, arg)
	case "no":
		return b.cancelDelete(s)
	}
	return send(b.view.Unknown(s.Role))
}

func (b *Bot) onText(s *Session, text string) Reply {
	switch s.State {
	case StateLoginUser:
		s.Pending = strings.TrimSpace(text)
		s.State = StateLoginPass
		return send(b.view.AskPassword(false))
	case StateLoginPass:
		return b.doLogin(s, text)
	case StateRegUser:
		login := strings.TrimSpace(text)
		if err := validate.Login(login); err != nil {
			return send(b.view.BadLogin())
		}
		s.Pending = login
		s.State = StateRegPass
		return send(b.view.AskPassword(true))
	case StateRegPass:
		return b.doRegister(s, text)
	case StateAwaitURL:
		if r, expired := b.checkExpiry(s); expired {
			return r
		}
		u, err := validate.URL(text)
		if err != nil {
			return send(b.view.BadURL(err))
		}
		s.Draft = u
		s.State = StateAwaitAlias
		return send(b.view.AskAlias())
	case StateAwaitAlias:
		if r, expired := b.checkExpiry(s); expired {
			return r
		}
		alias := strings.TrimSpace(text)
		if err := validate.Alias(alias); err != nil {
			return send(b.view.BadAlias())
		}
		return b.createLink(s, alias)
	}
	return send(b.view.Unknown(s.Role))
}

// checkExpiry: если срок токена вышел, бот забывает сеанс и предлагает «Войти» (ЛР3, A.3; FR-20).
func (b *Bot) checkExpiry(s *Session) (Reply, bool) {
	if s.Role != RoleGuest && time.Now().After(s.ExpiresAt) {
		return b.expire(s), true
	}
	return Reply{}, false
}

func (b *Bot) expire(s *Session) Reply {
	*s = Session{Role: RoleGuest}
	return send(b.view.SessionExpired())
}

// failReply превращает сбой запроса в сообщение (FR-60-62). Сервер ответил 401 —
// токен больше не действует, это то же самое, что окончание сеанса (ЛР3, A.3).
func (b *Bot) failReply(s *Session, op string, err error) Reply {
	slog.Warn("запрос к серверу не удался", "op", op, "err", err)
	s.State, s.Draft = StateIdle, ""
	switch {
	case errors.Is(err, apiclient.ErrUnauthorized) && s.Role != RoleGuest:
		return b.expire(s)
	case errors.Is(err, apiclient.ErrTimeout):
		return send(b.view.Timeout(op))
	default:
		return send(b.view.Unavailable(op))
	}
}

// doLogin: пароль приходит последним сообщением и нигде не сохраняется (FR-72).
func (b *Bot) doLogin(s *Session, password string) Reply {
	login := s.Pending
	s.Pending, s.State = "", StateIdle

	ctx, cancel := b.ctx()
	defer cancel()
	res, err := b.api.Login(ctx, login, password)
	switch {
	case err == nil:
	case errors.Is(err, apiclient.ErrUnauthorized), errors.Is(err, apiclient.ErrInvalid):
		return withDelete(send(b.view.InvalidCredentials())) // FR-18: одно сообщение на оба случая
	case errors.Is(err, apiclient.ErrTooManyRequests):
		return withDelete(send(b.view.TooManyAttempts()))
	default:
		return withDelete(b.failReply(s, "login", err))
	}

	role := RoleUser
	if res.Role == string(RoleAdmin) {
		role = RoleAdmin
	}
	name := res.Login
	if name == "" {
		name = login
	}
	s.Role, s.Login, s.Token, s.ExpiresAt = role, name, res.Token, res.ExpiresAt
	return withDelete(send(b.view.LoggedIn(name, role)))
}

func (b *Bot) doRegister(s *Session, password string) Reply {
	if err := validate.Password(password); err != nil {
		return withDelete(send(b.view.BadPassword()))
	}
	login := s.Pending

	ctx, cancel := b.ctx()
	defer cancel()
	err := b.api.Register(ctx, login, password)
	switch {
	case err == nil:
		s.Pending, s.State = "", StateIdle
		return withDelete(send(b.view.RegisterDone()))
	case errors.Is(err, apiclient.ErrConflict): // логин занят, регистр не важен (FR-08, FR-09)
		s.Pending, s.State = "", StateRegUser
		return withDelete(send(b.view.LoginTaken(login)))
	case errors.Is(err, apiclient.ErrInvalid):
		s.Pending, s.State = "", StateRegUser
		return withDelete(send(b.view.BadLogin()))
	default:
		s.Pending = ""
		return withDelete(b.failReply(s, "register", err))
	}
}

// createLink: alias == "" — код выбирает сервер (до 3 попыток, FR-69).
func (b *Bot) createLink(s *Session, alias string) Reply {
	draft := s.Draft
	// Черновик очищается до запроса: повторное нажатие кнопки придёт в состояние Idle
	// и не создаст вторую ссылку (FR-37).
	s.Draft, s.State = "", StateIdle

	ctx, cancel := b.ctx()
	defer cancel()
	// Ключ tg-<номер обновления>: если запрос повторится, сервер вернёт ту же ссылку (ЛР3, G.1).
	if b.key != "" {
		ctx = apiclient.WithIdempotencyKey(ctx, b.key)
	}
	got, err := b.api.CreateLink(ctx, s.Token, draft, alias)
	switch {
	case err == nil:
		return send(b.view.LinkCreated(b.item(apiclient.Link{Alias: got, URL: draft})))
	case alias != "" && errors.Is(err, apiclient.ErrConflict): // свой код занят (FR-66, FR-67)
		s.Draft, s.State = draft, StateAwaitAlias
		return send(b.view.AliasTaken(alias))
	case errors.Is(err, apiclient.ErrAliasGeneration), errors.Is(err, apiclient.ErrConflict): // FR-70, FR-71
		return send(b.view.CreateFailed())
	case errors.Is(err, apiclient.ErrInvalid):
		return send(b.view.Rejected())
	default:
		return b.failReply(s, "create", err)
	}
}

// showList показывает страницу списка на месте предыдущего экрана (меню или прошлой страницы).
func (b *Bot) showList(s *Session, all bool, page int) Reply {
	if page < 1 {
		page = 1
	}
	ctx, cancel := b.ctx()
	defer cancel()
	res, err := b.api.ListLinks(ctx, s.Token, page, all)
	if err == nil && len(res.Links) == 0 && page > 1 {
		// Страница опустела (ссылки удалили, пока список был открыт): показываем первую.
		page = 1
		res, err = b.api.ListLinks(ctx, s.Token, page, all)
	}
	switch {
	case err == nil:
	case errors.Is(err, apiclient.ErrForbidden):
		return send(b.view.Forbidden())
	default:
		return b.failReply(s, "list", err)
	}

	if len(res.Links) == 0 {
		if all {
			return editMsg(b.view.EmptyAll())
		}
		return editMsg(b.view.EmptyList())
	}

	s.ListAll, s.Page = all, page
	s.Owners = nil
	if all {
		s.Owners = make(map[string]string, len(res.Links))
	}
	items := make([]LinkItem, 0, len(res.Links))
	for _, l := range res.Links {
		if all {
			s.Owners[l.Alias] = l.Owner
		}
		items = append(items, b.item(l))
	}
	return editMsg(b.view.LinksPage(items, page, res.HasNext, all))
}

// askDelete показывает подтверждение. Существует ли ссылка и чья она, решает сервер
// после «Да, удалить» (UC-06, шаг 2): бот этого заранее не знает.
func (b *Bot) askDelete(s *Session, alias string) Reply {
	s.DelAlias = alias
	owner := ""
	if s.Role == RoleAdmin {
		if o := s.Owners[alias]; o != "" && !strings.EqualFold(o, s.Login) {
			owner = o
		}
	}
	return send(b.view.ConfirmDelete(alias, owner))
}

func (b *Bot) doDelete(s *Session, alias string) Reply {
	s.DelAlias = ""

	ctx, cancel := b.ctx()
	defer cancel()
	err := b.api.DeleteLink(ctx, s.Token, alias)
	switch {
	// Результат заменяет сообщение с подтверждением: кнопки «Да, удалить» и «Отмена» исчезают,
	// а вместо них предлагается вернуться в тот список, откуда удаляли, или в главное меню.
	case err == nil:
		return editMsg(b.view.Deleted(alias, s.ListAll))
	case errors.Is(err, apiclient.ErrNotFound): // уже удалена или не было (FR-51)
		return editMsg(b.view.AlreadyGone(alias, s.ListAll))
	case errors.Is(err, apiclient.ErrForbidden): // чужая ссылка (FR-52)
		return editMsg(b.view.DeleteForbidden(s.ListAll))
	default:
		return b.failReply(s, "delete", err)
	}
}

func (b *Bot) cancelDelete(s *Session) Reply {
	alias := s.DelAlias
	s.DelAlias = ""
	if alias == "" {
		return Reply{}
	}
	return editMsg(b.view.DeleteCancelled(alias, s.ListAll))
}
