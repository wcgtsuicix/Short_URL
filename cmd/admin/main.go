// Утилита подготовки стенда: создаёт администратора или назначает роль существующему пользователю
// (NFR-07: через регистрацию эта роль не выдаётся).
//
//	CONFIG_PATH=./config/local.yaml DB_PASSWORD='...' JWT_SECRET='...' ADMIN_PASSWORD='...' go run ./cmd/admin -login admin
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"short_url/internal/config"
	"short_url/internal/lib/auth"
	"short_url/internal/storage"
	"short_url/internal/storage/postgresql"
	"short_url/internal/validate"
)

type userStore interface {
	GetUserByLogin(login string) (storage.User, error)
	SaveUser(login, passwordHash string) (int64, error)
	SetUserRole(login, role string) error
	SetUserPassword(login, passwordHash string) error
}

const (
	resultCreated  = "created"
	resultPromoted = "promoted"
	resultAlready  = "already"
)

// ensureAdmin: если логин есть — делает его админом (пароль не трогает);
// если нет — создаёт пользователя с этим паролем и делает админом.
func ensureAdmin(st userStore, login, password string) (string, error) {
	u, err := st.GetUserByLogin(login)
	switch {
	case err == nil:
		if u.Role == string(auth.RoleAdmin) {
			return resultAlready, nil
		}
		if err := st.SetUserRole(login, string(auth.RoleAdmin)); err != nil {
			return "", err
		}
		return resultPromoted, nil
	case !errors.Is(err, storage.ErrUserNotFound):
		return "", err
	}

	if err := validate.Login(login); err != nil {
		return "", err
	}
	if err := validate.Password(password); err != nil {
		return "", err
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return "", err
	}
	if _, err := st.SaveUser(login, hash); err != nil {
		return "", err
	}
	if err := st.SetUserRole(login, string(auth.RoleAdmin)); err != nil {
		return "", err
	}
	return resultCreated, nil
}

// resetPassword меняет пароль существующего пользователя; роль и ссылки не затрагиваются.
func resetPassword(st userStore, login, password string) error {
	if _, err := st.GetUserByLogin(login); err != nil {
		return err
	}
	if err := validate.Password(password); err != nil {
		return err
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	return st.SetUserPassword(login, hash)
}

func main() {
	login := flag.String("login", "", "логин администратора")
	password := flag.String("password", "", "пароль (лучше передать через ADMIN_PASSWORD, чтобы не попал в историю команд)")
	reset := flag.Bool("reset-password", false, "сменить пароль существующего пользователя")
	flag.Parse()

	if *password == "" {
		*password = os.Getenv("ADMIN_PASSWORD")
	}
	if *login == "" {
		fmt.Fprintln(os.Stderr, "укажите -login")
		os.Exit(2)
	}

	cfg := config.MustLoad()
	st, err := postgresql.New(cfg.Storage.DSN())
	if err != nil {
		fmt.Fprintln(os.Stderr, "не удалось подключиться к базе:", err)
		os.Exit(1)
	}

	if *reset {
		if err := resetPassword(st, *login, *password); err != nil {
			fmt.Fprintln(os.Stderr, "ошибка:", err)
			os.Exit(1)
		}
		fmt.Printf("пароль пользователя %q изменён\n", *login)
		return
	}

	res, err := ensureAdmin(st, *login, *password)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ошибка:", err)
		os.Exit(1)
	}
	switch res {
	case resultCreated:
		fmt.Printf("администратор %q создан\n", *login)
	case resultPromoted:
		fmt.Printf("пользователь %q назначен администратором (пароль не менялся)\n", *login)
	default:
		fmt.Printf("пользователь %q уже администратор\n", *login)
	}
}
