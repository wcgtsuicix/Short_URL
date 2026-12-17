// Package memory — хранилище в оперативной памяти с теми же правилами, что у PostgreSQL:
// логин без учёта регистра, занятый и удалённый код не выдаётся повторно (мягкое удаление),
// владелец и роли, постраничные списки, запоминание ключей идемпотентности.
//
// Используется в тестах и для проверок без базы данных; настоящий сервер работает с PostgreSQL.
package memory

import (
	"strings"
	"sync"
	"time"

	"short_url/internal/storage"
)

type link struct {
	alias   string
	url     string
	owner   int64
	deleted bool
	created time.Time
}

type keyID struct {
	owner int64
	key   string
}

// Store безопасен для одновременного использования.
type Store struct {
	mu    sync.Mutex
	users []storage.User // ID = номер в списке + 1
	links []*link        // в порядке создания
	keys  map[keyID]string
}

func New() *Store { return &Store{keys: map[keyID]string{}} }

func (s *Store) SaveUser(login, passwordHash string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.users {
		if strings.EqualFold(u.Login, login) {
			return 0, storage.ErrUserExists
		}
	}
	id := int64(len(s.users) + 1)
	s.users = append(s.users, storage.User{ID: id, Login: login, PasswordHash: passwordHash, Role: "user"})
	return id, nil
}

func (s *Store) GetUserByLogin(login string) (storage.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.users {
		if strings.EqualFold(u.Login, login) {
			return u, nil
		}
	}
	return storage.User{}, storage.ErrUserNotFound
}

// SetUserRole — то, что при подготовке стенда делает утилита cmd/admin.
func (s *Store) SetUserRole(login, role string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.users {
		if strings.EqualFold(s.users[i].Login, login) {
			s.users[i].Role = role
			return nil
		}
	}
	return storage.ErrUserNotFound
}

// find ищет код среди всех ссылок, в том числе удалённых. Вызывать под блокировкой.
func (s *Store) find(alias string) *link {
	for _, l := range s.links {
		if l.alias == alias {
			return l
		}
	}
	return nil
}

func (s *Store) add(urlToSave, alias string, ownerID int64) int64 {
	s.links = append(s.links, &link{alias: alias, url: urlToSave, owner: ownerID, created: time.Now()})
	return int64(len(s.links))
}

func (s *Store) SaveURL(urlToSave, alias string, ownerID int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.find(alias) != nil { // занят и у удалённой ссылки (FR-30)
		return 0, storage.ErrURLExists
	}
	return s.add(urlToSave, alias, ownerID), nil
}

// SaveURLWithKey создаёт ссылку и запоминает ключ идемпотентности. Если для пары
// (владелец, ключ) ссылка уже создана, возвращает её код и created=false.
func (s *Store) SaveURLWithKey(urlToSave, alias string, ownerID int64, key string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := keyID{owner: ownerID, key: key}
	if prev, ok := s.keys[id]; ok {
		return prev, false, nil
	}
	if s.find(alias) != nil {
		return "", false, storage.ErrURLExists
	}
	s.add(urlToSave, alias, ownerID)
	s.keys[id] = alias
	return alias, true, nil
}

func (s *Store) GetURL(alias string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l := s.find(alias); l != nil && !l.deleted {
		return l.url, nil
	}
	return "", storage.ErrURLNotFound
}

func (s *Store) DeleteURL(alias string, ownerID int64, isAdmin bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.find(alias)
	if l == nil || l.deleted {
		return storage.ErrURLNotFound
	}
	if l.owner != ownerID && !isAdmin {
		return storage.ErrForbidden
	}
	l.deleted = true
	return nil
}

// page отбирает неудалённые ссылки (новые первыми) и режет страницу по limit и offset, как SQL-запрос.
func (s *Store) page(match func(*link) bool, limit, offset int, withOwner bool) []storage.Link {
	var all []storage.Link
	for i := len(s.links) - 1; i >= 0; i-- {
		l := s.links[i]
		if l.deleted || !match(l) {
			continue
		}
		it := storage.Link{Alias: l.alias, URL: l.url, CreatedAt: l.created}
		if withOwner && l.owner >= 1 && int(l.owner) <= len(s.users) {
			it.OwnerLogin = s.users[l.owner-1].Login
		}
		all = append(all, it)
	}
	if offset < 0 || offset >= len(all) {
		return nil
	}
	end := offset + limit
	if end > len(all) {
		end = len(all)
	}
	return all[offset:end]
}

func (s *Store) ListLinksByOwner(ownerID int64, limit, offset int) ([]storage.Link, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.page(func(l *link) bool { return l.owner == ownerID }, limit, offset, false), nil
}

func (s *Store) ListAllLinks(limit, offset int) ([]storage.Link, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.page(func(*link) bool { return true }, limit, offset, true), nil
}
