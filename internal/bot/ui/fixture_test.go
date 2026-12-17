package ui

import (
	"context"
	"crypto/rand"
	"strconv"
	"strings"
	"sync"
	"time"

	"short_url/internal/apiclient"
	"short_url/internal/validate"
)

// Тестовое окружение: «сервер в памяти» (MemoryBackend) с теми же данными, что были в
// демонстрационном режиме до подключения бота к REST API, и обёртка Demo, которая собирает
// Bot и MemoryBackend вместе. В работе бот ходит на настоящий сервер (apiclient.Client);
// этот код компилируется только в тестах.

type demoUser struct {
	Login    string
	Password string
	Role     Role
}

type demoLink struct {
	Alias     string
	URL       string
	Owner     string
	CreatedAt time.Time
	Deleted   bool // мягкое удаление: код остаётся занятым (FR-30)
}

// MemoryBackend повторяет поведение сервера: роли, владельцы, страницы по 10 ссылок,
// 409 для занятого кода, 403 для чужой ссылки, 404 для удалённой.
type MemoryBackend struct {
	mu    sync.Mutex
	users map[string]*demoUser // ключ — логин в нижнем регистре
	links []*demoLink          // новые первыми
}

const tokenPrefix = "demo-token:"

// who определяет пользователя по токену, как это делает сервер.
func (m *MemoryBackend) who(token string) (*demoUser, error) {
	login, ok := strings.CutPrefix(token, tokenPrefix)
	if !ok {
		return nil, apiclient.ErrUnauthorized
	}
	u := m.users[strings.ToLower(login)]
	if u == nil {
		return nil, apiclient.ErrUnauthorized
	}
	return u, nil
}

func (m *MemoryBackend) find(alias string) *demoLink {
	for _, l := range m.links {
		if l.Alias == alias {
			return l
		}
	}
	return nil
}

func (m *MemoryBackend) Register(_ context.Context, login, password string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if validate.Login(login) != nil || validate.Password(password) != nil {
		return apiclient.ErrInvalid
	}
	key := strings.ToLower(login)
	if _, taken := m.users[key]; taken {
		return apiclient.ErrConflict
	}
	m.users[key] = &demoUser{Login: login, Password: password, Role: RoleUser}
	return nil
}

func (m *MemoryBackend) Login(_ context.Context, login, password string) (apiclient.LoginResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.users[strings.ToLower(login)]
	if u == nil || u.Password != password {
		return apiclient.LoginResult{}, apiclient.ErrUnauthorized
	}
	return apiclient.LoginResult{
		Token:     tokenPrefix + u.Login,
		Login:     u.Login,
		Role:      string(u.Role),
		ExpiresAt: time.Now().Add(60 * time.Minute), // FR-19
	}, nil
}

func (m *MemoryBackend) CreateLink(_ context.Context, token, rawURL, alias string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, err := m.who(token)
	if err != nil {
		return "", err
	}
	if alias != "" {
		if m.find(alias) != nil { // занят и у активной, и у удалённой ссылки (FR-30, FR-66)
			return "", apiclient.ErrConflict
		}
	} else {
		for try := 0; try < 3; try++ { // FR-69
			if c := newAlias(7); m.find(c) == nil {
				alias = c
				break
			}
		}
		if alias == "" {
			return "", apiclient.ErrAliasGeneration
		}
	}
	m.links = append([]*demoLink{{Alias: alias, URL: rawURL, Owner: u.Login, CreatedAt: time.Now()}}, m.links...)
	return alias, nil
}

func (m *MemoryBackend) ListLinks(_ context.Context, token string, page int, all bool) (apiclient.LinkPage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, err := m.who(token)
	if err != nil {
		return apiclient.LinkPage{}, err
	}
	if all && u.Role != RoleAdmin {
		return apiclient.LinkPage{}, apiclient.ErrForbidden
	}
	var items []*demoLink
	for _, l := range m.links { // уже отсортированы: новые первыми
		if l.Deleted || (!all && l.Owner != u.Login) {
			continue
		}
		items = append(items, l)
	}
	if page < 1 {
		page = 1
	}
	out := apiclient.LinkPage{Page: page, HasPrev: page > 1}
	from := (page - 1) * PageSize
	if from >= len(items) {
		return out, nil
	}
	to := min(from+PageSize, len(items))
	out.HasNext = to < len(items)
	for _, l := range items[from:to] {
		owner := ""
		if all {
			owner = l.Owner
		}
		out.Links = append(out.Links, apiclient.Link{Alias: l.Alias, URL: l.URL, Owner: owner, CreatedAt: l.CreatedAt})
	}
	return out, nil
}

