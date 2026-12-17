package ui

import (
	"testing"
	"time"
)

// DEF-10 (закрыт в спринте 2): кнопки меню «Сократить ссылку» и «Удалить <код>» должны
// проверять срок сеанса, как требуют FR-19 и FR-20: после окончания сеанса бот просит войти заново.
func TestExpiredSessionOnMenuButtons(t *testing.T) {
	for _, data := range []string{"shorten", "del:Kp92LmT"} {
		c, d := newChat()
		c.login("anna_k", "pa55word-long")
		d.sessions[1].ExpiresAt = time.Now().Add(-time.Minute)
		r := c.press(data)
		if msgText(r) != "Сеанс закончился. Войдите ещё раз." {
			t.Errorf("кнопка %q после окончания сеанса: ответ %q", data, msgText(r))
		}
	}
}
