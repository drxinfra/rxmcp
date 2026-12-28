// Package config читает настройки rxmcp из переменных окружения и флагов.
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/drxinfra/rxmcp/internal/auth"
	"github.com/drxinfra/rxmcp/internal/secret"

	// База часовых поясов внутри бинарника: в образе FROM scratch и на части Windows её нет,
	// и RXMCP_TZ молча не срабатывал — даты шли в UTC.
	_ "time/tzdata"
)

// Config описывает подключение к RX и режим работы сервера.
type Config struct {
	// URL сервиса интеграции, например https://rx.company.ru/Integration.
	// Хвост /odata добавляется автоматически.
	URL string
	// Способ передачи учётки: basic, header, bearer.
	Auth     string
	Login    string
	Password string
	Token    string
	Cookie   string
	// OIDC: провайдер и клиент.
	OIDCIssuer       string
	OIDCClientID     string
	OIDCClientSecret string
	OIDCScope        string
	OIDCFlow         string // code (по умолчанию) | device
	OIDCPort         int
	// Id пользователя RX, если его нельзя вычислить по логину (bearer).
	UserID int64
	// Разрешить инструменты записи.
	AllowWrite bool
	// Спрашивать у клиента подтверждение формой перед записью (elicitation).
	// RXMCP_CONFIRM=0 выключает: некоторые клиенты заявляют elicitation,
	// но форму не показывают и молча отвечают отказом.
	Confirm bool
	// Не проверять TLS-сертификат RX.
	InsecureTLS bool
	// Путь к корневому сертификату, если у RX свой УЦ.
	CAFile  string
	Timeout time.Duration
	// Размер списков по умолчанию и максимум.
	PageSize    int
	MaxPageSize int
	// Лимит текста документа в символах.
	MaxTextChars int
	// Часовой пояс для вывода дат (IANA), пусто = локальный.
	TimeZone string
	// HTTP-режим: адрес и общий секрет.
	HTTPAddr   string
	HTTPSecret string
	// HTTPAuth как HTTP-режим пускает клиентов: secret (общий секрет, по умолчанию)
	// или oidc (токен пользователя от провайдера, у каждого свои права в RX).
	HTTPAuth string
	// Провайдер, чьи токены принимаются в HTTP-режиме oidc (адрес realm у Keycloak),
	// ожидаемая аудитория (aud или azp), поле с логином RX и роль, без которой не пускать.
	HTTPOIDCIssuer   string
	HTTPOIDCAudience string
	HTTPUserClaim    string
	HTTPRequireRole  string
	// Адрес каталога справки, если она лежит не рядом с веб-клиентом.
	HelpURL string
	// Раз в сутки узнавать, не вышла ли новая версия rxmcp. RXMCP_UPDATE_CHECK=0 выключает.
	UpdateCheck bool
	// Считать вызовы инструментов для `rxmcp stats`. Счётчики не покидают компьютер. RXMCP_STATS=0 выключает.
	Stats bool
	// Один раз после десяти дней работы попросить отзыв. RXMCP_FEEDBACK=0 выключает.
	Feedback bool
	// Где хранить секреты: file (файлы 0600, по умолчанию) или keyring (связка ключей ОС).
	Secrets string
	// RXMCP_TOOLS: наборы инструментов через запятую, пусто = все. Разбирает server.ParseTools,
	// результат кладёт в ToolSet тот, кто создаёт сервер.
	Tools   string
	ToolSet map[string]bool
}

// HelpBase адрес каталога справки на стенде. По умолчанию справка лежит рядом с веб-клиентом:
// https://rx.company.ru/Client/WebHelp/ru-RU (стенд сам перенаправит, если каталог другой).
func (c *Config) HelpBase() string {
	if c.HelpURL != "" {
		return strings.TrimRight(c.HelpURL, "/")
	}
	u := c.URL
	if i := strings.Index(u, "://"); i >= 0 {
		if j := strings.IndexByte(u[i+3:], '/'); j >= 0 {
			u = u[:i+3+j]
		}
	}
	return u + "/Client/WebHelp/ru-RU"
}

