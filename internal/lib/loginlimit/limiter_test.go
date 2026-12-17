package loginlimit

import (
	"testing"
	"time"
)

func newTest(max int, window time.Duration) (*Limiter, *time.Time) {
	l := New(max, window)
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return now }
	return l, &now
}

func TestLimiterBlocksAfterMaxFailures(t *testing.T) {
	l, _ := newTest(3, 10*time.Minute)
	for i := 0; i < 3; i++ {
		if ok, _ := l.Allow("anna_k"); !ok {
			t.Fatalf("попытка %d: вход закрыт раньше времени", i+1)
		}
		l.Fail("anna_k")
	}
	ok, retry := l.Allow("anna_k")
	if ok || retry <= 0 || retry > 10*time.Minute {
		t.Errorf("после 3 неудач: ok=%v, повтор через %v; ожидали отказ и срок не более 10 минут", ok, retry)
	}
}

func TestLimiterIgnoresCaseAndSpaces(t *testing.T) {
	l, _ := newTest(2, time.Minute)
	l.Fail("Anna_K")
	l.Fail("  ANNA_K ")
	if ok, _ := l.Allow("anna_k"); ok {
		t.Error("регистр и пробелы вокруг логина не должны обходить ограничение")
	}
}

func TestLimiterIsPerLogin(t *testing.T) {
	l, _ := newTest(2, time.Minute)
	l.Fail("anna_k")
	l.Fail("anna_k")
	if ok, _ := l.Allow("bob_2"); !ok {
		t.Error("блокировка одного логина не должна закрывать другой")
	}
}

func TestLimiterWindowExpires(t *testing.T) {
	l, now := newTest(2, 10*time.Minute)
	l.Fail("anna_k")
	*now = now.Add(5 * time.Minute)
	l.Fail("anna_k")
	if ok, retry := l.Allow("anna_k"); ok || retry != 5*time.Minute {
		t.Fatalf("ok=%v, повтор через %v; ожидали отказ и 5 минут (старая попытка выйдет из окна)", ok, retry)
	}
	*now = now.Add(5*time.Minute + time.Second)
	if ok, _ := l.Allow("anna_k"); !ok {
		t.Error("после выхода самой старой попытки из окна вход должен открыться")
	}
}

func TestLimiterResetOnSuccess(t *testing.T) {
	l, _ := newTest(2, time.Minute)
	l.Fail("anna_k")
	l.Reset("anna_k")
	l.Fail("anna_k")
	if ok, _ := l.Allow("anna_k"); !ok {
		t.Error("после успешного входа счётчик должен начинаться заново")
	}
}

func TestLimiterDisabled(t *testing.T) {
	var nilLimiter *Limiter
	nilLimiter.Fail("x")
	if ok, _ := nilLimiter.Allow("x"); !ok {
		t.Error("nil-ограничитель ничего не блокирует")
	}
	off := New(0, time.Minute)
	for i := 0; i < 100; i++ {
		off.Fail("x")
	}
	if ok, _ := off.Allow("x"); !ok {
		t.Error("при max=0 ограничения нет")
	}
}
