package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"short_url/internal/apiclient"
	"short_url/internal/bot/ui"
)

// Тесты «одного экрана»: в чате живёт одно сообщение бота, его редактируют на месте,
// а сообщения человека удаляют. Telegram здесь подменён сервером httptest.

var errIdle = errors.New("сервер в этом тесте не нужен")

type idleBackend struct{}

func (idleBackend) Register(context.Context, string, string) error { return errIdle }
func (idleBackend) Login(context.Context, string, string) (apiclient.LoginResult, error) {
	return apiclient.LoginResult{}, errIdle
}
func (idleBackend) CreateLink(context.Context, string, string, string) (string, error) {
	return "", errIdle
}
func (idleBackend) ListLinks(context.Context, string, int, bool) (apiclient.LinkPage, error) {
	return apiclient.LinkPage{}, errIdle
}
func (idleBackend) DeleteLink(context.Context, string, string) error { return errIdle }

type apiCall struct {
	Method    string
	MessageID int
	Text      string
}

type fakeAPI struct {
	mu       sync.Mutex
	calls    []apiCall
	nextID   int
	failEdit map[int]bool // сообщения, которые «нельзя отредактировать»
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	raw, _ := io.ReadAll(r.Body)
	var p struct {
		MessageID int    `json:"message_id"`
		Text      string `json:"text"`
	}
	_ = json.Unmarshal(raw, &p)

	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, apiCall{Method: method, MessageID: p.MessageID, Text: p.Text})
	w.Header().Set("Content-Type", "application/json")
	switch {
	case method == "sendMessage":
		f.nextID++
		_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":`+strconv.Itoa(f.nextID)+`}}`)
	case method == "editMessageText" && f.failEdit[p.MessageID]:
		_, _ = io.WriteString(w, `{"ok":false,"error_code":400,"description":"Bad Request: message to edit not found"}`)
	default:
		_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
	}
}

func (f *fakeAPI) count(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c.Method == method {
			n++
		}
	}
	return n
}

// last возвращает последний вызов метода (пустой вызов, если такого не было).
func (f *fakeAPI) last(method string) apiCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.calls) - 1; i >= 0; i-- {
		if f.calls[i].Method == method {
			return f.calls[i]
		}
	}
	return apiCall{}
}

// index возвращает номер первого вызова метода с этим msgID (-1, если не было); для
// sendMessage задайте msgID=0 и используйте lastIndex.
func (f *fakeAPI) index(method string, msgID int) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, c := range f.calls {
		if c.Method == method && c.MessageID == msgID {
			return i
		}
	}
	return -1
}

func (f *fakeAPI) lastIndex(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.calls) - 1; i >= 0; i-- {
		if f.calls[i].Method == method {
			return i
		}
	}
	return -1
}

func (f *fakeAPI) has(method string, msgID int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c.Method == method && c.MessageID == msgID {
			return true
		}
	}
	return false
}

