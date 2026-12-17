package telegram

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"short_url/internal/bot/ui"
)

// FR-37: повторно доставленное обновление Telegram обрабатывается один раз (RecentUpdates, ЛР3 A.3).
func TestDuplicateTelegramUpdateIsHandledOnce(t *testing.T) {
	f := &fakeAPI{nextID: 100, failEdit: map[int]bool{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)

	b := New("123456:TEST", ui.NewBot(idleBackend{}, "http://localhost:8080", time.Second), false, nil)
	b.api = srv.URL
	ctx := context.Background()

	msg := func(updateID int64, msgID int, text string) update {
		m := &message{MessageID: msgID, Text: text}
		m.Chat.ID, m.Chat.Type = 1, "private"
		return update{UpdateID: updateID, Message: m}
	}

	b.handle(ctx, msg(500, 10, "/start"))
	if f.count("sendMessage") != 1 {
		t.Fatalf("после первого /start отправок %d, ожидали 1", f.count("sendMessage"))
	}
	b.handle(ctx, msg(500, 10, "/start")) // тот же update_id: повторная доставка
	if f.count("sendMessage") != 1 || f.count("editMessageText") != 0 {
		t.Errorf("повтор не должен показывать экран: отправок %d, правок %d", f.count("sendMessage"), f.count("editMessageText"))
	}
	b.handle(ctx, msg(501, 11, "/start")) // новое обновление обрабатывается
	if f.count("sendMessage") != 2 {
		t.Errorf("новое обновление: отправок %d, ожидали 2", f.count("sendMessage"))
	}
}
