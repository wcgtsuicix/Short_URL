package save_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"short_url/internal/http-server/handlers/url/save"
	"short_url/internal/lib/auth"
	"short_url/internal/lib/logger/handlers/slogdiscard"
	"short_url/internal/storage"
)

// recSaver запоминает все вызовы; ответы берёт из results по очереди (дальше — успех).
type recSaver struct {
	urls    []string
	aliases []string
	results []error
}

func (s *recSaver) SaveURL(u, alias string, _ int64) (int64, error) {
	s.urls = append(s.urls, u)
	s.aliases = append(s.aliases, alias)
	i := len(s.aliases) - 1
	if i < len(s.results) && s.results[i] != nil {
		return 0, s.results[i]
	}
	return int64(i + 1), nil
}

func do(s *recSaver, body string) (*httptest.ResponseRecorder, save.Response) {
	h := save.New(slogdiscard.NewDiscardLog(), s)
	req := httptest.NewRequest(http.MethodPost, "/api/links", strings.NewReader(body))
	req = req.WithContext(auth.WithClaims(req.Context(), auth.Claims{UserID: 1, Login: "u", Role: auth.RoleUser}))
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	var resp save.Response
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	return rr, resp
}

// FR-64: формат своего кода. Граничные значения 2/3/32/33, регистр, запрещённые символы.
func TestSaveAliasFormat(t *testing.T) {
	cases := map[string]int{
		"ab":                    http.StatusBadRequest,
		"abc":                   http.StatusOK,
		strings.Repeat("a", 32): http.StatusOK,
		strings.Repeat("a", 33): http.StatusBadRequest,
		"my code":               http.StatusBadRequest,
		"код123":                http.StatusBadRequest,
		"a!b":                   http.StatusBadRequest,
		"Docs-2026":             http.StatusOK,
		"my_code-1":             http.StatusOK,
	}
	for alias, want := range cases {
		t.Run(alias, func(t *testing.T) {
			s := &recSaver{}
			rr, _ := do(s, `{"url":"https://example.org","alias":"`+alias+`"}`)
			require.Equal(t, want, rr.Code)
			if want != http.StatusOK {
				require.Empty(t, s.aliases, "хранилище не должно вызываться")
			} else {
				require.Equal(t, []string{alias}, s.aliases, "регистр и вид кода сохраняются как есть")
			}
		})
	}
}

// FR-25-27, NFR-08: адрес проверяется до обращения к хранилищу.
func TestSaveURLRules(t *testing.T) {
	long := "https://example.org/" + strings.Repeat("a", 2100)
	for name, u := range map[string]string{
		"ftp":             "ftp://example.org/file",
		"javascript":      "javascript:alert(1)",
		"логин и пароль":  "https://user:pass@example.org",
		"без хоста":       "https://",
		"пробел внутри":   "https://exa mple.org",
		"слишком длинный": long,
		"относительный":   "/just/path",
	} {
		t.Run(name, func(t *testing.T) {
			s := &recSaver{}
			b, _ := json.Marshal(map[string]string{"url": u, "alias": "okcode"})
			rr, resp := do(s, string(b))
			require.Equal(t, http.StatusBadRequest, rr.Code)
			require.Equal(t, "Error", resp.Status)
			require.Empty(t, s.aliases)
		})
	}
}

// FR-27: пробелы по краям не считаются; сохраняется адрес без них, с «?» и «#» (FR-33).
func TestSaveTrimsAndKeepsQueryAndFragment(t *testing.T) {
	s := &recSaver{}
	rr, _ := do(s, `{"url":"  https://example.org/docs?id=17#intro  ","alias":"docs-1"}`)
	require.Equal(t, http.StatusOK, rr.Code)
	require.Equal(t, []string{"https://example.org/docs?id=17#intro"}, s.urls)
}

// FR-66: занятый свой код -> 409, без повторов и без подмены другим кодом.
func TestSaveCustomAliasConflict(t *testing.T) {
	s := &recSaver{results: []error{storage.ErrURLExists}}
	rr, resp := do(s, `{"url":"https://example.org","alias":"docs-2026"}`)
	require.Equal(t, http.StatusConflict, rr.Code)
	require.Equal(t, "alias already taken", resp.Error)
	require.Equal(t, []string{"docs-2026"}, s.aliases)
	require.Empty(t, resp.Alias)
}

func TestSaveCustomAliasIsUsedAsIs(t *testing.T) {
	s := &recSaver{}
	rr, resp := do(s, `{"url":"https://example.org","alias":"docs-2026"}`)
	require.Equal(t, http.StatusOK, rr.Code)
	require.Equal(t, "docs-2026", resp.Alias)
}

// FR-29: без своего кода система создаёт код из 7 латинских букв и цифр.
func TestSaveGeneratedAlias(t *testing.T) {
	s := &recSaver{}
	rr, resp := do(s, `{"url":"https://example.org"}`)
	require.Equal(t, http.StatusOK, rr.Code)
	require.Len(t, resp.Alias, 7)
	require.Regexp(t, `^[A-Za-z0-9]{7}$`, resp.Alias)
}

// FR-69: два занятых кода подряд — третья попытка успешна, в ответе именно последний код.
func TestSaveGeneratedAliasRetrySucceeds(t *testing.T) {
	s := &recSaver{results: []error{storage.ErrURLExists, storage.ErrURLExists}}
	rr, resp := do(s, `{"url":"https://example.org"}`)
	require.Equal(t, http.StatusOK, rr.Code)
	require.Len(t, s.aliases, 3)
	require.Equal(t, s.aliases[2], resp.Alias)
}

// FR-70-71: три занятых кода — ссылка не создана, в ответе нет alias и успеха.
func TestSaveGeneratedAliasRetryExhausted(t *testing.T) {
	s := &recSaver{results: []error{storage.ErrURLExists, storage.ErrURLExists, storage.ErrURLExists}}
	rr, resp := do(s, `{"url":"https://example.org"}`)
	require.Equal(t, http.StatusInternalServerError, rr.Code)
	require.Len(t, s.aliases, 3, "не более 3 попыток")
	require.Equal(t, "Error", resp.Status)
	require.Empty(t, resp.Alias)
}

// Другая ошибка хранилища не повторяется и не раскрывает подробностей (NFR-06).
func TestSaveStorageErrorNoRetryNoLeak(t *testing.T) {
	s := &recSaver{results: []error{errors.New("pq: connection to 10.0.0.5 refused")}}
	rr, _ := do(s, `{"url":"https://example.org"}`)
	require.Equal(t, http.StatusInternalServerError, rr.Code)
	require.Len(t, s.aliases, 1)
	require.NotContains(t, rr.Body.String(), "10.0.0.5")
}

// FR-31: два сокращения одного адреса — две отдельные ссылки с разными кодами.
func TestSaveSameURLTwiceGivesTwoCodes(t *testing.T) {
	s := &recSaver{}
	_, r1 := do(s, `{"url":"https://example.org"}`)
	_, r2 := do(s, `{"url":"https://example.org"}`)
	require.NotEqual(t, r1.Alias, r2.Alias)
}

func TestSaveBrokenJSON(t *testing.T) {
	s := &recSaver{}
	rr, resp := do(s, `{"url": `)
	require.Equal(t, http.StatusBadRequest, rr.Code)
	require.Equal(t, "error decode request", resp.Error)
	require.Empty(t, s.aliases)
}
