package router_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"short_url/internal/http-server/handlers/url/save"
	"short_url/internal/http-server/router"
	"short_url/internal/lib/auth"
	"short_url/internal/storage/memory"
	"short_url/internal/storage/postgresql"
	"short_url/internal/storage/postgresql/pgtest"
)

// Проверки спринта 3 на уровне REST API: безопасность (NFR-03-07, NFR-06), защита от повторов
// (FR-37, NFR-10, NFR-11) и ограничение попыток входа. Запросы идут по HTTP через тот же
// маршрутизатор, что и в работе. По умолчанию вместо PostgreSQL используется хранилище в памяти;
// если задана переменная TEST_DATABASE_URL, те же проверки выполняются на настоящей PostgreSQL.

var (
	_ router.Storage     = (*memory.Store)(nil)
	_ save.KeyedURLSaver = (*memory.Store)(nil)
)

const (
	testSecret = "0123456789abcdef0123456789abcdef-test-secret"
	goodPass   = "password-123"
)

// syncBuffer - буфер журнала, безопасный при записи из нескольких запросов.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

// roleSetter назначает роль - то, что при подготовке стенда делает cmd/admin.
type roleSetter interface {
	SetUserRole(login, role string) error
}

type api struct {
	t      *testing.T
	srv    *httptest.Server
	store  roleSetter // nil, если у хранилища нет назначения ролей
	tokens *auth.TokenManager
	logs   *syncBuffer
	client *http.Client
}

type resp struct {
	code   int
	body   string
	header http.Header
}

