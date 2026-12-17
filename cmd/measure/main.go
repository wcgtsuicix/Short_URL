// Порядок работы: регистрация пользователей, заполнение базы ссылками (создаются через API),
// затем измерение под нагрузкой в течение -duration. Код возврата 0 - нормы выполнены, 1 - нет, 2 - сбой подготовки.
//
//	go run ./cmd/measure -base http://localhost:8080 -users 10 -links 10000 -duration 30s
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net/http"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"
)

const (
	redirectLimit = 1 * time.Second // NFR-01: переходы
	otherLimit    = 2 * time.Second // NFR-01: остальные запросы
	password      = "perf-password-1"
)

type config struct {
	base     string
	users    int
	links    int
	duration time.Duration
}

func main() {
	var cfg config
	flag.StringVar(&cfg.base, "base", "http://localhost:8080", "адрес сервера")
	flag.IntVar(&cfg.users, "users", 10, "число одновременных пользователей")
	flag.IntVar(&cfg.links, "links", 10000, "сколько ссылок должно быть в базе перед измерением")
	flag.DurationVar(&cfg.duration, "duration", 30*time.Second, "сколько времени измерять под нагрузкой")
	flag.Parse()

	pass, err := run(context.Background(), os.Stdout, cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ошибка:", err)
		os.Exit(2)
	}
	if !pass {
		os.Exit(1)
	}
}

// статистика

