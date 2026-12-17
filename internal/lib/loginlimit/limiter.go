// Package loginlimit ограничивает число неудачных попыток входа (проверка безопасности спринта 3).
//
// Ключом служит логин без учёта регистра: все запросы идут от бота с одного адреса, поэтому
// ограничение по адресу ничего бы не дало. Неудачные попытки считаются и для несуществующих
// логинов, так что по самому факту блокировки нельзя узнать, есть ли такой логин (FR-18).
// Состояние хранится в памяти сервера и сбрасывается при его перезапуске.
package loginlimit

import (
	"strings"
	"sync"
	"time"
)

// Limiter — окно скользящих неудачных попыток: не более max за окно window.
// Когда лимит исчерпан, вход закрыт, пока самая старая попытка не выйдет из окна.
type Limiter struct {
	mu      sync.Mutex
	max     int
	window  time.Duration
	now     func() time.Time
	entries map[string][]time.Time
}

// New создаёт ограничитель. max <= 0 или window <= 0 — ограничения нет.
func New(max int, window time.Duration) *Limiter {
	return &Limiter{max: max, window: window, now: time.Now, entries: map[string][]time.Time{}}
}

func normalize(login string) string { return strings.ToLower(strings.TrimSpace(login)) }

// prune убирает попытки старше окна. Вызывать под блокировкой.
func (l *Limiter) prune(key string, now time.Time) []time.Time {
	fails := l.entries[key]
	cut := 0
	for cut < len(fails) && now.Sub(fails[cut]) >= l.window {
		cut++
	}
	fails = fails[cut:]
	if len(fails) == 0 {
		delete(l.entries, key)
		return nil
	}
	l.entries[key] = fails
	return fails
}

// Allow сообщает, можно ли сейчас пробовать войти под этим логином. Если нельзя,
// возвращает, через сколько попытка снова станет возможной.
func (l *Limiter) Allow(login string) (ok bool, retryAfter time.Duration) {
	if l == nil || l.max <= 0 || l.window <= 0 {
		return true, 0
	}
	key := normalize(login)
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	fails := l.prune(key, now)
	if len(fails) < l.max {
		return true, 0
	}
	return false, fails[0].Add(l.window).Sub(now)
}

// Fail записывает неудачную попытку.
func (l *Limiter) Fail(login string) {
	if l == nil || l.max <= 0 || l.window <= 0 {
		return
	}
	key := normalize(login)
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.entries[key] = append(l.prune(key, now), now)
	if len(l.entries) > 10000 { // чтобы память не росла от перебора случайных логинов
		for k := range l.entries {
			l.prune(k, now)
		}
	}
}

// Reset сбрасывает счётчик после успешного входа.
func (l *Limiter) Reset(login string) {
	if l == nil {
		return
	}
	key := normalize(login)
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}