// newStore возвращает PostgreSQL в отдельной схеме, если задана TEST_DATABASE_URL, иначе память.
func newStore(t *testing.T) router.Storage {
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

func newAPI(t *testing.T, opts router.Options) *api {
	t.Helper()
	return newAPIOn(t, newStore(t), opts)
}

func newAPIOn(t *testing.T, st router.Storage, opts router.Options) *api {
	t.Helper()
	tokens, err := auth.NewTokenManager(testSecret, time.Hour)
	if err != nil {
		t.Fatalf("NewTokenManager: %v", err)
	}
	logs := &syncBuffer{}
	log := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	srv := httptest.NewServer(router.New(log, st, tokens, opts))
	t.Cleanup(srv.Close)

	a := &api{
		t: t, srv: srv, tokens: tokens, logs: logs,
		client: &http.Client{
			Timeout:       10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	if rs, ok := st.(roleSetter); ok {
		a.store = rs
	}
	return a
}

// do отправляет запрос. body: nil, строка (отправляется как есть) или значение для JSON.
// headers - пары «имя, значение». При сбое сети возвращает code -1 (безопасно вызывать из горутин).
func (a *api) do(method, path, token string, body any, headers ...string) resp {
	a.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			a.t.Errorf("json: %v", err)
			return resp{code: -1}
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, a.srv.URL+path, rd)
	if err != nil {
		a.t.Errorf("NewRequest: %v", err)
		return resp{code: -1}
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := a.client.Do(req)
	if err != nil {
		a.t.Errorf("%s %s: %v", method, path, err)
		return resp{code: -1}
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return resp{code: res.StatusCode, body: string(raw), header: res.Header}
}

func (a *api) register(login, pass string) resp {
	return a.do(http.MethodPost, "/api/auth/register", "", map[string]string{"login": login, "password": pass})
}

func (a *api) login(login, pass string) resp {
	return a.do(http.MethodPost, "/api/auth/login", "", map[string]string{"login": login, "password": pass})
}

// user регистрирует пользователя и возвращает токен его входа.
func (a *api) user(login string) string {
	a.t.Helper()
	if r := a.register(login, goodPass); r.code != http.StatusCreated {
		a.t.Fatalf("регистрация %s: код %d, %s", login, r.code, r.body)
	}
	r := a.login(login, goodPass)
	if r.code != http.StatusOK {
		a.t.Fatalf("вход %s: код %d, %s", login, r.code, r.body)
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal([]byte(r.body), &out); err != nil || out.Token == "" {
		a.t.Fatalf("в ответе входа нет токена: %s", r.body)
	}
	return out.Token
}

func (a *api) create(token, rawURL, alias string, headers ...string) resp {
	a.t.Helper()
	body := map[string]string{"url": rawURL}
	if alias != "" {
		body["alias"] = alias
	}
	return a.do(http.MethodPost, "/api/links", token, body, headers...)
}

func aliasOf(t *testing.T, r resp) string {
	t.Helper()
	var out struct {
		Alias string `json:"alias"`
	}
	if err := json.Unmarshal([]byte(r.body), &out); err != nil {
		t.Fatalf("ответ не разобран: %s", r.body)
	}
	return out.Alias
}

// aliases возвращает коды ссылок со страницы списка.
func (a *api) aliases(token, path string) []string {
	a.t.Helper()
	r := a.do(http.MethodGet, path, token, nil)
	if r.code != http.StatusOK {
		a.t.Fatalf("GET %s: код %d, %s", path, r.code, r.body)
	}
	var out struct {
		Links []struct {
			Alias string `json:"alias"`
		} `json:"links"`
	}
	if err := json.Unmarshal([]byte(r.body), &out); err != nil {
		a.t.Fatalf("список не разобран: %s", r.body)
	}
	var res []string
	for _, l := range out.Links {
		res = append(res, l.Alias)
	}
	return res
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// ---------- безопасность ----------

// NFR-06, AT-14: пароли, токены и хеши не попадают в журнал сервера.
func TestSecretsAreNotLogged(t *testing.T) {
	a := newAPI(t, router.Options{})
	const pass = "Sup3r-Secret-Pass-1"
	if r := a.register("logger_1", pass); r.code != http.StatusCreated {
		t.Fatalf("регистрация: %d %s", r.code, r.body)
	}
	a.login("logger_1", "wrong-password-1") // неудачный вход тоже пишется в журнал
	r := a.login("logger_1", pass)
	var out struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal([]byte(r.body), &out)
	if out.Token == "" {
		t.Fatalf("вход не удался: %s", r.body)
	}
	cr := a.create(out.Token, "https://example.org/a", "")
	alias := aliasOf(t, cr)
	a.do(http.MethodGet, "/api/links", out.Token, nil)
	a.do(http.MethodDelete, "/api/links/"+alias, out.Token, nil)

	logs := a.logs.String()
	if !strings.Contains(logs, "user logged in") {
		t.Fatal("в журнале нет записи о входе: проверка не имеет смысла")
	}
	for name, secret := range map[string]string{
		"пароль":          pass,
		"неверный пароль": "wrong-password-1",
		"токен":           out.Token,
		"заголовок":       "Bearer",
		"хеш пароля":      "$2a$",
	} {
		if strings.Contains(logs, secret) {
			t.Errorf("в журнал попал секрет (%s)", name)
		}
	}
}

// NFR-07, AT-02: регистрация не выдаёт роль администратора, даже если прислать role=admin.
func TestRegisterCannotGrantAdmin(t *testing.T) {
	a := newAPI(t, router.Options{})
	r := a.do(http.MethodPost, "/api/auth/register", "", `{"login":"sneaky_1","password":"password-123","role":"admin","is_admin":true}`)
	if r.code != http.StatusCreated {
		t.Fatalf("регистрация: %d %s", r.code, r.body)
	}
	tok := a.token("sneaky_1")
	claims, err := a.tokens.Parse(tok)
	if err != nil || claims.Role != auth.RoleUser {
		t.Fatalf("роль в токене %q (%v), ожидали user", claims.Role, err)
	}
	if got := a.do(http.MethodGet, "/api/admin/links", tok, nil).code; got != http.StatusForbidden {
		t.Errorf("список администратора для «пользователя»: код %d, ожидали 403", got)
	}
}

func (a *api) token(login string) string {
	a.t.Helper()
	r := a.login(login, goodPass)
	var out struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal([]byte(r.body), &out); err != nil || out.Token == "" {
		a.t.Fatalf("вход %s: %d %s", login, r.code, r.body)
	}
	return out.Token
}

// NFR-03, AT-14: поддельные, чужие и просроченные токены не принимаются.
func TestForgedTokensAreRejected(t *testing.T) {
	a := newAPI(t, router.Options{})
	good := a.user("victim_1")
	if a.do(http.MethodGet, "/api/links", good, nil).code != http.StatusOK {
		t.Fatal("исправный токен должен приниматься")
	}

	parts := strings.Split(good, ".")
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		t.Fatal(err)
	}
	claims["role"] = "admin"
	forged, _ := json.Marshal(claims)

	other, _ := auth.NewTokenManager("another-secret-another-secret-123456", time.Hour)
	foreign, _, _ := other.Issue(auth.Claims{UserID: 1, Login: "victim_1", Role: auth.RoleAdmin})

	expiredMgr, _ := auth.NewTokenManager(testSecret, time.Nanosecond)
	expired, _, _ := expiredMgr.Issue(auth.Claims{UserID: 1, Login: "victim_1", Role: auth.RoleUser})

	noneHeader := b64([]byte(`{"alg":"none","typ":"JWT"}`))
	nonePayload := b64([]byte(`{"sub":"1","login":"victim_1","role":"admin","exp":` + strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10) + `}`))

	cases := map[string]string{
		"роль изменена, подпись прежняя": parts[0] + "." + b64(forged) + "." + parts[2],
		"подпись чужим секретом":         foreign,
		"просроченный токен":             expired,
		"алгоритм none без подписи":      noneHeader + "." + nonePayload + ".",
		"не токен":         "abc",
		"три пустые части": "..",
		"мусор в частях":   "a.b.c",
	}
	for name, tok := range cases {
		for _, path := range []string{"/api/links", "/api/admin/links"} {
			if code := a.do(http.MethodGet, path, tok, nil).code; code != http.StatusUnauthorized {
				t.Errorf("%s, GET %s: код %d, ожидали 401", name, path, code)
			}
		}
	}
	// Схема Basic вместо Bearer.
	if code := a.do(http.MethodGet, "/api/links", "", nil, "Authorization", "Basic dXNlcjpwYXNz").code; code != http.StatusUnauthorized {
		t.Errorf("схема Basic: код %d, ожидали 401", code)
	}
}

// NFR-03: каждый защищённый адрес без токена отвечает 401.
func TestProtectedRoutesNeedToken(t *testing.T) {
	a := newAPI(t, router.Options{})
	routes := []struct{ method, path string }{
		{http.MethodPost, "/api/links"},
		{http.MethodGet, "/api/links"},
		{http.MethodDelete, "/api/links/anything"},
		{http.MethodGet, "/api/admin/links"},
	}
	for _, rt := range routes {
		var body any
		if rt.method == http.MethodPost {
			body = map[string]string{"url": "https://example.org"}
		}
		if code := a.do(rt.method, rt.path, "", body).code; code != http.StatusUnauthorized {
			t.Errorf("%s %s без токена: код %d, ожидали 401", rt.method, rt.path, code)
		}
	}
}

// NFR-03, NFR-04, AT-11: чужую ссылку удалить нельзя, она продолжает открываться.
func TestCannotDeleteForeignLink(t *testing.T) {
	a := newAPI(t, router.Options{})
	ownerTok, otherTok := a.user("owner_1"), a.user("other_1")
	alias := aliasOf(t, a.create(ownerTok, "https://example.org/mine", ""))

	if code := a.do(http.MethodDelete, "/api/links/"+alias, otherTok, nil).code; code != http.StatusForbidden {
		t.Fatalf("удаление чужой ссылки: код %d, ожидали 403", code)
	}
	if r := a.do(http.MethodGet, "/r/"+alias, "", nil); r.code != http.StatusFound || r.header.Get("Location") != "https://example.org/mine" {
		t.Errorf("чужая ссылка должна жить: код %d, Location %q", r.code, r.header.Get("Location"))
	}
	if got := a.aliases(otherTok, "/api/links"); len(got) != 0 {
		t.Errorf("в списке другого пользователя чужие ссылки: %v", got)
	}
}

// FR-56, AT-12: в списке администратора нет хешей паролей и токенов.
func TestAdminListHasNoSecrets(t *testing.T) {
	a := newAPI(t, router.Options{})
	userTok := a.user("anna_k")
	a.create(userTok, "https://example.org/a", "")
	a.user("boss_1")
	if err := a.store.SetUserRole("boss_1", "admin"); err != nil {
		t.Fatal(err)
	}
	adm := a.token("boss_1")

	r := a.do(http.MethodGet, "/api/admin/links", adm, nil)
	if r.code != http.StatusOK || !strings.Contains(r.body, `"owner":"anna_k"`) {
		t.Fatalf("список администратора: %d %s", r.code, r.body)
	}
	for _, secret := range []string{"$2a$", "password", userTok, adm} {
		if strings.Contains(r.body, secret) {
			t.Errorf("в ответе администратору есть %q", secret)
		}
	}
}

// NFR-08: опасные адреса и коды отклоняются, строки вида «SQL-инъекция» остаются обычными данными.
func TestInjectionLikeInputIsHarmless(t *testing.T) {
	a := newAPI(t, router.Options{})
	tok := a.user("tester_1")

	for _, bad := range []string{"javascript:alert(1)", "ftp://example.org/x", "https://user:pass@example.org/", "data:text/html,<script>1</script>"} {
		if code := a.create(tok, bad, "").code; code != http.StatusBadRequest {
			t.Errorf("адрес %q: код %d, ожидали 400", bad, code)
		}
	}
	for _, bad := range []string{"'; DROP TABLE url;--", "a' OR '1'='1", "../../etc/passwd", "<script>", "код123"} {
		if code := a.create(tok, "https://example.org", bad).code; code != http.StatusBadRequest {
			t.Errorf("код %q: код ответа %d, ожидали 400", bad, code)
		}
	}
	if code := a.register("x'; DROP TABLE users;--", goodPass).code; code != http.StatusBadRequest {
		t.Errorf("логин с кавычкой: код %d, ожидали 400", code)
	}
	if code := a.login("' OR '1'='1' --", "' OR '1'='1' --").code; code != http.StatusUnauthorized {
		t.Errorf("вход с «инъекцией»: код %d, ожидали 401", code)
	}
	// Страница удаления не должна воспринимать код как команду.
	if code := a.do(http.MethodDelete, "/api/links/'%3B%20DROP%20TABLE%20url%3B--", tok, nil).code; code != http.StatusNotFound {
		t.Errorf("удаление по коду с кавычкой: код %d, ожидали 404", code)
	}
}

// Слишком большое тело запроса отклоняется, а не читается целиком.
func TestOversizedBodiesAreRejected(t *testing.T) {
	a := newAPI(t, router.Options{})
	tok := a.user("big_1")
	huge := `{"url":"https://example.org/` + strings.Repeat("a", 60_000) + `"}`
	if code := a.do(http.MethodPost, "/api/links", tok, huge).code; code != http.StatusBadRequest {
		t.Errorf("создание с телом 100 КБ: код %d, ожидали 400", code)
	}
	hugeLogin := `{"login":"` + strings.Repeat("a", 60_000) + `","password":"password-123"}`
	if code := a.do(http.MethodPost, "/api/auth/login", "", hugeLogin).code; code != http.StatusBadRequest {
		t.Errorf("вход с телом 100 КБ: код %d, ожидали 400", code)
	}
}

// Защитные заголовки есть на всех ответах, в том числе на переходе по ссылке.
func TestSecurityHeaders(t *testing.T) {
	a := newAPI(t, router.Options{})
	tok := a.user("headers_1")
	alias := aliasOf(t, a.create(tok, "https://example.org/h", ""))
	for _, path := range []string{"/r/" + alias, "/r/unknown", "/api/links"} {
		r := a.do(http.MethodGet, path, tok, nil)
		if r.header.Get("X-Content-Type-Options") != "nosniff" || r.header.Get("X-Frame-Options") != "DENY" ||
			r.header.Get("Referrer-Policy") != "no-referrer" {
			t.Errorf("GET %s: нет защитных заголовков: %v", path, r.header)
		}
	}
}

// failingStore имитирует сбой базы: текст ошибки содержит «внутренности», которые нельзя показывать.
type failingStore struct{ *memory.Store }

func (failingStore) SaveURL(string, string, int64) (int64, error) {
	return 0, errors.New("pq: password authentication failed for user postgres at db-host:5432 password=hunter2")
}

// NFR-06: внутренняя ошибка не раскрывает клиенту подробности.
func TestInternalErrorsDoNotLeak(t *testing.T) {
	a := newAPIOn(t, failingStore{memory.New()}, router.Options{})
	tok := a.user("leak_1")
	r := a.create(tok, "https://example.org", "")
	if r.code != http.StatusInternalServerError {
		t.Fatalf("код %d, ожидали 500", r.code)
	}
	for _, secret := range []string{"hunter2", "db-host", "postgres", "pq:"} {
		if strings.Contains(r.body, secret) {
			t.Errorf("в ответе клиенту есть %q: %s", secret, r.body)
		}
	}
}

// ---------- защита от повторов ----------

// FR-37, AT-08: повтор запроса с тем же ключом не создаёт вторую ссылку.
func TestIdempotentCreate(t *testing.T) {
	a := newAPI(t, router.Options{})
	tok := a.user("anna_k")
	key := []string{save.IdempotencyHeader, "tg-1001"}

	first := a.create(tok, "https://example.org/a", "", key...)
	if first.code != http.StatusOK || first.header.Get(save.ReplayedHeader) != "" {
		t.Fatalf("первый запрос: код %d, заголовок повтора %q", first.code, first.header.Get(save.ReplayedHeader))
	}
	alias := aliasOf(t, first)

	again := a.create(tok, "https://example.org/a", "", key...)
	if again.code != http.StatusOK || aliasOf(t, again) != alias || again.header.Get(save.ReplayedHeader) != "true" {
		t.Errorf("повтор: код %d, код ссылки %q (ожидали %q), заголовок повтора %q",
			again.code, aliasOf(t, again), alias, again.header.Get(save.ReplayedHeader))
	}
	if got := a.aliases(tok, "/api/links"); len(got) != 1 || got[0] != alias {
		t.Errorf("после повтора в списке %v, ожидали одну ссылку %s", got, alias)
	}

	// Тот же ключ с другим телом возвращает прежнюю ссылку (ЛР3: «возвращается прежний результат»).
	other := a.create(tok, "https://example.org/other", "", key...)
	if aliasOf(t, other) != alias {
		t.Errorf("тот же ключ с другим адресом должен вернуть прежнюю ссылку, получили %q", aliasOf(t, other))
	}
}

// Свой код: повтор с тем же ключом - успех, а без ключа - 409 (код занят).
func TestIdempotentCreateWithCustomAlias(t *testing.T) {
	a := newAPI(t, router.Options{})
	tok := a.user("anna_k")
	key := []string{save.IdempotencyHeader, "tg-1002"}

	if r := a.create(tok, "https://example.org/d", "docs-2026", key...); r.code != http.StatusOK || aliasOf(t, r) != "docs-2026" {
		t.Fatalf("первый запрос: %d %s", r.code, r.body)
	}
	if r := a.create(tok, "https://example.org/d", "docs-2026", key...); r.code != http.StatusOK || aliasOf(t, r) != "docs-2026" || r.header.Get(save.ReplayedHeader) != "true" {
		t.Errorf("повтор с ключом: %d %s", r.code, r.body)
	}
	if r := a.create(tok, "https://example.org/d", "docs-2026"); r.code != http.StatusConflict {
		t.Errorf("тот же код без ключа: код %d, ожидали 409", r.code)
	}
	if r := a.create(tok, "https://example.org/d", "docs-2026", save.IdempotencyHeader, "tg-1003"); r.code != http.StatusConflict {
		t.Errorf("тот же код с новым ключом: код %d, ожидали 409", r.code)
	}
}

// Ключи разных пользователей не пересекаются; без ключа каждый запрос создаёт новую ссылку (A-03).
func TestIdempotencyKeysAreScopedPerUser(t *testing.T) {
	a := newAPI(t, router.Options{})
	tokA, tokB := a.user("anna_k"), a.user("bob_2")
	key := []string{save.IdempotencyHeader, "tg-2001"}

	ra := a.create(tokA, "https://example.org/a", "", key...)
	rb := a.create(tokB, "https://example.org/a", "", key...)
	if aliasOf(t, ra) == aliasOf(t, rb) || rb.header.Get(save.ReplayedHeader) != "" {
		t.Errorf("ключ другого пользователя не должен давать чужую ссылку: %q и %q", aliasOf(t, ra), aliasOf(t, rb))
	}

	a.create(tokA, "https://example.org/same", "")
	a.create(tokA, "https://example.org/same", "")
	if got := a.aliases(tokA, "/api/links"); len(got) != 3 {
		t.Errorf("у Анны %d ссылок, ожидали 3 (одна по ключу и две без ключа)", len(got))
	}
}

// Ключ должен быть печатным ASCII не длиннее 64 символов.
func TestInvalidIdempotencyKey(t *testing.T) {
	a := newAPI(t, router.Options{})
	tok := a.user("anna_k")
	for name, key := range map[string]string{
		"65 символов": strings.Repeat("k", 65),
		"с пробелом":  "tg 1",
	} {
		if r := a.create(tok, "https://example.org", "", save.IdempotencyHeader, key); r.code != http.StatusBadRequest {
			t.Errorf("ключ %s: код %d, ожидали 400", name, r.code)
		}
	}
	if r := a.create(tok, "https://example.org", "", save.IdempotencyHeader, strings.Repeat("k", 64)); r.code != http.StatusOK {
		t.Errorf("ключ из 64 символов должен приниматься: код %d", r.code)
	}
	if got := a.aliases(tok, "/api/links"); len(got) != 1 {
		t.Errorf("ссылок %d, ожидали 1: отклонённые запросы ничего не создают", len(got))
	}
}

// NFR-11: 20 одновременных запросов с одним ключом создают ровно одну ссылку.
func TestConcurrentRequestsWithSameKey(t *testing.T) {
	a := newAPI(t, router.Options{})
	tok := a.user("anna_k")

	const n = 20
	results := make([]resp, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = a.create(tok, "https://example.org/race", "", save.IdempotencyHeader, "tg-3001")
		}(i)
	}
	wg.Wait()

	created := 0
	alias := ""
	for i, r := range results {
		if r.code != http.StatusOK {
			t.Fatalf("запрос %d: код %d, %s", i, r.code, r.body)
		}
		if alias == "" {
			alias = aliasOf(t, r)
		}
		if aliasOf(t, r) != alias {
			t.Errorf("запрос %d вернул другой код %q, ожидали %q", i, aliasOf(t, r), alias)
		}
		if r.header.Get(save.ReplayedHeader) == "" {
			created++
		}
	}
	if created != 1 {
		t.Errorf("новую ссылку создали %d запросов, ожидали ровно 1", created)
	}
	if got := a.aliases(tok, "/api/links"); len(got) != 1 {
		t.Errorf("в списке %d ссылок, ожидали 1", len(got))
	}
}

// ---------- ограничение попыток входа ----------

// Не более 3 неудач за минуту на логин; после лимита вход закрыт даже с верным паролем.
func TestLoginRateLimit(t *testing.T) {
	a := newAPI(t, router.Options{LoginMaxFails: 3, LoginWindow: time.Minute})
	a.user("anna_k")

	for i := 1; i <= 3; i++ {
		if code := a.login("anna_k", "wrong-password").code; code != http.StatusUnauthorized {
			t.Fatalf("неудачная попытка %d: код %d, ожидали 401", i, code)
		}
	}
	r := a.login("anna_k", goodPass) // пароль верный, но лимит исчерпан
	if r.code != http.StatusTooManyRequests {
		t.Fatalf("после 3 неудач: код %d, ожидали 429", r.code)
	}
	if secs, err := strconv.Atoi(r.header.Get("Retry-After")); err != nil || secs < 1 || secs > 60 {
		t.Errorf("заголовок Retry-After %q, ожидали число секунд от 1 до 60", r.header.Get("Retry-After"))
	}
	// Регистр логина не помогает обойти ограничение.
	if code := a.login("ANNA_K", goodPass).code; code != http.StatusTooManyRequests {
		t.Errorf("тот же логин в другом регистре: код %d, ожидали 429", code)
	}
	// Другой пользователь не затронут.
	a.user("bob_2")
}

// Несуществующий логин ограничивается так же, как существующий: по блокировке не узнать, есть ли логин (FR-18).
func TestLoginRateLimitDoesNotRevealLogins(t *testing.T) {
	a := newAPI(t, router.Options{LoginMaxFails: 2, LoginWindow: time.Minute})
	a.user("real_user")
	for _, login := range []string{"real_user", "no_such_user"} {
		a.login(login, "wrong-password")
		a.login(login, "wrong-password")
	}
	r1 := a.login("real_user", goodPass)
	r2 := a.login("no_such_user", goodPass)
	if r1.code != http.StatusTooManyRequests || r2.code != http.StatusTooManyRequests || r1.body != r2.body {
		t.Errorf("существующий: %d %s; несуществующий: %d %s", r1.code, r1.body, r2.code, r2.body)
	}
}

// Успешный вход обнуляет счётчик неудач.
func TestSuccessfulLoginResetsCounter(t *testing.T) {
	a := newAPI(t, router.Options{LoginMaxFails: 3, LoginWindow: time.Minute})
	a.user("anna_k")
	a.login("anna_k", "wrong-password")
	a.login("anna_k", "wrong-password")
	if code := a.login("anna_k", goodPass).code; code != http.StatusOK {
		t.Fatalf("вход: код %d", code)
	}
	a.login("anna_k", "wrong-password")
	a.login("anna_k", "wrong-password")
	if code := a.login("anna_k", goodPass).code; code != http.StatusOK {
		t.Errorf("после сброса две неудачи не должны блокировать вход: код %d", code)
	}
}

// Без настройки ограничения нет (в работе его включают настройки сервера).
func TestNoLimitByDefault(t *testing.T) {
	a := newAPI(t, router.Options{})
	a.user("anna_k")
	for i := 0; i < 8; i++ {
		if code := a.login("anna_k", "wrong-password").code; code != http.StatusUnauthorized {
			t.Fatalf("попытка %d: код %d, ожидали 401", i+1, code)
		}
	}
}