func (m *MemoryBackend) DeleteLink(_ context.Context, token, alias string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, err := m.who(token)
	if err != nil {
		return err
	}
	l := m.find(alias)
	if l == nil || l.Deleted {
		return apiclient.ErrNotFound
	}
	if u.Role != RoleAdmin && l.Owner != u.Login { // FR-52
		return apiclient.ErrForbidden
	}
	l.Deleted = true
	return nil
}

func (m *MemoryBackend) reset() {
	m.users = map[string]*demoUser{}
	for _, u := range []demoUser{
		{"admin", "admin-2026", RoleAdmin},
		{"student_01", "student-2026", RoleUser},
		{"anna_k", "pa55word-long", RoleUser},
		{"newbie", "newbie-2026", RoleUser}, // у него нет ссылок (М8)
	} {
		u := u
		m.users[strings.ToLower(u.Login)] = &u
	}

	type seed struct{ alias, url, owner string }
	seeds := []seed{
		{"Ab3xY7q", "https://example.org/docs?id=17#intro", "student_01"},
		{"Kp92LmT", "https://example.org/news", "anna_k"},
		// длинный адрес: в списке будет сокращён до 100 символов (FR-75)
		{"docs-2026", "https://example.org/docs/software-design/essential?lang=ru&utm_source=newsletter&utm_medium=email&utm_campaign=autumn-2026&ref=telegram-share-button", "anna_k"},
	}
	fillers := []string{
		"x7Qw2Zk", "Mn4pR8s", "tB6vC1d", "Hq9LzE3", "w2Yd5Fg", "Jk8Nb4P", "r3Tm7Vx",
		"Gh1sU6c", "Zp5Wq9A", "e8Dk3Lm", "Cy4Rt2n", "Vb7Xs1H", "a9Fj6Qu", "Lo3Ei8Y",
		"Ns2Mw5Z", "u6Pg4Tb", "Rd1Kx7C", "f5Hv9Jo", "Qa8Ue3S", "Bm4Ly2G",
	}
	for i, a := range fillers {
		owner := "student_01"
		if i%5 >= 3 {
			owner = "anna_k"
		}
		seeds = append(seeds, seed{a, "https://example.org/page/" + strconv.Itoa(i+1), owner})
	}
	// student_01: 13 ссылок (2 страницы), всего 23 (3 страницы) — как на М7 и М10.
	base := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	m.links = nil
	for i, s := range seeds {
		m.links = append(m.links, &demoLink{
			Alias:     s.alias,
			URL:       s.url,
			Owner:     s.owner,
			CreatedAt: base.Add(-time.Duration(i) * 13 * time.Hour),
		})
	}
}

const aliasAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

// newAlias — код из n символов [A-Za-z0-9] через crypto/rand (как у сервера, ЛР3, C.5).
// Байты ≥ 248 отбрасываются, чтобы распределение символов было равномерным.
func newAlias(n int) string {
	out := make([]byte, 0, n)
	buf := make([]byte, n*2)
	for len(out) < n {
		if _, err := rand.Read(buf); err != nil {
			panic(err)
		}
		for _, c := range buf {
			if c < 248 && len(out) < n {
				out = append(out, aliasAlphabet[int(c)%len(aliasAlphabet)])
			}
		}
	}
	return string(out)
}

// Demo — бот на сервере в памяти: в тестах те же логины и ссылки, что и раньше.
type Demo struct {
	*Bot
	*MemoryBackend
}

func NewDemo(baseURL string) *Demo {
	mb := &MemoryBackend{}
	mb.reset()
	return &Demo{Bot: NewBot(mb, baseURL, 0), MemoryBackend: mb}
}

// Reset возвращает данные и сеансы к начальному состоянию.
func (d *Demo) Reset() {
	d.MemoryBackend.reset()
	d.Bot.Reset()
}
