// Package auth — роли, данные вошедшего человека и их передача через context.
package auth

import "context"

type Role string

const (
	RoleUser  Role = "user"
	RoleAdmin Role = "admin"
)

// Claims — то, что сервер узнаёт о человеке из токена (NFR-03).
type Claims struct {
	UserID int64
	Login  string
	Role   Role
}

func (c Claims) IsAdmin() bool { return c.Role == RoleAdmin }

type ctxKey struct{}

func WithClaims(ctx context.Context, c Claims) context.Context {
	return context.WithValue(ctx, ctxKey{}, c)
}

func FromContext(ctx context.Context) (Claims, bool) {
	c, ok := ctx.Value(ctxKey{}).(Claims)
	return c, ok
}
