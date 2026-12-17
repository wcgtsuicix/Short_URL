package save_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"short_url/internal/http-server/handlers/url/save"
	"short_url/internal/lib/auth"
	"short_url/internal/lib/logger/handlers/slogdiscard"
	"short_url/internal/storage"
)

// Тесты воспроизводят дефекты DEF-01, DEF-02, DEF-03, DEF-07, DEF-08 (см. раздел 5.6 документа).
// Они проверяют поведение, которого требуют SRS/ЛР3, поэтому на текущем MVP падают.
// Запуск: go test -tags defects ./internal/http-server/handlers/url/save/

// saverStub — заглушка хранилища (URLSaver). Первые failFirst вызовов отвечают «код занят».
type saverStub struct {
	calls     int
	err       error
	failFirst int
}

func (s *saverStub) SaveURL(urlToSave, alias string, ownerID int64) (int64, error) {
	s.calls++
	if s.calls <= s.failFirst {
		return 0, storage.ErrURLExists
	}
	return 1, s.err
}

func postSave(stub *saverStub, body string) *httptest.ResponseRecorder {
	h := save.New(slogdiscard.NewDiscardLog(), stub)
	req := httptest.NewRequest(http.MethodPost, "/save", bytes.NewReader([]byte(body)))
	req = req.WithContext(auth.WithClaims(req.Context(), auth.Claims{UserID: 1, Login: "tester", Role: auth.RoleUser}))
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func jsonBody(t *testing.T, url, alias string) string {
	t.Helper()
	b, err := json.Marshal(map[string]string{"url": url, "alias": alias})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// DEF-01: FR-64 — сервер обязан проверять формат своего кода.
func TestDefectSaveRejectsBadAlias(t *testing.T) {
	for _, alias := range []string{"ab", "my code", strings.Repeat("a", 33), "код123"} {
		stub := &saverStub{}
		rr := postSave(stub, jsonBody(t, "https://example.org", alias))
		if stub.calls != 0 || rr.Code < 400 {
			t.Errorf("код %q принят: вызовов хранилища %d, HTTP %d", alias, stub.calls, rr.Code)
		}
	}
}

// DEF-02: FR-25-27, NFR-08 — только http/https, без логина и пароля, не длиннее 2048 символов.
func TestDefectSaveRejectsUnsafeURLs(t *testing.T) {
	for _, u := range []string{
		"ftp://example.org/file",
		"javascript:alert(1)",
		"https://user:pass@example.org",
		"https://example.org/" + strings.Repeat("a", 2100),
	} {
		stub := &saverStub{}
		rr := postSave(stub, jsonBody(t, u, "okcode"))
		if stub.calls != 0 || rr.Code < 400 {
			t.Errorf("адрес %.40q принят: вызовов хранилища %d, HTTP %d", u, stub.calls, rr.Code)
		}
	}
}

// DEF-03, DEF-07: FR-66 — занятый код даёт 409, а не 200 с текстом «url already exists».
func TestDefectSaveAliasConflictStatus(t *testing.T) {
	stub := &saverStub{err: storage.ErrURLExists}
	rr := postSave(stub, jsonBody(t, "https://example.org", "docs-2026"))
	if rr.Code != http.StatusConflict {
		t.Errorf("код ответа %d, ожидали 409", rr.Code)
	}
}

// DEF-03: ошибка запроса должна давать 4xx, а не 200.
func TestDefectSaveBrokenJSONStatus(t *testing.T) {
	rr := postSave(&saverStub{}, `{"url": `)
	if rr.Code != http.StatusBadRequest {
		t.Errorf("код ответа %d, ожидали 400", rr.Code)
	}
}

// DEF-08: FR-69-71 — при занятом коде от системы нужно повторять попытку, но не более 3 раз.
func TestDefectSaveRetriesGeneratedAlias(t *testing.T) {
	cases := []struct {
		name      string
		failFirst int
		wantCalls int
	}{
		{"два занятых кода, третья попытка успешна", 2, 3},
		{"три занятых кода подряд — остановиться", 3, 3},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			stub := &saverStub{failFirst: c.failFirst}
			postSave(stub, `{"url": "https://example.org"}`)
			if stub.calls != c.wantCalls {
				t.Errorf("обращений к хранилищу %d, ожидали %d", stub.calls, c.wantCalls)
			}
		})
	}
}