// FromEnv собирает конфигурацию: окружение, а чего в нём нет — из файла профиля.
// Так один и тот же бинарь работает и когда всё передано через env (контейнер, CI),
// и когда в конфиге клиента указан только путь к нему.
func FromEnv() (*Config, error) {
	prof, err := LoadFile()
	if err != nil {
		return nil, err
	}
	get := func(k string) string {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
		return strings.TrimSpace(prof[k])
	}
	c := &Config{
		URL:              strings.TrimRight(get("RXMCP_URL"), "/"),
		Auth:             strings.ToLower(strings.TrimSpace(firstNonEmpty(get("RXMCP_AUTH"), "basic"))),
		Login:            get("RXMCP_LOGIN"),
		Password:         get("RXMCP_PASSWORD"),
		Token:            get("RXMCP_TOKEN"),
		Cookie:           get("RXMCP_COOKIE"),
		OIDCIssuer:       strings.TrimRight(get("RXMCP_OIDC_ISSUER"), "/"),
		OIDCClientID:     get("RXMCP_OIDC_CLIENT_ID"),
		OIDCClientSecret: get("RXMCP_OIDC_CLIENT_SECRET"),
		OIDCScope:        get("RXMCP_OIDC_SCOPE"),
		AllowWrite:       isTrue(get("RXMCP_ALLOW_WRITE")),
		Confirm:          !isFalse(get("RXMCP_CONFIRM")),
		InsecureTLS:      isTrue(get("RXMCP_INSECURE_TLS")),
		CAFile:           get("RXMCP_CA"),
		Timeout:          30 * time.Second,
		PageSize:         20,
		MaxPageSize:      100,
		MaxTextChars:     20000,
		TimeZone:         get("RXMCP_TZ"),
		HTTPAddr:         get("RXMCP_HTTP_ADDR"),
		HTTPSecret:       get("RXMCP_HTTP_SECRET"),
		HTTPAuth:         strings.ToLower(firstNonEmpty(get("RXMCP_HTTP_AUTH"), "secret")),
		HTTPOIDCIssuer:   strings.TrimRight(get("RXMCP_HTTP_OIDC_ISSUER"), "/"),
		HTTPOIDCAudience: get("RXMCP_HTTP_OIDC_AUDIENCE"),
		HTTPUserClaim:    firstNonEmpty(get("RXMCP_HTTP_USER_CLAIM"), "preferred_username"),
		HTTPRequireRole:  get("RXMCP_HTTP_REQUIRE_ROLE"),
		HelpURL:          get("RXMCP_HELP_URL"),
		UpdateCheck:      !isFalse(get("RXMCP_UPDATE_CHECK")),
		Stats:            !isFalse(get("RXMCP_STATS")),
		Feedback:         !isFalse(get("RXMCP_FEEDBACK")),
		Secrets:          secret.Normalize(get("RXMCP_SECRETS")),
		Tools:            get("RXMCP_TOOLS"),
	}
	if v := get("RXMCP_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return nil, fmt.Errorf("RXMCP_TIMEOUT: %w", err)
		}
		c.Timeout = d
	}
	if v := get("RXMCP_OIDC_PORT"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return nil, fmt.Errorf("RXMCP_OIDC_PORT: %w", err)
		}
		c.OIDCPort = n
	}
	if v := get("RXMCP_USER_ID"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("RXMCP_USER_ID: %w", err)
		}
		c.UserID = n
	}
	if v := get("RXMCP_MAX_TEXT"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1000 {
			return nil, errors.New("RXMCP_MAX_TEXT: число не меньше 1000")
		}
		c.MaxTextChars = n
	}
	return c, nil
}

