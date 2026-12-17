// Package apiclient — клиент REST API сервера Short URL для Telegram-бота (ЛР3, A.2 и D.3).
//
// Бот не обращается к базе данных: каждое действие человека превращается в запрос к серверу,
// а права и проверку данных выполняет сервер (NFR-03, FR-52). Токен входа бот хранит в сеансе
// и передаёт в заголовке Authorization: Bearer.
//
// Только стандартная библиотека. Ошибки разбиты на виды (Err...), чтобы бот мог выбрать
// нужное сообщение через errors.Is, не разбирая тексты.
package apiclient

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Виды ошибок. Подробности (HTTP-код, текст сервера) добавляются в сообщение через %w.
var (
	ErrInvalid         = errors.New("запрос отклонён: неверные данные") // 400 и прочие 4xx
	ErrUnauthorized    = errors.New("нужен вход или токен не принят")   // 401
	ErrForbidden       = errors.New("недостаточно прав")                // 403
	ErrNotFound        = errors.New("не найдено")                       // 404
	ErrConflict        = errors.New("конфликт: значение уже занято")    // 409
	ErrTooManyRequests = errors.New("слишком много неудачных попыток")  // 429: лимит попыток входа
	ErrAliasGeneration = errors.New("не удалось подобрать свободный код")
	ErrServer          = errors.New("сбой на стороне сервера")   // 5xx и непонятный ответ
	ErrTimeout         = errors.New("сервер не ответил вовремя") // FR-61
	ErrUnavailable     = errors.New("сервер недоступен")         // нет соединения
)

// msgAliasGeneration — текст, с которым сервер отвечает 500, когда за 3 попытки
// не нашёл свободный код (handlers/url/save). По нему отличаем это от прочих сбоев (FR-70, FR-71).
const msgAliasGeneration = "failed to generate unique alias"

const maxBody = 1 << 20 // ответ сервера читаем не больше 1 МиБ

// IdempotencyHeader — заголовок защиты от повторов (ЛР3, G.1): бот отправляет tg-<номер обновления Telegram>.
const IdempotencyHeader = "Idempotency-Key"

type idempotencyKeyType struct{}

// WithIdempotencyKey возвращает контекст, при котором CreateLink отправит заголовок Idempotency-Key.
// Повторный запрос с тем же ключом не создаёт вторую ссылку: сервер вернёт код первой.
func WithIdempotencyKey(ctx context.Context, key string) context.Context {
	return context.WithValue(ctx, idempotencyKeyType{}, key)
}

// IdempotencyKey возвращает ключ, заданный через WithIdempotencyKey (пустая строка, если не задан).
func IdempotencyKey(ctx context.Context) string {
	k, _ := ctx.Value(idempotencyKeyType{}).(string)
	return k
}

// LoginResult — итог входа. Login и Role бот берёт из токена только для оформления
// экранов (какое меню показать); права всё равно проверяет сервер при каждом запросе.
type LoginResult struct {
	Token     string
	Login     string
	Role      string // "user" или "admin"
	ExpiresAt time.Time
}

// Link — ссылка в списке. Owner заполнен только в списке администратора.
type Link struct {
	Alias     string
	URL       string
	Owner     string
	CreatedAt time.Time
}

// LinkPage — одна страница списка ссылок (FR-42, FR-43).
type LinkPage struct {
	Links   []Link
	Page    int
	HasNext bool
	HasPrev bool
}

// Client — клиент REST API. Безопасен для одновременного использования.
type Client struct {
	base string
	http *http.Client
}

// New создаёт клиента. baseURL — адрес сервера, например http://localhost:8080;
// timeout — сколько ждать ответа на один запрос (FR-61: 5 секунд).
func New(baseURL string, timeout time.Duration) *Client {
	return &Client{
		base: strings.TrimRight(baseURL, "/"),
		http: &http.Client{Timeout: timeout},
	}
}

// запросы

// Register — POST /api/auth/register. Роль в запросе не передаётся: администратором
// через регистрацию стать нельзя (NFR-07). Занятый логин даёт ErrConflict.
func (c *Client) Register(ctx context.Context, login, password string) error {
	body := map[string]string{"login": login, "password": password}
	return c.do(ctx, http.MethodPost, "/api/auth/register", "", body, nil)
}

type loginResponse struct {
	Token     string `json:"token"`
	ExpiresIn int64  `json:"expires_in"`
}

// Login — POST /api/auth/login. Неверный логин или пароль дают ErrUnauthorized.
func (c *Client) Login(ctx context.Context, login, password string) (LoginResult, error) {
	var resp loginResponse
	body := map[string]string{"login": login, "password": password}
	if err := c.do(ctx, http.MethodPost, "/api/auth/login", "", body, &resp); err != nil {
		return LoginResult{}, err
	}
	if resp.Token == "" {
		return LoginResult{}, fmt.Errorf("%w: в ответе нет токена", ErrServer)
	}
	cl, err := readClaims(resp.Token)
	if err != nil {
		return LoginResult{}, fmt.Errorf("%w: %v", ErrServer, err)
	}

	exp := time.Unix(cl.Exp, 0)
	if cl.Exp == 0 {
		if resp.ExpiresIn <= 0 {
			return LoginResult{}, fmt.Errorf("%w: в ответе нет срока токена", ErrServer)
		}
		exp = time.Now().Add(time.Duration(resp.ExpiresIn) * time.Second)
	}
	role := "user"
	if cl.Role == "admin" {
		role = "admin"
	}
	return LoginResult{Token: resp.Token, Login: cl.Login, Role: role, ExpiresAt: exp}, nil
}

