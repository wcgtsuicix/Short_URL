// Package secure добавляет к каждому ответу защитные заголовки (проверка безопасности спринта 3).
package secure

import "net/http"

// Headers запрещает браузеру угадывать тип содержимого и встраивать ответы в чужие страницы,
// а при переходе по короткой ссылке не передаёт целевому сайту адрес, с которого пришли.
func Headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}