// Validate проверяет, что подключение к RX задано полностью.
func (c *Config) Validate() error {
	if c.TimeZone != "" {
		if _, err := time.LoadLocation(c.TimeZone); err != nil {
			return fmt.Errorf("RXMCP_TZ=%q: неизвестный часовой пояс, пример Europe/Moscow", c.TimeZone)
		}
	}
	if c.Secrets != "" && c.Secrets != secret.File && c.Secrets != secret.Keyring {
		return fmt.Errorf("RXMCP_SECRETS=%q: допустимо file или keyring", c.Secrets)
	}
	if c.URL == "" {
		return errors.New("не задан адрес RX: выполните `rxmcp setup` или передайте RXMCP_URL (например https://rx.company.ru/Integration)")
	}
	if !strings.HasPrefix(c.URL, "http://") && !strings.HasPrefix(c.URL, "https://") {
		return errors.New("RXMCP_URL должен начинаться с http:// или https://")
	}
	switch c.Auth {
	case "basic", "header":
		if c.Login == "" || c.Password == "" {
			return errors.New("не заданы логин и пароль: выполните `rxmcp setup` или передайте RXMCP_LOGIN и RXMCP_PASSWORD")
		}
	case "bearer":
		if c.Token == "" {
			return errors.New("RXMCP_AUTH=bearer требует RXMCP_TOKEN")
		}
	case "cookie":
		if c.Cookie == "" && !c.HasStoredCookie() {
			return errors.New("нет куки: войдите в RX в браузере и выполните `rxmcp login --paste`, либо задайте RXMCP_COOKIE")
		}
	case "oidc":
		if c.OIDCIssuer == "" || c.OIDCClientID == "" {
			return errors.New("RXMCP_AUTH=oidc требует RXMCP_OIDC_ISSUER и RXMCP_OIDC_CLIENT_ID")
		}
	case "passthrough":
		// Своей учётки нет: в RX уходит токен пользователя из запроса.
		if c.HTTPAuth != "oidc" || c.HTTPAddr == "" {
			return errors.New("RXMCP_AUTH=passthrough работает только в HTTP-режиме с RXMCP_HTTP_AUTH=oidc и RXMCP_HTTP_ADDR")
		}
	default:
		return fmt.Errorf("RXMCP_AUTH=%q: допустимо basic, header, bearer, cookie, oidc, passthrough", c.Auth)
	}
	if (c.Auth == "cookie" || c.Auth == "oidc" || c.Auth == "bearer") && c.Login == "" && c.UserID == 0 {
		return fmt.Errorf("при RXMCP_AUTH=%s задайте RXMCP_LOGIN (логин в RX, чтобы найти пользователя) или RXMCP_USER_ID", c.Auth)
	}
	switch c.HTTPAuth {
	case "secret":
		if c.HTTPAddr != "" && c.HTTPSecret == "" {
			return errors.New("HTTP-режим требует RXMCP_HTTP_SECRET")
		}
	case "oidc":
		if c.HTTPOIDCIssuer == "" {
			return errors.New("RXMCP_HTTP_AUTH=oidc требует RXMCP_HTTP_OIDC_ISSUER (адрес realm провайдера)")
		}
		if c.Auth != "passthrough" {
			// Иначе все пользователи ходили бы в RX под одной учёткой сервера, и права
			// пользователя в RX ничего бы не значили.
			return errors.New("RXMCP_HTTP_AUTH=oidc требует RXMCP_AUTH=passthrough: в RX ходит токен пользователя")
		}
	default:
		return fmt.Errorf("RXMCP_HTTP_AUTH=%q: допустимо secret или oidc", c.HTTPAuth)
	}
	return nil
}

// HasStoredCookie сообщает, лежит ли кука в файле (её кладёт `rxmcp login`).
func (c *Config) HasStoredCookie() bool {
	_, err := auth.LoadCookie(c.URL)
	return err == nil
}

// ODataURL возвращает корень OData.
func (c *Config) ODataURL() string {
	u := c.URL
	if strings.HasSuffix(strings.ToLower(u), "/odata") {
		return u
	}
	return u + "/odata"
}

// Location возвращает часовой пояс для вывода дат.
func (c *Config) Location() *time.Location {
	if c.TimeZone != "" {
		if loc, err := time.LoadLocation(c.TimeZone); err == nil {
			return loc
		}
	}
	return time.Local
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func isFalse(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "0", "false", "no", "off", "нет":
		return true
	}
	return false
}

func isTrue(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on", "да":
		return true
	}
	return false
}
