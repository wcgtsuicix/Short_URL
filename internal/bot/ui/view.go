package ui

import (
	"errors"
	"fmt"
	"strings"

	"short_url/internal/validate"
)

const (
	PageSize    = 10  // FR-42
	MaxURLShown = 100 // FR-75: длинный адрес показывается как 97 символов и «...»
)

// View формирует все тексты и клавиатуры бота в одном месте (ЛР3, H.1).
// Тексты — простой текст. При отправке в Telegram с parse_mode=HTML
// пользовательские данные (логин, адрес, код) нужно пропускать через html.EscapeString.
type View struct{}

func btn(text, data string) Button { return Button{Text: text, Data: data} }
func urlBtn(text, u string) Button { return Button{Text: text, URL: u} }
func row(b ...Button) []Button     { return b }
func cancelKb() Keyboard           { return Keyboard{row(btn("Отмена", "cancel"))} }

// menuBtn — возврат на экран главного меню (callback «menu»).
func menuBtn() Button { return btn("В главное меню", "menu") }

// withNav гарантирует выход с любого экрана: «В главное меню» или «Отмена». Экраны, где уже есть
// «Отмена» (ввод, подтверждение удаления), «В главное меню» или само главное меню
// (в нём есть кнопка «Помощь»), не меняются.
func withNav(kb Keyboard) Keyboard {
	for _, r := range kb {
		for _, b := range r {
			switch b.Data {
			case "menu", "cancel", "no", "help":
				return kb
			}
		}
	}
	out := make(Keyboard, 0, len(kb)+1)
	out = append(out, kb...)
	return append(out, row(menuBtn()))
}

func autoCancelKb() Keyboard {
	return Keyboard{row(btn("Создать автоматически", "auto")), row(btn("Отмена", "cancel"))}
}

// Menu — меню по роли (FR-01, FR-17, FR-53, FR-54).
func (View) Menu(role Role) Keyboard {
	switch role {
	case RoleUser:
		return Keyboard{
			row(btn("Сократить ссылку", "shorten")),
			row(btn("Мои ссылки", "my")),
			row(btn("Помощь", "help"), btn("Выйти", "logout")),
		}
	case RoleAdmin:
		return Keyboard{
			row(btn("Сократить ссылку", "shorten")),
			row(btn("Мои ссылки", "my")),
			row(btn("Все ссылки", "all")),
			row(btn("Помощь", "help"), btn("Выйти", "logout")),
		}
	default:
		return Keyboard{
			row(btn("Войти", "login")),
			row(btn("Регистрация", "reg")),
			row(btn("Помощь", "help")),
		}
	}
}

// ---------- М1: старт и справка ----------

func (v View) Start(role Role, login string) Message {
	if role == RoleGuest {
		return Message{
			Text:     "Здравствуйте! Это Short URL - бот для коротких ссылок.\nЧтобы начать, войдите или зарегистрируйтесь.",
			Keyboard: v.Menu(role),
		}
	}
	return Message{Text: "Вы вошли как " + login + ". Выберите действие.", Keyboard: v.Menu(role)}
}

func (v View) Help(role Role) Message {
	lines := []string{"Short URL - сервис коротких ссылок: пришлите длинный адрес и получите короткий.", "", "Сейчас вам доступно:"}
	if role == RoleGuest {
		lines = append(lines,
			"• «Войти» — /login",
			"• «Регистрация» — /register",
			"• «Помощь» — /help")
	} else {
		lines = append(lines,
			"• «Сократить ссылку» — /shorten",
			"• «Мои ссылки» — /my")
		if role == RoleAdmin {
			lines = append(lines, "• «Все ссылки» — /admin_links")
		}
		lines = append(lines,
			"• «Выйти» — /logout",
			"• «Отмена» — /cancel, пока идёт ввод")
	}
	return Message{Text: strings.Join(lines, "\n"), Keyboard: v.Menu(role)}
}

func (v View) Unknown(role Role) Message {
	return Message{Text: "Не понял. Выберите действие кнопкой ниже или отправьте /help.", Keyboard: v.Menu(role)}
}

func (v View) Cancelled(role Role) Message {
	return Message{Text: "Действие отменено.", Keyboard: v.Menu(role)}
}

// FR-03: гость пытается воспользоваться функцией для вошедших.
func (View) NeedLogin() Message {
	return Message{Text: "Эта функция доступна после входа.", Keyboard: Keyboard{row(btn("Войти", "login"))}}
}

func (View) Forbidden() Message { return Message{Text: "Недостаточно прав."} }

// ---------- М2–М4: регистрация и вход ----------

func (View) AskLogin(register bool) Message {
	if register {
		return Message{Text: "Придумайте логин: 3-32 символа, латинские буквы, цифры и «_».", Keyboard: cancelKb()}
	}
	return Message{Text: "Введите логин.", Keyboard: cancelKb()}
}

