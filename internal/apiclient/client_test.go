package apiclient

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Тесты клиента REST API: что бот отправляет серверу и как понимает ответы.
// Сервер здесь — httptest, сети и базы данных нет.

func newTestClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return New(srv.URL, 2*time.Second)
}

func writeJSON(w http.ResponseWriter, code int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = io.WriteString(w, body)
}

// makeToken собирает токен такого же вида, как у сервера (JWT: заголовок.данные.подпись).
func makeToken(login, role string, exp int64) string {
	payload, _ := json.Marshal(map[string]any{"login": login, "role": role, "sub": "7", "exp": exp})
	enc := base64.RawURLEncoding
	return enc.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`)) + "." + enc.EncodeToString(payload) + ".sig"
}

// AT-03: FR-17, FR-19 — из ответа входа бот узнаёт имя, роль и срок сеанса.
func TestLoginReadsTokenClaims(t *testing.T) {
	exp := time.Now().Add(60 * time.Minute).Unix()
	var gotBody map[string]string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/auth/login" {
			t.Errorf("запрос %s %s, ожидали POST /api/auth/login", r.Method, r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		writeJSON(w, 200, `{"status":"OK","token":"`+makeToken("Anna_K", "admin", exp)+`","expires_in":3600}`)
	})

	res, err := c.Login(context.Background(), "anna_k", "pa55word-long")
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if res.Login != "Anna_K" || res.Role != "admin" {
		t.Errorf("логин %q, роль %q; ожидали Anna_K и admin", res.Login, res.Role)
	}
	if res.ExpiresAt.Unix() != exp {
		t.Errorf("срок сеанса %v, ожидали %v", res.ExpiresAt.Unix(), exp)
	}
	if gotBody["login"] != "anna_k" || gotBody["password"] != "pa55word-long" || len(gotBody) != 2 {
		t.Errorf("тело запроса входа: %v", gotBody)
	}
}

// Неизвестная роль в токене не даёт кнопок администратора (права всё равно проверяет сервер).
func TestLoginUnknownRoleIsUser(t *testing.T) {
	exp := time.Now().Add(time.Hour).Unix()
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, `{"status":"OK","token":"`+makeToken("x_user", "root", exp)+`","expires_in":3600}`)
	})
	res, err := c.Login(context.Background(), "x_user", "password1")
	if err != nil || res.Role != "user" {
		t.Errorf("роль %q, ошибка %v; ожидали user", res.Role, err)
	}
}

// FR-18: неверные данные входа — 401, бот показывает одно сообщение.
func TestLoginWrongCredentials(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 401, `{"status":"Error","error":"invalid login or password"}`)
	})
	if _, err := c.Login(context.Background(), "a", "b"); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("ошибка %v, ожидали ErrUnauthorized", err)
	}
}

func TestLoginBrokenToken(t *testing.T) {
	for _, body := range []string{
		`{"status":"OK"}`,
		`{"status":"OK","token":"not-a-jwt","expires_in":3600}`,
		`{"status":"OK","token":"a.%%%.c","expires_in":3600}`,
		`not json`,
	} {
		b := body
		c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, b) })
		if _, err := c.Login(context.Background(), "a", "b"); !errors.Is(err, ErrServer) {
			t.Errorf("ответ %q: ошибка %v, ожидали ErrServer", b, err)
		}
	}
}

// NFR-07: в запросе регистрации нет поля роли.
func TestRegisterSendsOnlyLoginAndPassword(t *testing.T) {
	var got map[string]any
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/auth/register" {
			t.Errorf("запрос %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "" {
			t.Error("регистрация не должна отправлять токен")
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		writeJSON(w, 201, `{"status":"OK"}`)
	})
	if err := c.Register(context.Background(), "newbie_1", "password123"); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if len(got) != 2 || got["login"] != "newbie_1" || got["password"] != "password123" {
		t.Errorf("тело запроса: %v", got)
	}
}

// FR-09: занятый логин — 409.
func TestRegisterLoginTaken(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 409, `{"status":"Error","error":"login already taken"}`)
	})
	if err := c.Register(context.Background(), "taken_1", "password123"); !errors.Is(err, ErrConflict) {
		t.Errorf("ошибка %v, ожидали ErrConflict", err)
	}
}

// FR-32, NFR-03: токен передаётся в заголовке, владельца в теле нет.
func TestCreateLinkSendsTokenAndBody(t *testing.T) {
	var got map[string]any
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/links" {
			t.Errorf("запрос %s %s", r.Method, r.URL.Path)
		}
		if h := r.Header.Get("Authorization"); h != "Bearer tok-123" {
			t.Errorf("заголовок Authorization %q", h)
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		writeJSON(w, 200, `{"status":"OK","alias":"docs-2026"}`)
	})
	alias, err := c.CreateLink(context.Background(), "tok-123", "https://example.org/docs?id=17#intro", "docs-2026")
	if err != nil || alias != "docs-2026" {
		t.Fatalf("alias %q, ошибка %v", alias, err)
	}
	if got["url"] != "https://example.org/docs?id=17#intro" || got["alias"] != "docs-2026" || len(got) != 2 {
		t.Errorf("тело запроса: %v", got)
	}
}

// FR-29: если свой код не задан, поля alias в запросе нет — код выбирает сервер.
func TestCreateLinkAutoAliasOmitsField(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "alias") {
			t.Errorf("в запросе не должно быть alias: %s", raw)
		}
		writeJSON(w, 200, `{"status":"OK","alias":"Ab3xY7q"}`)
	})
	alias, err := c.CreateLink(context.Background(), "tok", "https://example.org", "")
	if err != nil || alias != "Ab3xY7q" {
		t.Errorf("alias %q, ошибка %v", alias, err)
	}
}

func TestCreateLinkNoAliasInResponse(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, `{"status":"OK"}`) })
	if _, err := c.CreateLink(context.Background(), "tok", "https://example.org", ""); !errors.Is(err, ErrServer) {
		t.Errorf("ошибка %v, ожидали ErrServer", err)
	}
}

// Коды ответов сервера превращаются в виды ошибок (ЛР3, D.4).
func TestStatusMapping(t *testing.T) {
	cases := []struct {
		status int
		body   string
		want   error
	}{
		{400, `{"status":"Error","error":"url is required"}`, ErrInvalid},
		{401, `{"status":"Error","error":"unauthorized"}`, ErrUnauthorized},
		{403, `{"status":"Error","error":"forbidden"}`, ErrForbidden},
		{404, `{"status":"Error","error":"url not found"}`, ErrNotFound},
		{409, `{"status":"Error","error":"alias already taken"}`, ErrConflict},
		{500, `{"status":"Error","error":"failed to generate unique alias"}`, ErrAliasGeneration}, // FR-70
		{500, `{"status":"Error","error":"failed to add url"}`, ErrServer},
		{503, ``, ErrServer},
		{413, ``, ErrInvalid},
	}
	for _, tc := range cases {
		tc := tc
		c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, tc.status, tc.body) })
		_, err := c.CreateLink(context.Background(), "tok", "https://example.org", "")
		if !errors.Is(err, tc.want) {
			t.Errorf("HTTP %d %q: ошибка %v, ожидали %v", tc.status, tc.body, err, tc.want)
		}
	}
}

// FR-42, FR-43, FR-55: списки — постранично, у администратора — отдельный адрес и владелец.
func TestListLinks(t *testing.T) {
	var paths []string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.RequestURI())
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("нет токена: %q", r.Header.Get("Authorization"))
		}
		writeJSON(w, 200, `{"status":"OK","page":2,"has_next":true,"has_prev":true,"links":[
			{"alias":"Kp92LmT","url":"https://example.org/news","created_at":"2026-10-08T12:00:00Z","owner":"anna_k"}]}`)
	})

	own, err := c.ListLinks(context.Background(), "tok", 2, false)
	if err != nil {
		t.Fatalf("ListLinks: %v", err)
	}
	if own.Page != 2 || !own.HasNext || !own.HasPrev || len(own.Links) != 1 {
		t.Fatalf("страница: %+v", own)
	}
	l := own.Links[0]
	if l.Alias != "Kp92LmT" || l.URL != "https://example.org/news" || l.Owner != "anna_k" ||
		!l.CreatedAt.Equal(time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("ссылка: %+v", l)
	}

	if _, err := c.ListLinks(context.Background(), "tok", 0, true); err != nil { // страница меньше 1 — первая
		t.Fatalf("ListLinks(all): %v", err)
	}
	want := []string{"/api/links?page=2", "/api/admin/links?page=1"}
	if len(paths) != 2 || paths[0] != want[0] || paths[1] != want[1] {
		t.Errorf("запрошены адреса %v, ожидали %v", paths, want)
	}
}

// FR-54: обычному пользователю список всех ссылок закрыт — 403.
func TestListAllForbidden(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 403, `{"status":"Error","error":"forbidden"}`)
	})
	if _, err := c.ListLinks(context.Background(), "tok", 1, true); !errors.Is(err, ErrForbidden) {
		t.Errorf("ошибка %v, ожидали ErrForbidden", err)
	}
}

func TestListEmpty(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, `{"status":"OK","page":1,"has_next":false,"has_prev":false,"links":[]}`)
	})
	p, err := c.ListLinks(context.Background(), "tok", 1, false)
	if err != nil || len(p.Links) != 0 || p.HasNext {
		t.Errorf("страница %+v, ошибка %v", p, err)
	}
}

// FR-49, FR-51, FR-52: удаление по коду; 404 и 403 различимы.
func TestDeleteLink(t *testing.T) {
	var method, path, auth string
	status := 200
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		method, path, auth = r.Method, r.URL.EscapedPath(), r.Header.Get("Authorization")
		writeJSON(w, status, `{"status":"OK"}`)
	})
	if err := c.DeleteLink(context.Background(), "tok", "docs-2026"); err != nil {
		t.Fatalf("DeleteLink: %v", err)
	}
	if method != http.MethodDelete || path != "/api/links/docs-2026" || auth != "Bearer tok" {
		t.Errorf("запрос %s %s, Authorization %q", method, path, auth)
	}

	status = 404
	if err := c.DeleteLink(context.Background(), "tok", "gone"); !errors.Is(err, ErrNotFound) {
		t.Errorf("ошибка %v, ожидали ErrNotFound", err)
	}
	status = 403
	if err := c.DeleteLink(context.Background(), "tok", "foreign"); !errors.Is(err, ErrForbidden) {
		t.Errorf("ошибка %v, ожидали ErrForbidden", err)
	}
	status = 401
	if err := c.DeleteLink(context.Background(), "tok", "any"); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("ошибка %v, ожидали ErrUnauthorized", err)
	}
}

// FR-61, NFR-02: если сервер не ответил вовремя, это отдельный вид ошибки.
func TestTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		writeJSON(w, 200, `{"status":"OK"}`)
	}))
	t.Cleanup(srv.Close)
	c := New(srv.URL, 50*time.Millisecond)
	if err := c.Register(context.Background(), "slow_user", "password123"); !errors.Is(err, ErrTimeout) {
		t.Errorf("ошибка %v, ожидали ErrTimeout", err)
	}
}

// FR-60: сервер выключен — «сервис недоступен», а не успех и не таймаут.
func TestUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close()
	c := New(url, time.Second)
	err := c.Register(context.Background(), "nobody_1", "password123")
	if !errors.Is(err, ErrUnavailable) {
		t.Errorf("ошибка %v, ожидали ErrUnavailable", err)
	}
}

// NFR-06: токен и пароль не попадают в тексты ошибок (они уходят в журнал бота).
func TestSecretsNotInErrors(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 500, `{"status":"Error","error":"failed to add url"}`)
	})
	_, err := c.CreateLink(context.Background(), "SECRET-TOKEN-123", "https://example.org", "")
	if err == nil || strings.Contains(err.Error(), "SECRET-TOKEN-123") {
		t.Errorf("токен попал в текст ошибки: %v", err)
	}
	err = c.Register(context.Background(), "someone_1", "SECRET-PASSWORD-1")
	if err == nil || strings.Contains(err.Error(), "SECRET-PASSWORD-1") {
		t.Errorf("пароль попал в текст ошибки: %v", err)
	}
}

func TestBaseURLTrailingSlash(t *testing.T) {
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		writeJSON(w, 201, `{"status":"OK"}`)
	}))
	t.Cleanup(srv.Close)
	c := New(srv.URL+"/", time.Second)
	if err := c.Register(context.Background(), "slash_user", "password123"); err != nil || path != "/api/auth/register" {
		t.Errorf("путь %q, ошибка %v", path, err)
	}
}

// FR-37: ключ из контекста отправляется заголовком Idempotency-Key; без него заголовка нет.
func TestCreateLinkSendsIdempotencyKey(t *testing.T) {
	var got []string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Idempotency-Key"))
		writeJSON(w, 200, `{"status":"OK","alias":"Ab3xY7q"}`)
	})
	ctx := WithIdempotencyKey(context.Background(), "tg-482910377")
	if _, err := c.CreateLink(ctx, "tok", "https://example.org", ""); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}
	if _, err := c.CreateLink(context.Background(), "tok", "https://example.org", ""); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}
	if len(got) != 2 || got[0] != "tg-482910377" || got[1] != "" {
		t.Errorf("заголовки Idempotency-Key: %q, ожидали [tg-482910377 пусто]", got)
	}
	if IdempotencyKey(ctx) != "tg-482910377" || IdempotencyKey(context.Background()) != "" {
		t.Error("IdempotencyKey должен возвращать заданный ключ, а без него - пустую строку")
	}
}

// Ключ отправляется только при создании ссылки, а не в остальных запросах.
func TestIdempotencyKeyOnlyForCreate(t *testing.T) {
	var seen []string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if k := r.Header.Get("Idempotency-Key"); k != "" {
			seen = append(seen, r.Method+" "+r.URL.Path)
		}
		writeJSON(w, 200, `{"status":"OK","page":1,"links":[]}`)
	})
	ctx := WithIdempotencyKey(context.Background(), "tg-1")
	_, _ = c.ListLinks(ctx, "tok", 1, false)
	_ = c.DeleteLink(ctx, "tok", "abc")
	if len(seen) != 0 {
		t.Errorf("ключ ушёл в запросы %v", seen)
	}
}

// Лимит попыток входа: ответ 429 отличается от неверного пароля (401).
func TestTooManyRequestsMapping(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "600")
		writeJSON(w, 429, `{"status":"Error","error":"too many failed login attempts, try again later"}`)
	})
	_, err := c.Login(context.Background(), "anna_k", "password123")
	if !errors.Is(err, ErrTooManyRequests) || errors.Is(err, ErrUnauthorized) {
		t.Errorf("ошибка %v, ожидали ErrTooManyRequests", err)
	}
}