func TestSingleScreenMessage(t *testing.T) {
	f := &fakeAPI{nextID: 100, failEdit: map[int]bool{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)

	b := New("123456:TEST", ui.NewBot(idleBackend{}, "http://localhost:8080", time.Second), false, nil)
	b.api = srv.URL
	ctx := context.Background()

	text := func(id int, s string) update {
		m := &message{MessageID: id, Text: s}
		m.Chat.ID, m.Chat.Type = 1, "private"
		return update{Message: m}
	}
	press := func(onMsg int, data string) update {
		m := &message{MessageID: onMsg}
		m.Chat.ID, m.Chat.Type = 1, "private"
		return update{CallbackQuery: &callbackQuery{ID: "q", Data: data, Message: m}}
	}

	// /start: бот отправляет экран, команда человека удаляется.
	b.handle(ctx, text(10, "/start"))
	screen := b.screens[1]
	if screen == 0 || f.count("sendMessage") != 1 || !f.has("deleteMessage", 10) {
		t.Fatalf("после /start: экран %d, отправок %d, команда удалена %v", screen, f.count("sendMessage"), f.has("deleteMessage", 10))
	}

	// Кнопка «Войти»: тот же экран редактируется, нового сообщения нет.
	b.handle(ctx, press(screen, "login"))
	if f.count("sendMessage") != 1 || !f.has("editMessageText", screen) || !strings.Contains(f.last("editMessageText").Text, "Введите логин") {
		t.Fatalf("после кнопки «Войти»: отправок %d, правка %+v", f.count("sendMessage"), f.last("editMessageText"))
	}

	// Ввод человека удаляется, а следующий вопрос приходит новым экраном внизу; прежний экран удалён.
	b.handle(ctx, text(11, "anna_k"))
	if f.count("sendMessage") != 2 || !f.has("deleteMessage", 11) || !f.has("deleteMessage", screen) ||
		b.screens[1] != 102 || !strings.Contains(f.last("sendMessage").Text, "Введите пароль") {
		t.Fatalf("после ввода логина: отправок %d, ввод удалён %v, прежний экран удалён %v, экран %d",
			f.count("sendMessage"), f.has("deleteMessage", 11), f.has("deleteMessage", screen), b.screens[1])
	}
	screen = b.screens[1]

	// «Отмена» возвращает меню в том же сообщении: двойного меню нет.
	b.handle(ctx, press(screen, "cancel"))
	if f.count("sendMessage") != 2 || f.last("editMessageText").Text != "Действие отменено." {
		t.Fatalf("после «Отмена»: отправок %d, правка %+v", f.count("sendMessage"), f.last("editMessageText"))
	}

	// Кнопка на устаревшем сообщении (например, после перезапуска бота): оно становится экраном,
	// прежний экран удаляется.
	b.handle(ctx, press(55, "help"))
	if !f.has("deleteMessage", screen) || !f.has("editMessageText", 55) || b.screens[1] != 55 || f.count("sendMessage") != 2 {
		t.Fatalf("устаревшая кнопка: прежний экран удалён %v, правка 55 %v, экран %d",
			f.has("deleteMessage", screen), f.has("editMessageText", 55), b.screens[1])
	}

	// Сообщение нельзя отредактировать (удалено человеком): бот отправляет новый экран, остатка не оставляет.
	f.failEdit[55] = true
	b.handle(ctx, press(55, "start"))
	if f.count("sendMessage") != 3 || !f.has("deleteMessage", 55) || b.screens[1] != 103 {
		t.Fatalf("после сбоя правки: отправок %d, старый удалён %v, экран %d",
			f.count("sendMessage"), f.has("deleteMessage", 55), b.screens[1])
	}

	// Команду бот удаляет после показа экрана, а не до: чат не должен оставаться пустым.
	// (Здесь проверяем /start, присланный первым.)

	// Человек очистил историю чата: бот про это не знает и помнит экран 103, которого человек уже не видит.
	// Любое его сообщение (например, /start) должно дать новый видимый экран, а невидимый - удалить.
	b.handle(ctx, text(20, "/start"))
	if f.count("sendMessage") != 4 || !f.has("deleteMessage", 20) || !f.has("deleteMessage", 103) || b.screens[1] != 104 {
		t.Fatalf("после /start при очищенной истории: отправок %d, прежний экран удалён %v, экран %d",
			f.count("sendMessage"), f.has("deleteMessage", 103), b.screens[1])
	}
	if f.lastIndex("sendMessage") > f.index("deleteMessage", 20) {
		t.Error("команда /start удалена раньше, чем показан экран: чат на мгновение пустеет")
	}

	// Нумерация могла начаться заново: новый экран получил тот же номер, что у прежнего.
	// Прежний экран удалять нельзя - это был бы только что отправленный.
	f.nextID = 103 // следующая отправка вернёт 104, а он уже запомнен как экран
	b.handle(ctx, text(21, "/start"))
	if f.has("deleteMessage", 104) || b.screens[1] != 104 {
		t.Fatalf("новый экран удалён вместе с прежним: удаление 104 было %v, экран %d", f.has("deleteMessage", 104), b.screens[1])
	}

	// Текст с логином или паролем удаляется сразу, до ответа.
	b.handle(ctx, press(104, "login"))
	b.handle(ctx, text(22, "anna_k"))
	if f.index("deleteMessage", 22) > f.lastIndex("sendMessage") {
		t.Error("сообщение человека с вводом должно удаляться до показа следующего экрана")
	}
}
