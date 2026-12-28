package changelog

import (
	"os"
	"strings"
	"testing"

	"github.com/drxinfra/rxmcp/internal/update"
)

// Файл в репозитории разбирается, выпуски идут от нового к старому, у каждого есть первая строка.
func TestRepoChangelog(t *testing.T) {
	b, err := os.ReadFile("../../CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	log, err := Parse(string(b))
	if err != nil {
		t.Fatal(err)
	}
	if len(log) < 30 {
		t.Fatalf("выпусков %d", len(log))
	}
	for i, e := range log {
		if e.Summary == "" || strings.HasPrefix(e.Summary, "-") || len([]rune(e.Summary)) > 120 {
			t.Errorf("%s: первая строка должна быть короткой фразой: %q", e.Version, e.Summary)
		}
		if i > 0 && !update.Newer(e.Version, log[i-1].Version) {
			t.Errorf("%s стоит после %s", e.Version, log[i-1].Version)
		}
	}
	if log.LastSecurity() == "" {
		t.Error("нет выпусков с пометкой «безопасность»")
	}
}

const sample = `# Что нового

## 0.3.0 · 03.01.2026

Третий.

- раз
- два

## 0.2.1 · 02.01.2026 · безопасность

Заплатка.

## 0.2.0 · 01.01.2026

Второй.

## 0.1.0 · 01.12.2025

Первый.
`

func TestFindBetweenNews(t *testing.T) {
	log, err := Parse(sample)
	if err != nil || len(log) != 4 {
		t.Fatalf("%d %v", len(log), err)
	}
	if e := log[0]; e.Version != "v0.3.0" || e.Date != "03.01.2026" || e.Summary != "Третий." || e.Body != "- раз\n- два" || e.Security {
		t.Errorf("%+v", e)
	}
	if !log[1].Security || log.LastSecurity() != "v0.2.1" {
		t.Errorf("безопасность: %+v", log[1])
	}
	for q, want := range map[string]int{"0.2": 2, "v0.2.1": 1, "0.2.1": 1, "0": 4, "9": 0, "0.20": 0} {
		if got := len(log.Find(q)); got != want {
			t.Errorf("Find(%s) = %d, нужно %d", q, got, want)
		}
	}
	for _, c := range []struct{ from, to, want string }{
		{"v0.2.1", "v0.3.0", "Третий."},
		{"v0.2.0", "v0.3.0", "0.3.0: Третий. 0.2.1: Заплатка."},
		{"v0.0.1", "v0.3.0", "0.3.0: Третий. 0.2.1: Заплатка. 0.2.0: Второй. И ещё выпусков: 1."},
		{"v0.3.0", "v0.3.0", ""},
		{"v0.3.0", "v0.2.0", ""},
		{"dev", "v0.3.0", ""},
	} {
		if got := log.News(c.from, c.to); got != c.want {
			t.Errorf("News(%s, %s) = %q, нужно %q", c.from, c.to, got, c.want)
		}
	}
}

func TestBadHeading(t *testing.T) {
	for _, h := range []string{"## 0.3 · 01.01.2026", "## 0.3.0 - 01.01.2026", "## 0.3.0 · 01.01.2026 · важно"} {
		if _, err := Parse(h + "\n\nТекст.\n"); err == nil {
			t.Errorf("%q должен быть ошибкой", h)
		}
	}
}
