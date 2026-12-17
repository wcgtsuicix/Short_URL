package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"short_url/internal/lib/auth"
	"short_url/internal/storage"
)

type fakeStore struct {
	users    map[string]storage.User
	saveErr  error
	saveCall int
}

func newFake() *fakeStore { return &fakeStore{users: map[string]storage.User{}} }

func (f *fakeStore) GetUserByLogin(l string) (storage.User, error) {
	u, ok := f.users[strings.ToLower(l)]
	if !ok {
		return storage.User{}, storage.ErrUserNotFound
	}
	return u, nil
}

func (f *fakeStore) SaveUser(l, h string) (int64, error) {
	f.saveCall++
	if f.saveErr != nil {
		return 0, f.saveErr
	}
	f.users[strings.ToLower(l)] = storage.User{ID: 1, Login: l, PasswordHash: h, Role: "user"}
	return 1, nil
}

func (f *fakeStore) SetUserRole(l, r string) error {
	u, ok := f.users[strings.ToLower(l)]
	if !ok {
		return storage.ErrUserNotFound
	}
	u.Role = r
	f.users[strings.ToLower(l)] = u
	return nil
}

func (f *fakeStore) SetUserPassword(l, h string) error {
	u, ok := f.users[strings.ToLower(l)]
	if !ok {
		return storage.ErrUserNotFound
	}
	u.PasswordHash = h
	f.users[strings.ToLower(l)] = u
	return nil
}

func TestEnsureAdminCreatesNew(t *testing.T) {
	f := newFake()
	res, err := ensureAdmin(f, "root", "strong-password")
	require.NoError(t, err)
	require.Equal(t, resultCreated, res)

	u := f.users["root"]
	require.Equal(t, "admin", u.Role)
	require.NotEqual(t, "strong-password", u.PasswordHash)
	require.True(t, auth.CheckPassword(u.PasswordHash, "strong-password"))
}

func TestEnsureAdminPromotesExistingKeepsPassword(t *testing.T) {
	f := newFake()
	f.users["anna"] = storage.User{ID: 3, Login: "anna", PasswordHash: "old-hash", Role: "user"}

	res, err := ensureAdmin(f, "ANNA", "")
	require.NoError(t, err)
	require.Equal(t, resultPromoted, res)
	require.Equal(t, "admin", f.users["anna"].Role)
	require.Equal(t, "old-hash", f.users["anna"].PasswordHash)
	require.Zero(t, f.saveCall)
}

func TestEnsureAdminIdempotent(t *testing.T) {
	f := newFake()
	f.users["root"] = storage.User{Login: "root", Role: "admin"}
	res, err := ensureAdmin(f, "root", "")
	require.NoError(t, err)
	require.Equal(t, resultAlready, res)
}

func TestEnsureAdminRejectsWeakInput(t *testing.T) {
	f := newFake()
	_, err := ensureAdmin(f, "root", "short")
	require.Error(t, err)
	_, err = ensureAdmin(f, "a", "strong-password")
	require.Error(t, err)
	require.Zero(t, f.saveCall)
}

func TestEnsureAdminStorageError(t *testing.T) {
	f := newFake()
	f.saveErr = errors.New("db down")
	_, err := ensureAdmin(f, "root", "strong-password")
	require.Error(t, err)
}