type createRequest struct {
	URL   string `json:"url"`
	Alias string `json:"alias,omitempty"`
}

type createResponse struct {
	Alias string `json:"alias"`
}

// CreateLink — POST /api/links. Пустой alias — код выбирает сервер (до 3 попыток).
// Возвращает код созданной ссылки. Занятый свой код даёт ErrConflict,
// исчерпанные попытки — ErrAliasGeneration.
func (c *Client) CreateLink(ctx context.Context, token, rawURL, alias string) (string, error) {
	var resp createResponse
	var extra []string
	if key := IdempotencyKey(ctx); key != "" {
		extra = append(extra, IdempotencyHeader, key)
	}
	err := c.do(ctx, http.MethodPost, "/api/links", token, createRequest{URL: rawURL, Alias: alias}, &resp, extra...)
	if err != nil {
		return "", err
	}
	if resp.Alias == "" {
		return "", fmt.Errorf("%w: в ответе нет кода ссылки", ErrServer)
	}
	return resp.Alias, nil
}

type listItem struct {
	Alias     string    `json:"alias"`
	URL       string    `json:"url"`
	CreatedAt time.Time `json:"created_at"`
	Owner     string    `json:"owner"`
}

type listResponse struct {
	Links   []listItem `json:"links"`
	Page    int        `json:"page"`
	HasNext bool       `json:"has_next"`
	HasPrev bool       `json:"has_prev"`
}

// ListLinks — GET /api/links?page=N («Мои ссылки») или GET /api/admin/links?page=N
// («Все ссылки», только администратор; иначе ErrForbidden).
func (c *Client) ListLinks(ctx context.Context, token string, page int, all bool) (LinkPage, error) {
	if page < 1 {
		page = 1
	}
	path := "/api/links"
	if all {
		path = "/api/admin/links"
	}
	path += "?page=" + strconv.Itoa(page)

	var resp listResponse
	if err := c.do(ctx, http.MethodGet, path, token, nil, &resp); err != nil {
		return LinkPage{}, err
	}
	out := LinkPage{Page: resp.Page, HasNext: resp.HasNext, HasPrev: resp.HasPrev}
	for _, it := range resp.Links {
		out.Links = append(out.Links, Link{Alias: it.Alias, URL: it.URL, Owner: it.Owner, CreatedAt: it.CreatedAt})
	}
	return out, nil
}

// DeleteLink — DELETE /api/links/{alias}. Нет такой ссылки (или она уже удалена) — ErrNotFound,
// чужая ссылка у обычного пользователя — ErrForbidden.
func (c *Client) DeleteLink(ctx context.Context, token, alias string) error {
	return c.do(ctx, http.MethodDelete, "/api/links/"+url.PathEscape(alias), token, nil, nil)
}

// общая часть

// do отправляет запрос. extra - пары «имя заголовка, значение» (например, Idempotency-Key).
func (c *Client) do(ctx context.Context, method, path, token string, body, out any, extra ...string) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(extra); i += 2 {
		req.Header.Set(extra[i], extra[i+1])
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return transportError(err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return transportError(err)
	}

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if out == nil {
			return nil
		}
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("%w: ответ не разобран: %v", ErrServer, err)
		}
		return nil
	}
	return statusError(resp.StatusCode, serverMessage(data))
}

// transportError отличает «не дождались ответа» от «сервер недоступен».
// Текст исходной ошибки содержит адрес запроса, но не токен и не пароль.
func transportError(err error) error {
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return fmt.Errorf("%w: %v", ErrTimeout, err)
	}
	return fmt.Errorf("%w: %v", ErrUnavailable, err)
}

func statusError(status int, msg string) error {
	var kind error
	switch {
	case status == http.StatusUnauthorized:
		kind = ErrUnauthorized
	case status == http.StatusForbidden:
		kind = ErrForbidden
	case status == http.StatusNotFound:
		kind = ErrNotFound
	case status == http.StatusConflict:
		kind = ErrConflict
	case status == http.StatusTooManyRequests:
		kind = ErrTooManyRequests
	case status == http.StatusInternalServerError && msg == msgAliasGeneration:
		kind = ErrAliasGeneration
	case status >= 500:
		kind = ErrServer
	case status >= 400:
		kind = ErrInvalid
	default:
		kind = ErrServer
	}
	if msg == "" {
		return fmt.Errorf("%w (HTTP %d)", kind, status)
	}
	return fmt.Errorf("%w (HTTP %d: %s)", kind, status, msg)
}

// serverMessage достаёт поле error из ответа вида {"status":"Error","error":"..."}.
func serverMessage(data []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(data, &e) != nil {
		return ""
	}
	return e.Error
}

// чтение токена

type tokenClaims struct {
	Login string `json:"login"`
	Role  string `json:"role"`
	Exp   int64  `json:"exp"`
}

// readClaims читает полезную часть JWT без проверки подписи: бот не знает секрет сервера
// и не должен его знать. Данные нужны только для оформления экранов (имя в приветствии,
// кнопка «Все ссылки»); подлинность токена и роль сервер проверяет при каждом запросе.
func readClaims(token string) (tokenClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return tokenClaims{}, errors.New("токен имеет неверный формат")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return tokenClaims{}, errors.New("токен имеет неверный формат")
	}
	var c tokenClaims
	if err := json.Unmarshal(raw, &c); err != nil {
		return tokenClaims{}, errors.New("токен имеет неверный формат")
	}
	return c, nil
}
