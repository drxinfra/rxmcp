package main

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/drxinfra/rxmcp/internal/usage"
)

func setVersion(t *testing.T, v string) {
	old := version
	version = v
	t.Cleanup(func() { version = old })
}

// Новая установка молчит, обновление с версии до 0.21 получает рассказ о новом.
func TestOpenUsage(t *testing.T) {
	setVersion(t, "v0.21.0")
	fresh := t.TempDir()
	if v := openUsage(fresh).Snapshot().Version; v != "v0.21.0" {
		t.Errorf("новая установка: %q", v)
	}
	old := t.TempDir()
	os.WriteFile(filepath.Join(old, "update-check.json"), []byte(`{"checked":"2026-12-01T00:00:00Z","latest":"v0.20.0"}`), 0o600)
	if v := openUsage(old).Snapshot().Version; v != "v0.20.0" {
		t.Errorf("обновление: %q", v)
	}
	setVersion(t, "v0.22.0")
	if v := openUsage(fresh).Snapshot().Version; v != "v0.21.0" {
		t.Errorf("отметку снимает сообщение, а не запуск: %q", v)
	}
	setVersion(t, "dev")
	dev := t.TempDir()
	openUsage(dev)
	if _, err := os.Stat(filepath.Join(dev, "usage.json")); err == nil {
		t.Error("сборка из исходников не должна ставить отметку")
	}
}

func TestNewsFromRepo(t *testing.T) {
	if n := news("v0.20.0", "v0.21.0"); !strings.HasPrefix(n, "Список изменений") {
		t.Errorf("%q", n)
	}
	for _, a := range [][]string{nil, {"all"}, {"0.18"}, {"v0.18.1"}, {"--since", "0.19.0"}, {"--since", "99.0.0"}} {
		if err := changelogCmd(a); err != nil {
			t.Errorf("%v: %v", a, err)
		}
	}
	for _, a := range [][]string{{"7.7"}, {"--since", "x"}, {"--since"}, {"a", "b"}} {
		if changelogCmd(a) == nil {
			t.Errorf("%v: нужна ошибка", a)
		}
	}
}

func TestStatsTable(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	d := usage.Data{Days: map[string]map[string]usage.Count{
		"2026-12-28": {"rx_ticket": {Calls: 3, Errors: 1}},
		"2026-12-27": {"rx_ticket": {Calls: 1}, "rx_my_assignments": {Calls: 9}},
		"2026-10-01": {"rx_board": {Calls: 100}},
	}}
	want := "rx_my_assignments       9\nrx_ticket               4   ошибок 1 (25 %)\nвсего                  13   ошибок 1 (8 %)\nдней с вызовами: 2"
	if got := statsTable(d, now); got != want {
		t.Errorf("получили:\n%s\nнужно:\n%s", got, want)
	}
	if statsTable(usage.Data{}, now) != "" {
		t.Error("без вызовов таблицы нет")
	}
}

func TestFeedbackLinks(t *testing.T) {
	setVersion(t, "v0.21.0")
	env := feedbackEnv(usage.Data{Clients: map[string]string{"cursor": "2026-12-28", "claude-ai": "2026-12-28"}})
	if !strings.HasPrefix(env, "rxmcp v0.21.0, ") || !strings.HasSuffix(env, "ИИ-клиент: claude-ai, cursor") {
		t.Errorf("%q", env)
	}
	f := feedback{Usage: "задания & сроки", Env: env, Stats: "rx_ticket 4"}
	u, err := url.Parse(f.formURL())
	if err != nil || u.Query().Get("usage") != f.Usage || u.Query().Get("client") != env || u.Query().Get("stats") != f.Stats || u.Query().Has("missing") {
		t.Errorf("%v %v", u, err)
	}
	m := f.mailURL()
	if !strings.HasPrefix(m, "mailto:support@drxinfra.ru?") || strings.Contains(m, "+") {
		t.Errorf("%s", m)
	}
	f.Stats = ""
	if strings.Contains(f.text(), "stats") {
		t.Error("счётчики без спроса")
	}
}
