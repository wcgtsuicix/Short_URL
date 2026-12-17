package ui

import (
	"context"
	"sync"

	"short_url/internal/apiclient"
)

// FailMode — какой сбой имитировать при следующем обращении к серверу. Нужен только
// для скриншотов экранов ошибок М6 и М12 (скрытая команда /fail при DEMO_TOOLS=1);
// без команды /fail обёртка ничего не меняет.
type FailMode string

const (
	FailNone        FailMode = ""
	FailTimeout     FailMode = "timeout"     // М6: сервер не ответил вовремя
	FailUnavailable FailMode = "unavailable" // М6: сервис или база недоступны
	FailExpired     FailMode = "expired"     // М6: сеанс закончился
	FailCodegen     FailMode = "codegen"     // М12: за 3 попытки не нашёлся свободный код
)

// FaultBackend пропускает все вызовы к настоящему Backend, пока не назначен сбой.
type FaultBackend struct {
	next Backend
	mu   sync.Mutex
	mode FailMode
}

func newFaultBackend(next Backend) *FaultBackend { return &FaultBackend{next: next} }

// set назначает сбой на следующее подходящее обращение; неизвестный режим снимает сбой.
func (f *FaultBackend) set(mode string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch FailMode(mode) {
	case FailTimeout, FailUnavailable, FailExpired, FailCodegen:
		f.mode = FailMode(mode)
	default:
		f.mode = FailNone
	}
}

// take возвращает ошибку, если на это обращение назначен сбой, и снимает его.
// authed — действие требует входа (сбой expired к входу и регистрации не относится);
// autoAlias — код выбирает сервер (сбой codegen относится только к такому созданию).
func (f *FaultBackend) take(authed, autoAlias bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case f.mode == FailTimeout:
		f.mode = FailNone
		return apiclient.ErrTimeout
	case f.mode == FailUnavailable:
		f.mode = FailNone
		return apiclient.ErrUnavailable
	case f.mode == FailExpired && authed:
		f.mode = FailNone
		return apiclient.ErrUnauthorized
	case f.mode == FailCodegen && autoAlias:
		f.mode = FailNone
		return apiclient.ErrAliasGeneration
	}
	return nil
}

func (f *FaultBackend) Register(ctx context.Context, login, password string) error {
	if err := f.take(false, false); err != nil {
		return err
	}
	return f.next.Register(ctx, login, password)
}

func (f *FaultBackend) Login(ctx context.Context, login, password string) (apiclient.LoginResult, error) {
	if err := f.take(false, false); err != nil {
		return apiclient.LoginResult{}, err
	}
	return f.next.Login(ctx, login, password)
}

func (f *FaultBackend) CreateLink(ctx context.Context, token, rawURL, alias string) (string, error) {
	if err := f.take(true, alias == ""); err != nil {
		return "", err
	}
	return f.next.CreateLink(ctx, token, rawURL, alias)
}

func (f *FaultBackend) ListLinks(ctx context.Context, token string, page int, all bool) (apiclient.LinkPage, error) {
	if err := f.take(true, false); err != nil {
		return apiclient.LinkPage{}, err
	}
	return f.next.ListLinks(ctx, token, page, all)
}

func (f *FaultBackend) DeleteLink(ctx context.Context, token, alias string) error {
	if err := f.take(true, false); err != nil {
		return err
	}
	return f.next.DeleteLink(ctx, token, alias)
}