func (View) AskPassword(register bool) Message {
	if register {
		return Message{
			Text: "Теперь придумайте пароль: от 8 до 128 символов.\n" +
				"Telegram не скрывает вводимый текст, поэтому придумайте отдельный пароль только для этого сервиса. " +
				"Я удалю ваше сообщение с паролем сразу после получения.",
			Keyboard: cancelKb(),
		}
	}
	return Message{Text: "Введите пароль. Я удалю ваше сообщение с паролем сразу после получения.", Keyboard: cancelKb()}
}

func (View) RegisterDone() Message {
	return Message{Text: "Регистрация завершена. Теперь войдите в аккаунт", Keyboard: Keyboard{row(btn("Войти", "login"))}}
}

func (v View) LoggedIn(login string, role Role) Message {
	return Message{Text: "Вы вошли как " + login + ".", Keyboard: v.Menu(role)}
}

func (View) AlreadyLoggedIn(login string) Message {
	return Message{Text: "Вы уже вошли как " + login + ".", Keyboard: Keyboard{row(btn("Выйти", "logout"))}}
}

func (View) BadLogin() Message {
	return Message{
		Text:     "Логин может содержать только латинские буквы, цифры и «_», от 3 до 32 символов. Отправьте логин ещё раз.",
		Keyboard: cancelKb(),
	}
}

func (View) LoginTaken(login string) Message {
	return Message{Text: "Логин " + login + " уже занят. Отправьте другой логин.", Keyboard: cancelKb()}
}

func (View) BadPassword() Message {
	return Message{Text: "Пароль должен быть от 8 до 128 символов. Отправьте пароль ещё раз.", Keyboard: cancelKb()}
}

// FR-18: одинаковое сообщение для неверного логина и неверного пароля.
func (View) InvalidCredentials() Message {
	return Message{Text: "Неверный логин или пароль.", Keyboard: Keyboard{row(btn("Войти", "login"))}}
}

func (v View) LoggedOut() Message {
	return Message{Text: "Вы вышли из аккаунта.", Keyboard: v.Menu(RoleGuest)}
}

func (View) SessionExpired() Message {
	return Message{Text: "Сеанс закончился. Войдите ещё раз.", Keyboard: Keyboard{row(btn("Войти", "login"))}}
}

// ---------- М5, М6, М11, М12: сокращение ссылки ----------

func (View) AskURL() Message {
	return Message{Text: "Отправьте ссылку, которую нужно сократить. Она должна начинаться с http:// или https://.", Keyboard: cancelKb()}
}

func (View) BadURL(err error) Message {
	var why string
	switch {
	case errors.Is(err, validate.ErrURLTooLong):
		why = "Адрес слишком длинный: не больше 2048 символов."
	case errors.Is(err, validate.ErrURLSpaces):
		why = "В адресе не должно быть пробелов и управляющих символов."
	case errors.Is(err, validate.ErrURLUserinfo):
		why = "В адресе не должно быть логина и пароля."
	default:
		why = "Это не похоже на ссылку. Адрес должен начинаться с http:// или https://."
	}
	return Message{Text: why + " Отправьте ссылку ещё раз.", Keyboard: cancelKb()}
}

func (View) AskAlias() Message {
	return Message{
		Text:     "Адрес принят. Отправьте свой короткий код: 3–32 символа, латинские буквы, цифры, «_» и «-». Или нажмите «Создать автоматически».",
		Keyboard: autoCancelKb(),
	}
}

func (View) BadAlias() Message {
	return Message{
		Text:     "Код может содержать только латинские буквы, цифры, «_» и «-», от 3 до 32 символов. Отправьте код ещё раз или нажмите «Создать автоматически».",
		Keyboard: autoCancelKb(),
	}
}

func (View) AliasTaken(alias string) Message {
	return Message{
		Text:     "Код " + alias + " уже занят. Отправьте другой код или нажмите «Создать автоматически».",
		Keyboard: autoCancelKb(),
	}
}

func (View) LinkCreated(it LinkItem) Message {
	return Message{
		Text: "Ссылка создана:\n" + it.ShortURL,
		Keyboard: Keyboard{
			row(urlBtn("Открыть", it.ShortURL)),
			row(btn("Мои ссылки", "my")),
		},
	}
}

// TooManyAttempts - сервер временно закрыл вход после серии неудачных попыток (ответ 429).
func (View) TooManyAttempts() Message {
	return Message{Text: "Слишком много неудачных попыток входа. Подождите несколько минут и попробуйте снова."}
}

// Сервер отклонил данные, которые бот уже проверил сам (например, правила на сервере изменились).
func (View) Rejected() Message {
	return Message{Text: "Сервер не принял данные. Проверьте ввод и начните действие заново."}
}

// FR-71
func (View) CreateFailed() Message {
	return Message{Text: "Не удалось создать ссылку. Попробуйте ещё раз."}
}

