// Команда tgbot — Telegram-бот Short URL.
//
// Бот — клиент REST API: все кнопки и команды превращаются в запросы к серверу
// (cmd/short_url), а пользователи, ссылки и проверка прав находятся на сервере.
// Состояние бота — только сеансы (токен входа на чат), они хранятся в памяти
// и после перезапуска бота нужно войти заново.
//
//	export BOT_TOKEN='токен от @BotFather'
//	go run ./cmd/tgbot
//
// Переменные окружения:
//
//	BOT_TOKEN    — токен бота (обязательно; в код и в git его не кладём)
//	API_URL      — адрес сервера REST API (по умолчанию http://localhost:8080)
//	BASE_URL     — из него строятся короткие адреса {BASE_URL}/r/<код> (по умолчанию равен API_URL)
//	API_TIMEOUT  — сколько ждать ответа сервера, например 5s (по умолчанию 5s, FR-61)
//	DEMO_TOOLS   — «1» включает скрытые команды /fail и /reset для скриншотов экранов ошибок
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"short_url/internal/apiclient"
	"short_url/internal/bot/telegram"
	"short_url/internal/bot/ui"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "ошибка:", err)
		os.Exit(1)
	}
}

func run() error {
	token := os.Getenv("BOT_TOKEN")
	if token == "" {
		return errors.New("не задан BOT_TOKEN: export BOT_TOKEN='токен от @BotFather'")
	}
	apiURL := os.Getenv("API_URL")
	if apiURL == "" {
		apiURL = "http://localhost:8080"
	}
	base := os.Getenv("BASE_URL")
	if base == "" {
		base = apiURL
	}
	timeout := ui.DefaultTimeout
	if v := os.Getenv("API_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return fmt.Errorf("API_TIMEOUT=%q: нужна длительность вроде 5s", v)
		}
		timeout = d
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	log := slog.Default()
	log.Info("бот работает с сервером", "api_url", apiURL, "base_url", base, "api_timeout", timeout.String())

	engine := ui.NewBot(apiclient.New(apiURL, timeout), base, timeout)
	bot := telegram.New(token, engine, os.Getenv("DEMO_TOOLS") == "1", log)
	return bot.Run(ctx)
}
