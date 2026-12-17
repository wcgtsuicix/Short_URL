// Package telegram — тонкий адаптер между Telegram Bot API и пакетом ui.
//
// Адаптер ничего не решает сам: он принимает обновления (текст или нажатие кнопки),
// отдаёт их в ui.Bot (тот обращается к REST API сервера) и показывает ответ в чате.
// В чате всегда одно сообщение бота - «экран»: нажатие кнопки редактирует его на месте,
// а на сообщение человека (адрес, логин, пароль, команда) бот присылает новый экран внизу и
// удаляет прежний, сообщение человека тоже удаляется. Только стандартная библиотека.
package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"short_url/internal/bot/ui"
)

const defaultAPI = "https://api.telegram.org"

// типы Telegram Bot API (только нужные поля)

type update struct {
	UpdateID      int64          `json:"update_id"`
	Message       *message       `json:"message"`
	CallbackQuery *callbackQuery `json:"callback_query"`
}

type message struct {
	MessageID int    `json:"message_id"`
	Text      string `json:"text"`
	Chat      struct {
		ID   int64  `json:"id"`
		Type string `json:"type"`
	} `json:"chat"`
}

type callbackQuery struct {
	ID      string   `json:"id"`
	Data    string   `json:"data"`
	Message *message `json:"message"`
}

type inlineButton struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data,omitempty"`
	URL          string `json:"url,omitempty"`
}

type inlineKeyboard struct {
	Rows [][]inlineButton `json:"inline_keyboard"`
}

type linkPreview struct {
	IsDisabled bool `json:"is_disabled"`
}

type sendParams struct {
	ChatID      int64           `json:"chat_id"`
	MessageID   int             `json:"message_id,omitempty"` // только для editMessageText
	Text        string          `json:"text"`
	ReplyMarkup *inlineKeyboard `json:"reply_markup,omitempty"`
	Preview     *linkPreview    `json:"link_preview_options,omitempty"`
}

// APIError — ответ Telegram с ok=false.
type APIError struct {
	Method      string
	Code        int
	Description string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("telegram %s: %d %s", e.Method, e.Code, e.Description)
}

// бот

// Bot — Telegram-бот поверх ui.Bot.
type Bot struct {
	token  string
	api    string
	http   *http.Client
	engine *ui.Bot
	tools  bool // скрытые команды /fail и /reset для скриншотов ошибок
	log    *slog.Logger

	screens map[int64]int // чат -> номер единственного сообщения-экрана; обновления обрабатываются по очереди
}

// New создаёт бота. tools=true включает скрытые команды /fail <режим> и /reset.
func New(token string, engine *ui.Bot, tools bool, log *slog.Logger) *Bot {
	if log == nil {
		log = slog.Default()
	}
	return &Bot{
		token:  token,
		api:    defaultAPI,
		http:   &http.Client{Timeout: 45 * time.Second}, // дольше, чем long polling (30 с)
		engine: engine,
		tools:  tools,
		log:    log,

		screens: map[int64]int{},
	}
}