// FR-61, FR-62. op == "create" — сообщение про создание ссылки.
func (View) Timeout(op string) Message {
	if op == "create" {
		return Message{
			Text:     "Не получили ответ от сервиса. Возможно, ссылка не создана. Откройте «Мои ссылки» и проверьте, прежде чем пробовать снова.",
			Keyboard: Keyboard{row(btn("Мои ссылки", "my"))},
		}
	}
	return Message{Text: "Не получили ответ от сервиса. Действие могло не выполниться. Попробуйте позже."}
}

// FR-60
func (View) Unavailable(op string) Message {
	if op == "create" {
		return Message{Text: "Не удалось создать ссылку: сервис временно недоступен. Попробуйте позже."}
	}
	return Message{Text: "Действие не выполнено: сервис временно недоступен. Попробуйте позже."}
}

// ---------- М7, М8, М10: списки ----------

// TruncateURL — FR-75: не больше 100 символов (97 и «...»).
func TruncateURL(s string) string {
	r := []rune(s)
	if len(r) <= MaxURLShown {
		return s
	}
	return string(r[:MaxURLShown-3]) + "..."
}

// LinksPage — страница списка. all=true — список администратора (М10).
// hasNext — есть ли следующая страница: сервер сообщает только об этом, общее число
// страниц он не считает, поэтому в заголовке показан только номер страницы.
func (View) LinksPage(items []LinkItem, page int, hasNext, all bool) Message {
	title := "Мои ссылки"
	if all {
		title = "Все ссылки"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s, страница %d\n", title, page)

	var kb Keyboard
	for i, it := range items {
		n := (page-1)*PageSize + i + 1
		b.WriteString("\n")
		if all {
			fmt.Fprintf(&b, "%d. %s, владелец %s\n%s\nИсходная: %s\n", n, it.Alias, it.OwnerLogin, it.ShortURL, TruncateURL(it.OriginalURL))
			kb = append(kb, row(btn("Удалить "+it.Alias, "del:"+it.Alias)))
		} else {
			fmt.Fprintf(&b, "%d. %s\n%s\nИсходная: %s\nСоздана %s\n",
				n, it.Alias, it.ShortURL, TruncateURL(it.OriginalURL), it.CreatedAt.Format("02.01.2006"))
			kb = append(kb, row(urlBtn("Открыть "+it.Alias, it.ShortURL), btn("Удалить "+it.Alias, "del:"+it.Alias)))
		}
	}

	// FR-43: «Назад» и «Далее» — только если есть соответствующая страница.
	var nav []Button
	if page > 1 {
		nav = append(nav, btn("Назад", "prev"))
	}
	if hasNext {
		nav = append(nav, btn("Далее", "next"))
	}
	if len(nav) > 0 {
		kb = append(kb, nav)
	}
	kb = append(kb, row(menuBtn()))
	return Message{Text: strings.TrimRight(b.String(), "\n"), Keyboard: kb}
}

// FR-45
func (View) EmptyList() Message {
	return Message{
		Text:     "У вас пока нет ссылок.",
		Keyboard: Keyboard{row(btn("Сократить ссылку", "shorten")), row(menuBtn())},
	}
}

func (View) EmptyAll() Message {
	return Message{Text: "Ссылок пока нет.", Keyboard: Keyboard{row(menuBtn())}}
}

// ---------- М9: удаление ----------

// owner — логин владельца; передаётся только администратору (FR-57).
func (View) ConfirmDelete(alias, owner string) Message {
	who := ""
	if owner != "" {
		who = " пользователя " + owner
	}
	return Message{
		Text:     fmt.Sprintf("Удалить ссылку %s%s? Она перестанет открываться. Действие нельзя отменить.", alias, who),
		Keyboard: Keyboard{row(btn("Да, удалить", "yes:"+alias), btn("Отмена", "no"))},
	}
}

// afterDeleteKb — что предложить после удаления: вернуться к тому списку, из которого
// удаляли («Все ссылки» у администратора или «Мои ссылки»), либо в главное меню.
func afterDeleteKb(all bool) Keyboard {
	if all {
		return Keyboard{row(btn("Все ссылки", "all"), menuBtn())}
	}
	return Keyboard{row(btn("Мои ссылки", "my"), menuBtn())}
}

// all — удаляли из списка «Все ссылки» (true) или из «Мои ссылки» (false).
func (View) Deleted(alias string, all bool) Message {
	return Message{Text: "Ссылка " + alias + " удалена.", Keyboard: afterDeleteKb(all)}
}

func (View) DeleteCancelled(alias string, all bool) Message {
	return Message{Text: "Удаление отменено. Ссылка " + alias + " осталась.", Keyboard: afterDeleteKb(all)}
}

func (View) AlreadyGone(alias string, all bool) Message {
	return Message{Text: "Ссылки " + alias + " уже нет.", Keyboard: afterDeleteKb(all)}
}

// DeleteForbidden — отказ сервера (403) при удалении чужой ссылки.
func (View) DeleteForbidden(all bool) Message {
	return Message{Text: "Недостаточно прав.", Keyboard: afterDeleteKb(all)}
}