// percentile возвращает значение по методу «ближайшего ранга» из отсортированного списка (p от 0 до 100).
func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Ceil(p/100*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

type stats struct {
	count, errors      int
	min, p50, p95, p99 time.Duration
	max                time.Duration
}

func summarize(durs []time.Duration, errs int) stats {
	s := stats{count: len(durs), errors: errs}
	if len(durs) == 0 {
		return s
	}
	sorted := append([]time.Duration(nil), durs...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	s.min, s.max = sorted[0], sorted[len(sorted)-1]
	s.p50, s.p95, s.p99 = percentile(sorted, 50), percentile(sorted, 95), percentile(sorted, 99)
	return s
}

// meets: есть измерения, нет ошибок и 95-й перцентиль не превышает предел.
func (s stats) meets(limit time.Duration) bool {
	return s.count > 0 && s.errors == 0 && s.p95 <= limit
}

type collector struct {
	mu   sync.Mutex
	durs map[string][]time.Duration
	errs map[string]int
}

func newCollector() *collector {
	return &collector{durs: map[string][]time.Duration{}, errs: map[string]int{}}
}

func (c *collector) add(class string, d time.Duration, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.durs[class] = append(c.durs[class], d)
	if !ok {
		c.errs[class]++
	}
}

// merge объединяет несколько классов запросов в одну выборку.
func (c *collector) merge(classes ...string) ([]time.Duration, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var all []time.Duration
	errs := 0
	for _, cl := range classes {
		all = append(all, c.durs[cl]...)
		errs += c.errs[cl]
	}
	return all, errs
}

// запросы

type apiClient struct {
	base string
	http *http.Client
}

func newAPIClient(base string, users int) *apiClient {
	return &apiClient{
		base: strings.TrimRight(base, "/"),
		http: &http.Client{
			Timeout:       30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport:     &http.Transport{MaxIdleConnsPerHost: users * 2},
		},
	}
}

// do отправляет запрос и возвращает код ответа, тело и время от отправки до получения всего ответа.
func (c *apiClient) do(method, path, token string, body any) (int, []byte, time.Duration, error) {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, 0, err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.base+path, rd)
	if err != nil {
		return 0, nil, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	start := time.Now()
	res, err := c.http.Do(req)
	if err != nil {
		return 0, nil, time.Since(start), err
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	_ = res.Body.Close()
	return res.StatusCode, data, time.Since(start), err
}

func (c *apiClient) setupUser(login string) (string, error) {
	creds := map[string]string{"login": login, "password": password}
	code, data, _, err := c.do(http.MethodPost, "/api/auth/register", "", creds)
	if err != nil {
		return "", err
	}
	if code != http.StatusCreated {
		return "", fmt.Errorf("регистрация %s: HTTP %d %s", login, code, strings.TrimSpace(string(data)))
	}
	code, data, _, err = c.do(http.MethodPost, "/api/auth/login", "", creds)
	if err != nil {
		return "", err
	}
	var out struct {
		Token string `json:"token"`
	}
	if code != http.StatusOK || json.Unmarshal(data, &out) != nil || out.Token == "" {
		return "", fmt.Errorf("вход %s: HTTP %d %s", login, code, strings.TrimSpace(string(data)))
	}
	return out.Token, nil
}

func aliasFrom(data []byte) string {
	var out struct {
		Alias string `json:"alias"`
	}
	_ = json.Unmarshal(data, &out)
	return out.Alias
}

func randomURL(rng *rand.Rand) string {
	return "https://example.org/perf/" + strconv.FormatInt(rng.Int63(), 36)
}

// нагрузка

type user struct {
	token   string
	aliases []string
}

// seed создаёт ссылки пользователя; запросы идут по одному, пользователи работают параллельно.
func seed(c *apiClient, u *user, n int, seedVal int64, col *collector) error {
	rng := rand.New(rand.NewSource(seedVal))
	for i := 0; i < n; i++ {
		code, data, d, err := c.do(http.MethodPost, "/api/links", u.token, map[string]string{"url": randomURL(rng)})
		col.add("seed", d, err == nil && code == http.StatusOK)
		if err != nil || code != http.StatusOK {
			return fmt.Errorf("создание ссылки при заполнении: HTTP %d, %v", code, err)
		}
		u.aliases = append(u.aliases, aliasFrom(data))
	}
	return nil
}

// worker выполняет смесь запросов: 60 % переходов, 20 % списков, 15 % созданий, 5 % удалений.
func worker(ctx context.Context, c *apiClient, u *user, seedVal int64, col *collector) {
	rng := rand.New(rand.NewSource(seedVal))
	for ctx.Err() == nil {
		p := rng.Intn(100)
		switch {
		case p < 60 && len(u.aliases) > 0:
			a := u.aliases[rng.Intn(len(u.aliases))]
			code, _, d, err := c.do(http.MethodGet, "/r/"+a, "", nil)
			col.add("redirect", d, err == nil && code == http.StatusFound)
		case p < 80:
			page := 1 + rng.Intn(3)
			code, _, d, err := c.do(http.MethodGet, "/api/links?page="+strconv.Itoa(page), u.token, nil)
			col.add("list", d, err == nil && code == http.StatusOK)
		case p < 95:
			code, data, d, err := c.do(http.MethodPost, "/api/links", u.token, map[string]string{"url": randomURL(rng)})
			ok := err == nil && code == http.StatusOK
			col.add("create", d, ok)
			if ok {
				u.aliases = append(u.aliases, aliasFrom(data))
			}
		default:
			if len(u.aliases) == 0 {
				continue
			}
			i := rng.Intn(len(u.aliases))
			code, _, d, err := c.do(http.MethodDelete, "/api/links/"+u.aliases[i], u.token, nil)
			ok := err == nil && code == http.StatusOK
			col.add("delete", d, ok)
			if ok {
				u.aliases = append(u.aliases[:i], u.aliases[i+1:]...)
			}
		}
	}
}

// run выполняет подготовку и измерение, печатает отчёт в out и сообщает, выполнены ли нормы NFR-01.
func run(ctx context.Context, out io.Writer, cfg config) (bool, error) {
	if cfg.users < 1 || cfg.links < 0 || cfg.duration <= 0 {
		return false, errors.New("нужны users >= 1, links >= 0 и duration > 0")
	}
	c := newAPIClient(cfg.base, cfg.users)

	fmt.Fprintf(out, "Измерение времени ответа (NFR-01, AT-15)\n")
	fmt.Fprintf(out, "Сервер: %s; пользователей: %d; ссылок в базе: %d; длительность: %s\n", cfg.base, cfg.users, cfg.links, cfg.duration)
	fmt.Fprintf(out, "Компьютер: %d ядер (%s/%s), %s; начало: %s\n\n",
		runtime.NumCPU(), runtime.GOOS, runtime.GOARCH, runtime.Version(), time.Now().Format("02.01.2006 15:04:05"))

	// 1. Пользователи. Имена уникальны для каждого запуска, поэтому прежние данные не мешают.
	stamp := strconv.FormatInt(time.Now().Unix(), 36)
	users := make([]*user, cfg.users)
	for i := range users {
		tok, err := c.setupUser(fmt.Sprintf("perf%s_%d", stamp, i))
		if err != nil {
			return false, err
		}
		users[i] = &user{token: tok}
	}

	// 2. Заполнение: каждый пользователь создаёт свою долю ссылок.
	seedCol := newCollector()
	var wg sync.WaitGroup
	errCh := make(chan error, cfg.users)
	for i, u := range users {
		n := cfg.links / cfg.users
		if i < cfg.links%cfg.users {
			n++
		}
		wg.Add(1)
		go func(i int, u *user, n int) {
			defer wg.Done()
			if err := seed(c, u, n, int64(i+1), seedCol); err != nil {
				errCh <- err
			}
		}(i, u, n)
	}
	wg.Wait()
	close(errCh)
	if err := <-errCh; err != nil {
		return false, err
	}
	seedDurs, seedErrs := seedCol.merge("seed")
	s := summarize(seedDurs, seedErrs)
	fmt.Fprintf(out, "Заполнение: создано %d ссылок, 95%% запросов не дольше %s, максимум %s\n\n", s.count, s.p95.Round(time.Microsecond), s.max.Round(time.Microsecond))

	// 3. Измерение под нагрузкой.
	col := newCollector()
	mctx, cancel := context.WithTimeout(ctx, cfg.duration)
	defer cancel()
	started := time.Now()
	for i, u := range users {
		wg.Add(1)
		go func(i int, u *user) {
			defer wg.Done()
			worker(mctx, c, u, int64(1000+i), col)
		}(i, u)
	}
	wg.Wait()
	elapsed := time.Since(started)

	// 4. Отчёт.
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "Запрос\tЧисло\tОшибок\tМин\t50 %\t95 %\t99 %\tМакс")
	row := func(name string, s stats) {
		fmt.Fprintf(tw, "%s\t%d\t%d\t%s\t%s\t%s\t%s\t%s\n", name, s.count, s.errors,
			s.min.Round(time.Microsecond), s.p50.Round(time.Microsecond), s.p95.Round(time.Microsecond),
			s.p99.Round(time.Microsecond), s.max.Round(time.Microsecond))
	}
	for _, cl := range []struct{ class, name string }{
		{"redirect", "переход /r/{код}"}, {"list", "список ссылок"}, {"create", "создание ссылки"}, {"delete", "удаление ссылки"},
	} {
		d, e := col.merge(cl.class)
		row(cl.name, summarize(d, e))
	}
	rd, re := col.merge("redirect")
	od, oe := col.merge("list", "create", "delete")
	red, other := summarize(rd, re), summarize(od, oe)
	row("ИТОГО переходы", red)
	row("ИТОГО остальные", other)
	_ = tw.Flush()

	total := red.count + other.count
	fmt.Fprintf(out, "\nВсего запросов: %d за %s (%.0f запросов/с)\n", total, elapsed.Round(time.Millisecond), float64(total)/elapsed.Seconds())

	okRed, okOther := red.meets(redirectLimit), other.meets(otherLimit)
	verdict := func(ok bool) string {
		if ok {
			return "выполнено"
		}
		return "НЕ ВЫПОЛНЕНО"
	}
	fmt.Fprintf(out, "NFR-01, переходы: 95 %% не дольше %s - %s (95 %%: %s, ошибок: %d)\n", redirectLimit, verdict(okRed), red.p95.Round(time.Microsecond), red.errors)
	fmt.Fprintf(out, "NFR-01, остальные: 95 %% не дольше %s - %s (95 %%: %s, ошибок: %d)\n", otherLimit, verdict(okOther), other.p95.Round(time.Microsecond), other.errors)
	return okRed && okOther, nil
}
