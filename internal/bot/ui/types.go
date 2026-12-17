// Package ui — диалог и экраны Telegram-бота Short URL (ЛР3, раздел H).
//
// Пакет ничего не знает о Telegram и о базе данных. View формирует тексты и кнопки
// (Message), Bot ведёт диалог по состояниям и выполняет действия через интерфейс Backend
// (в работе это клиент REST API сервера, apiclient).
package ui

import "time"

type Role string

const (
	RoleGuest Role = "guest"
	RoleUser  Role = "user"
	RoleAdmin Role = "admin"
)

// Button — одна inline-кнопка. Ровно одно из полей Data / URL.
// Data — это callback_data (Telegram: не больше 64 байт, ЛР3 H.4).
type Button struct {
	Text string `json:"text"`
	Data string `json:"data,omitempty"`
	URL  string `json:"url,omitempty"`
}

// Keyboard — ряды кнопок под сообщением.
type Keyboard [][]Button

// Message — сообщение бота: текст и кнопки.
type Message struct {
	Text     string   `json:"text"`
	Keyboard Keyboard `json:"keyboard,omitempty"`
}

// LinkItem — ссылка в списке (поля соответствуют ответу GET /api/links).
type LinkItem struct {
	Alias       string
	ShortURL    string
	OriginalURL string
	CreatedAt   time.Time
	OwnerLogin  string // только в списке администратора
}
