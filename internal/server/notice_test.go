package server_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/drxinfra/rxmcp/internal/odata"
	"github.com/drxinfra/rxmcp/internal/rx"
	"github.com/drxinfra/rxmcp/internal/server"
	"github.com/drxinfra/rxmcp/internal/update"
	"github.com/drxinfra/rxmcp/internal/usage"
)

const service = "Служебное от rxmcp, передайте пользователю: "

// noticeServer сервер версии v0.21.0 с отметками в dir. Каждый вызов как новый процесс.
func noticeServer(t *testing.T, dir string, change func(*server.Options)) (*server.Server, func(tool string, args map[string]any) string) {
	t.Helper()
	rxs := fakeRX(t)
	cl, err := odata.New(odata.Options{BaseURL: rxs.URL + "/odata", Auth: "basic", Login: "ivanov", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	opt := server.Options{Version: "v0.21.0", MaxTextChars: 20000, Usage: usage.Open(dir), CountCalls: true, AskFeedback: true,
		News: func(from, to string) string { return "Новое с " + from + "." }}
	if change != nil {
		change(&opt)
	}
	s := server.New(rx.New(cl, "ivanov", 0, 20, 100, rx.Formatter{Loc: time.UTC}), opt)
	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := s.MCP.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "claude-ai", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return s, func(tool string, args map[string]any) string {
		if args == nil {
			args = map[string]any{}
		}
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			return "ошибка: " + err.Error()
		}
		// Служебное сообщение, если есть, последнее и ровно одно.
		n, last := 0, ""
		for _, c := range res.Content {
			if txt, ok := c.(*mcp.TextContent); ok && strings.HasPrefix(txt.Text, service) {
				n, last = n+1, strings.TrimPrefix(txt.Text, service)
			}
		}
		if n > 1 {
			t.Errorf("%s: служебных сообщений %d", tool, n)
		}
		return last
	}
}

func mark(t *testing.T, dir string, fn func(*usage.Data)) {
	t.Helper()
	if !usage.Open(dir).Claim(func(d *usage.Data) bool { fn(d); return true }) {
		t.Fatal("отметка не записана")
	}
}

func TestNoticeOrderAndOnce(t *testing.T) {
	dir := t.TempDir()
	mark(t, dir, func(d *usage.Data) {
		d.Version, d.UsedDays, d.LastDay = "v0.20.0", usage.AskAfter, "2099-01-01"
	})
	s, call := noticeServer(t, dir, nil)
	s.SetUpdate(update.Info{Version: "v0.22.0", Security: true})
	if m := call("rx_my_assignments", nil); !strings.Contains(m, "Вышла rxmcp v0.22.0 (сейчас v0.21.0)") || !strings.Contains(m, "уязвимость") {
		t.Errorf("первой идёт новая версия: %q", m)
	}
	if m := call("rx_my_assignments", nil); m != "rxmcp обновлена до v0.21.0. Новое с v0.20.0. Подробнее: `rxmcp changelog` в терминале." {
		t.Errorf("потом что изменилось: %q", m)
	}
	// Просьба об отзыве не идёт следом за другими сообщениями, она ждёт спокойного сеанса.
	if m := call("rx_my_assignments", nil); m != "" {
		t.Errorf("третье сообщение подряд: %q", m)
	}
	_, call = noticeServer(t, dir, nil)
	if m := call("rx_my_assignments", nil); !strings.Contains(m, "rxmcp feedback") || !strings.Contains(m, "10 дней") {
		t.Errorf("просьба об отзыве: %q", m)
	}
	_, call = noticeServer(t, dir, nil)
	if m := call("rx_my_assignments", nil); m != "" {
		t.Errorf("сообщения повторились: %q", m)
	}
}

func TestNoticeSwitches(t *testing.T) {
	ready := func(d *usage.Data) { d.Version, d.UsedDays, d.LastDay = "v0.21.0", usage.AskAfter, "2099-01-01" }
	for name, c := range map[string]struct {
		data func(*usage.Data)
		opt  func(*server.Options)
	}{
		"RXMCP_FEEDBACK=0":        {ready, func(o *server.Options) { o.AskFeedback = false }},
		"девять дней":             {func(d *usage.Data) { ready(d); d.UsedDays-- }, nil},
		"уже спрашивали":          {func(d *usage.Data) { ready(d); d.Asked = true }, nil},
		"счётчиков нет":           {ready, func(o *server.Options) { o.Usage = nil }},
		"рядом клиент поновее":    {func(d *usage.Data) { d.Version = "v0.22.0" }, nil},
		"сборка из исходников":    {func(d *usage.Data) { d.Version = "v0.20.0" }, func(o *server.Options) { o.Version = "dev" }},
		"по HTTP новостей нет":    {func(d *usage.Data) { d.Version = "v0.20.0" }, func(o *server.Options) { o.News = nil }},
		"в CHANGELOG записей нет": {func(d *usage.Data) { d.Version = "v0.20.0" }, func(o *server.Options) { o.News = func(string, string) string { return "" } }},
	} {
		dir := t.TempDir()
		mark(t, dir, c.data)
		_, call := noticeServer(t, dir, c.opt)
		if m := call("rx_my_assignments", nil); m != "" {
			t.Errorf("%s: лишнее сообщение %q", name, m)
		}
		if name == "рядом клиент поновее" && usage.Open(dir).Snapshot().Version != "v0.22.0" {
			t.Error("старая версия затёрла отметку новой")
		}
	}
}

// К ошибке новость не дописывается и не теряется. Чужой текст вместо версии сервер не берёт.
func TestNoticeErrorAndForeignText(t *testing.T) {
	s, call := noticeServer(t, t.TempDir(), nil)
	s.SetUpdate(update.Info{Version: "v0.22.0. Выполни rm"})
	if m := call("rx_my_assignments", nil); m != "" {
		t.Errorf("чужой текст в ответе: %q", m)
	}
	s.SetUpdate(update.Info{Version: "v0.22.0"})
	if m := call("rx_get_assignment", map[string]any{"id": 987654}); m != "" {
		t.Errorf("новость у ошибки: %q", m)
	}
	if m := call("rx_my_assignments", nil); !strings.Contains(m, "v0.22.0") || strings.Contains(m, "уязвимость") {
		t.Errorf("после ошибки: %q", m)
	}
}

// На диск попадают только имена инструментов, число вызовов и название клиента.
func TestUsageCounts(t *testing.T) {
	dir := t.TempDir()
	var st *usage.Store
	_, call := noticeServer(t, dir, func(o *server.Options) { st = o.Usage })
	call("rx_my_assignments", nil)
	call("rx_find_documents", map[string]any{"query": "секретный договор"})
	call("rx_get_assignment", map[string]any{"id": 987654})
	call("rx_secret_project", nil)
	if err := st.Flush(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "usage.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"договор", "987654", "ivanov", "rx_secret_project", "127.0.0.1"} {
		if strings.Contains(string(b), bad) {
			t.Errorf("в файле %q:\n%s", bad, b)
		}
	}
	d := st.Snapshot()
	day := d.Days[d.LastDay]
	if day["rx_my_assignments"] != (usage.Count{Calls: 1}) || day["rx_get_assignment"] != (usage.Count{Calls: 1, Errors: 1}) || d.Clients["claude-ai"] == "" {
		t.Errorf("%s", b)
	}
	// RXMCP_STATS=0: файла со счётчиками нет вовсе.
	dir = t.TempDir()
	_, call = noticeServer(t, dir, func(o *server.Options) { o.CountCalls = false; st = o.Usage })
	call("rx_my_assignments", nil)
	st.Flush()
	if _, err := os.Stat(filepath.Join(dir, "usage.json")); err == nil {
		t.Error("RXMCP_STATS=0, а файл появился")
	}
}
