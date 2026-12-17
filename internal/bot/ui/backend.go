package ui

import (
	"context"

	"short_url/internal/apiclient"
)

// Backend — всё, что бот просит у сервера (ЛР3, D.3: APIClient). В работе это
// *apiclient.Client, в тестах — заглушка. Ошибки возвращаются видами из пакета apiclient
// (ErrUnauthorized, ErrConflict, ErrTimeout и т. д.), бот выбирает по ним сообщение.
type Backend interface {
	Register(ctx context.Context, login, password string) error
	Login(ctx context.Context, login, password string) (apiclient.LoginResult, error)
	CreateLink(ctx context.Context, token, rawURL, alias string) (string, error)
	ListLinks(ctx context.Context, token string, page int, all bool) (apiclient.LinkPage, error)
	DeleteLink(ctx context.Context, token, alias string) error
}

// Клиент REST API должен подходить под Backend.
var _ Backend = (*apiclient.Client)(nil)
