package storage

import (
	"errors"
	"time"
)

var (
	ErrURLNotFound  = errors.New("url not found")
	ErrURLExists    = errors.New("url exists")
	ErrUserExists   = errors.New("user exists")
	ErrUserNotFound = errors.New("user not found")
	ErrForbidden    = errors.New("forbidden")
)

// User — учётная запись. Role: "user" или "admin".
type User struct {
	ID           int64
	Login        string
	PasswordHash string
	Role         string
}

// Link — строка списка ссылок. OwnerLogin заполняется только в списке администратора.
type Link struct {
	Alias      string
	URL        string
	CreatedAt  time.Time
	OwnerLogin string
}
