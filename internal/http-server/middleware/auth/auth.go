// Package auth — middleware проверки токена входа (NFR-03).
package auth

import (
	"net/http"
	"strings"

	"github.com/go-chi/render"

	rpce "short_url/internal/lib/api/response"
	libauth "short_url/internal/lib/auth"
)

type TokenParser interface {
	Parse(token string) (libauth.Claims, error)
}

// RequireAuth пропускает запрос только с действующим заголовком «Authorization: Bearer <токен>».
// Иначе 401 без подробностей (почему именно токен не подошёл, клиенту знать не нужно).
func RequireAuth(p TokenParser) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token, ok := bearerToken(r)
			if !ok {
				unauthorized(w, r)
				return
			}
			claims, err := p.Parse(token)
			if err != nil {
				unauthorized(w, r)
				return
			}
			next.ServeHTTP(w, r.WithContext(libauth.WithClaims(r.Context(), claims)))
		})
	}
}

func bearerToken(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if len(h) <= len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		return "", false
	}
	t := strings.TrimSpace(h[len(prefix):])
	return t, t != ""
}

func unauthorized(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	render.Status(r, http.StatusUnauthorized)
	render.JSON(w, r, rpce.Error("unauthorized"))
}
