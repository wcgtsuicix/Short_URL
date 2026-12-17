package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"short_url/internal/http-server/router"
	"short_url/internal/lib/auth"
	"short_url/internal/storage/memory"
)

func ms(n int) time.Duration { return time.Duration(n) * time.Millisecond }

func TestPercentile(t *testing.T) {
	var durs []time.Duration
	for i := 1; i <= 100; i++ {
		durs = append(durs, ms(i))
	}
	cases := []struct {
		p    float64
		want time.Duration
	}{{50, ms(50)}, {95, ms(95)}, {99, ms(99)}, {100, ms(100)}, {0, ms(1)}}
	for _, tc := range cases {
		if got := percentile(durs, tc.p); got != tc.want {
			t.Errorf("p%v = %v, ожидали %v", tc.p, got, tc.want)
		}
	}
	if percentile(nil, 95) != 0 {
		t.Error("для пустой выборки процентиль 0")
	}
	if got := percentile([]time.Duration{ms(7)}, 95); got != ms(7) {
		t.Errorf("для одного значения процентиль равен ему: %v", got)
	}
}

func TestSummarizeAndMeets(t *testing.T) {
	var durs []time.Duration
	for i := 1; i <= 100; i++ {
		durs = append(durs, ms(i*10)) // 10 мс … 1000 мс
	}
	s := summarize(durs, 0)
	if s.count != 100 || s.min != ms(10) || s.max != ms(1000) || s.p95 != ms(950) {
		t.Errorf("статистика: %+v", s)
	}
	if !s.meets(time.Second) {
		t.Error("95 % не дольше 950 мс: норма 1 с выполнена")
	}
	if s.meets(900 * time.Millisecond) {
		t.Error("95-й перцентиль 950 мс превышает 900 мс")
	}
	if summarize(durs, 1).meets(time.Second) {
		t.Error("при ошибках норма не считается выполненной")
	}
	if summarize(nil, 0).meets(time.Second) {
		t.Error("без измерений норма не считается выполненной")
	}
}

func TestRunRejectsBadConfig(t *testing.T) {
	if _, err := run(context.Background(), io.Discard, config{base: "http://x", users: 0, links: 1, duration: time.Second}); err == nil {
		t.Error("users=0 должно отклоняться")
	}
}

// Инструмент работает с настоящими обработчиками сервера: короткий прогон на хранилище в памяти.
func TestRunAgainstRouter(t *testing.T) {
	tokens, err := auth.NewTokenManager(strings.Repeat("m", 40), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := httptest.NewServer(router.New(log, memory.New(), tokens, router.Options{}))
	t.Cleanup(srv.Close)

	var out bytes.Buffer
	pass, err := run(context.Background(), &out, config{base: srv.URL, users: 3, links: 30, duration: 500 * time.Millisecond})
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out.String())
	}
	report := out.String()
	for _, want := range []string{"Заполнение: создано 30 ссылок", "ИТОГО переходы", "ИТОГО остальные", "NFR-01, переходы"} {
		if !strings.Contains(report, want) {
			t.Errorf("в отчёте нет %q:\n%s", want, report)
		}
	}
	if !pass {
		t.Errorf("на локальном хранилище в памяти нормы NFR-01 должны выполняться:\n%s", report)
	}
}