// call вызывает метод Bot API. Токен в тексте ошибок затирается: net/http кладёт URL в ошибку.
func (b *Bot) call(ctx context.Context, method string, params, out any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.api+"/bot"+b.token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("%s: %s", method, b.scrub(err))
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := b.http.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %s", method, b.scrub(err))
	}
	defer resp.Body.Close()

	var r struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		ErrorCode   int             `json:"error_code"`
		Description string          `json:"description"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 10<<20)).Decode(&r); err != nil {
		return fmt.Errorf("%s: не удалось разобрать ответ (HTTP %d): %w", method, resp.StatusCode, err)
	}
	if !r.OK {
		return &APIError{Method: method, Code: r.ErrorCode, Description: r.Description}
	}
	if out != nil && len(r.Result) > 0 {
		if err := json.Unmarshal(r.Result, out); err != nil {
			return fmt.Errorf("%s: %w", method, err)
		}
	}
	return nil
}

func (b *Bot) scrub(err error) string {
	return strings.ReplaceAll(err.Error(), b.token, "***")
}

// Run запускает бота и работает, пока не отменён ctx.
func (b *Bot) Run(ctx context.Context) error {
	var me struct {
		Username string `json:"username"`
	}
	if err := b.call(ctx, "getMe", struct{}{}, &me); err != nil {
		return fmt.Errorf("не удалось подключиться к Telegram (проверьте BOT_TOKEN): %w", err)
	}
	b.log.Info("бот запущен", "username", "@"+me.Username)

	// getUpdates не работает, пока на боте висит webhook.
	if err := b.call(ctx, "deleteWebhook", map[string]any{}, nil); err != nil {
		b.log.Warn("deleteWebhook", "err", err)
	}
	b.setCommands(ctx)

	var offset int64
	for ctx.Err() == nil {
		var updates []update
		err := b.call(ctx, "getUpdates", map[string]any{
			"offset":          offset,
			"timeout":         30,
			"allowed_updates": []string{"message", "callback_query"},
		}, &updates)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			b.log.Warn("getUpdates", "err", err)
			select {
			case <-ctx.Done():
			case <-time.After(3 * time.Second):
			}
			continue
		}
		for _, u := range updates {
			offset = u.UpdateID + 1
			b.handle(ctx, u)
		}
	}
	return nil
}

// setCommands задаёт меню команд («/» в чате). /admin_links не показывается: его знает только администратор.
func (b *Bot) setCommands(ctx context.Context) {
	type cmd struct {
		Command     string `json:"command"`
		Description string `json:"description"`
	}
	cmds := []cmd{
		{"start", "Начать"},
		{"login", "Войти"},
		{"register", "Регистрация"},
		{"shorten", "Сократить ссылку"},
		{"my", "Мои ссылки"},
		{"help", "Помощь"},
		{"logout", "Выйти"},
		{"cancel", "Отмена"},
	}
	if err := b.call(ctx, "setMyCommands", map[string]any{"commands": cmds}, nil); err != nil {
		b.log.Warn("setMyCommands", "err", err)
	}
}

// handle обрабатывает одно обновление; сбой в одном обновлении не должен останавливать бота.
func (b *Bot) handle(ctx context.Context, u update) {
	defer func() {
		if r := recover(); r != nil {
			b.log.Error("паника при обработке обновления", "update_id", u.UpdateID, "panic", r)
		}
	}()

	switch {
	case u.CallbackQuery != nil:
		cq := u.CallbackQuery
		// Сразу гасим «часики» на кнопке.
		if err := b.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": cq.ID}, nil); err != nil {
			b.log.Warn("answerCallbackQuery", "err", err)
		}
		if cq.Message == nil || cq.Data == "" {
			return
		}
		chat := cq.Message.Chat.ID
		b.adopt(ctx, chat, cq.Message.MessageID)
		r := b.engine.Handle(ui.Update{ChatID: chat, Callback: cq.Data, UpdateID: u.UpdateID})
		b.reply(ctx, chat, 0, false, r)

	case u.Message != nil:
		m := u.Message
		if m.Chat.Type != "private" { // бот работает только в личном чате
			return
		}
		if b.tools && b.devCommand(ctx, m) {
			return
		}
		r := b.engine.Handle(ui.Update{ChatID: m.Chat.ID, Text: m.Text, UpdateID: u.UpdateID})
		// Команду удаляем уже после показа экрана: иначе чат на мгновение пустеет, и Telegram
		// снова показывает кнопку «Начать». Текст с логином, паролем, адресом удаляем сразу.
		b.reply(ctx, m.Chat.ID, m.MessageID, strings.HasPrefix(m.Text, "/"), r)
	}
}

// adopt вызывается при нажатии кнопки: сообщение, под которым нажали, становится экраном.
// Если оно не совпадает с запомненным (кнопку нажали на устаревшем сообщении, например после
// перезапуска бота), прежний экран удаляется: в чате остаётся одно сообщение бота.
func (b *Bot) adopt(ctx context.Context, chat int64, msgID int) {
	if old := b.screens[chat]; old != 0 && old != msgID {
		b.deleteMsg(ctx, chat, old)
	}
	b.screens[chat] = msgID
}

// reply показывает ответ ui. userMsgID - сообщение человека: оно уже разобрано ботом,
// поэтому удаляется (в нём бывают пароль, FR-72, адрес, логин или команда).
//
// На нажатие кнопки экран редактируется на месте. На сообщение человека бот отправляет новый
// экран внизу чата, а прежний удаляет (deleteLate - сообщение человека удалить после показа экрана): так экран всегда виден, даже если человек очистил историю
// чата (Telegram удаляет её только у него, бот об этом не узнаёт и редактировал бы невидимое
// сообщение). Ответ ui состоит из одного сообщения.
func (b *Bot) reply(ctx context.Context, chat int64, userMsgID int, deleteLate bool, r ui.Reply) {
	if userMsgID != 0 && !deleteLate {
		b.deleteMsg(ctx, chat, userMsgID)
	}
	for _, out := range r.Messages {
		b.show(ctx, chat, out, userMsgID != 0)
	}
	if userMsgID != 0 && deleteLate {
		b.deleteMsg(ctx, chat, userMsgID)
	}
}

// show показывает экран. Если fresh=false, редактирует прежнее сообщение-экран; если его нет,
// оно не редактируется (удалено человеком, слишком старое) или fresh=true, отправляет новое,
// запоминает его, а прежнее удаляет: в чате остаётся одно сообщение бота.
func (b *Bot) show(ctx context.Context, chat int64, out ui.Out, fresh bool) {
	p := sendParams{
		ChatID:      chat,
		Text:        out.Text,
		ReplyMarkup: markup(out.Keyboard),
		Preview:     &linkPreview{IsDisabled: true},
	}
	old := b.screens[chat]
	if old != 0 && !fresh {
		p.MessageID = old
		err := b.call(ctx, "editMessageText", p, nil)
		if err == nil || isNotModified(err) {
			return
		}
		b.log.Warn("editMessageText, отправляю новым сообщением", "err", err)
		p.MessageID = 0
	}
	var sent struct {
		MessageID int `json:"message_id"`
	}
	if err := b.call(ctx, "sendMessage", p, &sent); err != nil {
		b.log.Warn("sendMessage", "err", err)
		return
	}
	b.screens[chat] = sent.MessageID
	// Прежний экран убираем, чтобы в чате не осталось двух. Если номер совпал с новым (нумерация
	// могла начаться заново после удаления переписки), удалять нельзя: это был бы новый экран.
	if old != 0 && old != sent.MessageID {
		b.deleteMsg(ctx, chat, old)
	}
}

func (b *Bot) deleteMsg(ctx context.Context, chat int64, msgID int) {
	err := b.call(ctx, "deleteMessage", map[string]any{"chat_id": chat, "message_id": msgID}, nil)
	if err != nil {
		b.log.Warn("deleteMessage", "err", err)
	}
}

func isNotModified(err error) bool {
	var api *APIError
	return errors.As(err, &api) && strings.Contains(api.Description, "message is not modified")
}

// devCommand — скрытые команды для скриншотов экранов с ошибками (макеты М6 и М12),
// работают только при DEMO_TOOLS=1:
//
//	/fail timeout | unavailable | expired | codegen  — следующее обращение к серверу закончится имитацией сбоя
//	/reset                                          — забыть все сеансы бота и снять назначенный сбой (данные на сервере не трогаются)
func (b *Bot) devCommand(ctx context.Context, m *message) bool {
	cmd, arg, _ := strings.Cut(strings.TrimSpace(m.Text), " ")
	cmd, _, _ = strings.Cut(cmd, "@")
	var note string
	switch cmd {
	case "/fail":
		b.engine.SetFail(strings.TrimSpace(arg))
		note = "Следующее обращение к серверу: " + strings.TrimSpace(arg)
	case "/reset":
		b.engine.Reset()
		note = "Сеансы бота сброшены, имитация сбоя снята."
	default:
		return false
	}
	if err := b.call(ctx, "sendMessage", sendParams{ChatID: m.Chat.ID, Text: note}, nil); err != nil {
		b.log.Warn("sendMessage", "err", err)
	}
	return true
}

// кнопки

// markup превращает ui.Keyboard в inline-клавиатуру Telegram.
// Кнопки-ссылки с адресом, который Telegram не примет (localhost, внутренние IP), пропускаются:
// иначе Telegram отклонит всё сообщение целиком.
func markup(kb ui.Keyboard) *inlineKeyboard {
	var rows [][]inlineButton
	for _, r := range kb {
		var row []inlineButton
		for _, btn := range r {
			switch {
			case btn.URL != "":
				if telegramURL(btn.URL) {
					row = append(row, inlineButton{Text: btn.Text, URL: btn.URL})
				}
			case btn.Data != "":
				row = append(row, inlineButton{Text: btn.Text, CallbackData: btn.Data})
			}
		}
		if len(row) > 0 {
			rows = append(rows, row)
		}
	}
	if len(rows) == 0 {
		return nil
	}
	return &inlineKeyboard{Rows: rows}
}

// telegramURL — подходит ли адрес для URL-кнопки: публичное имя сервера, http или https.
func telegramURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := u.Hostname()
	if host == "" || strings.EqualFold(host, "localhost") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return !(ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsLinkLocalUnicast())
	}
	return strings.Contains(host, ".")
}
