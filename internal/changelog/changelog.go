// Package changelog разбирает CHANGELOG.md. Файл один на всё: его печатает `rxmcp changelog`,
// по нему помощник говорит, что изменилось после обновления, из него берутся описание
// выпуска на GitHub и файл security.txt на зеркале.
package changelog

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/drxinfra/rxmcp/internal/update"
)

// Entry запись об одном выпуске.
type Entry struct {
	Version  string // v0.21.0
	Date     string // 28.12.2026
	Security bool   // выпуск закрывает уязвимость
	Summary  string // первая строка записи
	Body     string // остальное, markdown
}

// Log выпуски, новые сверху.
type Log []Entry

var heading = regexp.MustCompile(`^## (\d+\.\d+\.\d+) · (\d{2}\.\d{2}\.\d{4})( · безопасность)?$`)

// Parse разбирает файл. Заголовок не по форме — ошибка: иначе запись тихо пропала бы
// и из программы, и из описания выпуска.
func Parse(text string) (Log, error) {
	var out Log
	var body []string
	flush := func() {
		if len(out) == 0 {
			return
		}
		e := &out[len(out)-1]
		rest := strings.TrimSpace(strings.Join(body, "\n"))
		e.Summary, e.Body, _ = strings.Cut(rest, "\n")
		e.Summary, e.Body = strings.TrimSpace(e.Summary), strings.TrimSpace(e.Body)
		body = nil
	}
	for _, l := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if !strings.HasPrefix(l, "## ") {
			body = append(body, l)
			continue
		}
		m := heading.FindStringSubmatch(strings.TrimRight(l, " "))
		if m == nil {
			return nil, fmt.Errorf("CHANGELOG.md: заголовок %q; нужно «## 1.2.3 · ДД.ММ.ГГГГ» и по желанию « · безопасность»", l)
		}
		flush()
		body = nil
		out = append(out, Entry{Version: "v" + m[1], Date: m[2], Security: m[3] != ""})
	}
	flush()
	return out, nil
}

// Find записи по номеру: 0.18.1 ровно одна, 0.18 все выпуски 0.18.
func (l Log) Find(v string) Log {
	v = "v" + strings.TrimPrefix(strings.TrimSpace(v), "v")
	var out Log
	for _, e := range l {
		if e.Version == v || strings.HasPrefix(e.Version, v+".") {
			out = append(out, e)
		}
	}
	return out
}

// Between выпуски новее from и не новее to.
func (l Log) Between(from, to string) Log {
	var out Log
	for _, e := range l {
		if update.Newer(from, e.Version) && !update.Newer(to, e.Version) {
			out = append(out, e)
		}
	}
	return out
}

// LastSecurity последний выпуск, который закрывает уязвимость; пусто, если таких нет.
func (l Log) LastSecurity() string {
	for _, e := range l {
		if e.Security {
			return e.Version
		}
	}
	return ""
}

// Text запись для терминала.
func (e Entry) Text() string {
	s := e.Version + " · " + e.Date
	if e.Security {
		s += " · безопасность"
	}
	s += "\n" + e.Summary
	if e.Body != "" {
		s += "\n" + e.Body
	}
	return s
}

// Text записи через пустую строку.
func (l Log) Text() string {
	parts := make([]string, len(l))
	for i, e := range l {
		parts[i] = e.Text()
	}
	return strings.Join(parts, "\n\n")
}

// maxNews сколько выпусков называть в сообщении помощника: это строка в чате, а не статья.
const maxNews = 3

// News одна строка о том, что изменилось с from до to; пусто, если записей нет.
func (l Log) News(from, to string) string {
	b := l.Between(from, to)
	if len(b) == 0 {
		return ""
	}
	var parts []string
	for i, e := range b {
		if i == maxNews {
			parts = append(parts, fmt.Sprintf("И ещё выпусков: %d.", len(b)-maxNews))
			break
		}
		if len(b) == 1 {
			parts = append(parts, e.Summary)
		} else {
			parts = append(parts, strings.TrimPrefix(e.Version, "v")+": "+e.Summary)
		}
	}
	return strings.Join(parts, " ")
}
