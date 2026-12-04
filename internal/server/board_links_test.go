package server_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Снять исполнителя и тег с карточки: rx_update_ticket с remove_performers и remove_tags
// называет в подтверждении, что убирает, а в RX уходит SaveTicket со ссылками
// State = Deleted по Id записей в коллекции карточки (так их снимает ApplyTicketChanges).
func TestUpdateTicketRemovesLinks(t *testing.T) {
	var mu sync.Mutex
	performers := []any{map[string]any{"Id": float64(501), "Performer": map[string]any{"Id": 7, "Name": "Иванов Иван"}}}
	tags := []any{map[string]any{"Id": float64(601), "TicketTag": map[string]any{"Id": 1, "Name": "bug"}}}
	var saves []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "ivanov" || p != "secret" {
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/ITickets(5)"):
			mu.Lock()
			defer mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"Id": 5, "Name": "Карточка", "Uid": "AB-1", "BoardId": 9, "Status": "Active", "Performers": performers, "TicketsTags": tags})
		case strings.HasSuffix(r.URL.Path, "/IColumns"):
			json.NewEncoder(w).Encode(map[string]any{"value": []any{map[string]any{"Id": 11, "Name": "В работе", "Status": "Active",
				"Tickets": []any{map[string]any{"Id": 901, "Position": 0, "Ticket": map[string]any{"Id": 5}}}}}})
		case strings.HasSuffix(r.URL.Path, "/AgileBoards/SaveTicket"):
			var m map[string]any
			json.NewDecoder(r.Body).Decode(&m)
			tk := m["ticketReference"].(map[string]any)["Ticket"].(map[string]any)
			// Как платформа: State = Deleted снимает запись с этим Id.
			apply := func(items []any, changes any) []any {
				cs, _ := changes.([]any)
				for _, c := range cs {
					if c.(map[string]any)["State"] != "Deleted" {
						continue
					}
					var kept []any
					for _, it := range items {
						if it.(map[string]any)["Id"].(float64) != c.(map[string]any)["Id"].(float64) {
							kept = append(kept, it)
						}
					}
					items = kept
				}
				return items
			}
			mu.Lock()
			saves = append(saves, m)
			performers = apply(performers, tk["Performers"])
			tags = apply(tags, tk["TicketsTags"])
			mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"IsSuccessed": true, "TicketRef": map[string]any{"Id": 901, "Ticket": map[string]any{"Id": 5}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	args := map[string]any{"id": 5, "remove_performers": []any{"Иванов"}, "remove_tags": []any{"bug"}}
	const form = "Изменить карточку AB-1 «Карточка»: убрать исполнителей: Иванов, убрать теги: bug?"
	for _, proto := range protos {
		// Отказ: форма показана, в RX ничего не ушло.
		fc := &formClient{answer: &mcp.ElicitResult{Action: "decline"}}
		cs := dial(t, newWriteServer(t, writeServerOpts{RXURL: srv.URL + "/odata"}), proto, fc.options(), nil)
		res := mustCall(t, cs, "rx_update_ticket", args, nil, "")
		if res.NeedsInput() || res.IsError || resultText(res) != declinedText {
			t.Errorf("%s: отказ: %q (isError %v, форма %v)", proto, resultText(res), res.IsError, res.NeedsInput())
		}
		if got := fc.shown(); len(got) != 1 || got[0] != form {
			t.Errorf("%s: формы: %q", proto, got)
		}
		mu.Lock()
		n := len(saves)
		mu.Unlock()
		if n != 0 {
			t.Errorf("%s: после отказа в RX ушло сохранений: %d", proto, n)
		}
	}

	fc := &formClient{answer: &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirm": true}}}
	cs := dial(t, newWriteServer(t, writeServerOpts{RXURL: srv.URL + "/odata"}), protoRoundTrip, fc.options(), nil)
	out := resultText(mustCall(t, cs, "rx_update_ticket", args, nil, ""))
	if !strings.HasPrefix(out, "Убраны исполнители: Иванов Иван; теги: bug.\nКарточка AB-1 (id 5): Карточка\n") {
		t.Errorf("ответ начинается не со снятого:\n%s", out)
	}
	if !strings.Contains(out, "Исполнители: не назначено") || strings.Contains(out, "Теги:") {
		t.Errorf("карточка после изменения:\n%s", out)
	}
	if got := fc.shown(); len(got) != 1 || got[0] != form {
		t.Errorf("формы: %q", got)
	}
	mu.Lock()
	n, saved := len(saves), map[string]any(nil)
	if n > 0 {
		saved = saves[n-1]["ticketReference"].(map[string]any)["Ticket"].(map[string]any)
	}
	mu.Unlock()
	if n != 1 || saved == nil {
		t.Fatalf("ждали одно сохранение, было %d", n)
	}
	if ps := saved["Performers"].([]any); len(ps) != 1 || ps[0].(map[string]any)["Id"] != float64(501) || ps[0].(map[string]any)["State"] != "Deleted" || ps[0].(map[string]any)["PerformerId"] != float64(7) {
		t.Errorf("в RX ушло не снятие по Id записи: %v", ps)
	}
	if ts := saved["TicketsTags"].([]any); len(ts) != 1 || ts[0].(map[string]any)["Id"] != float64(601) || ts[0].(map[string]any)["State"] != "Deleted" || ts[0].(map[string]any)["TicketTagId"] != float64(1) {
		t.Errorf("в RX ушло не снятие по Id записи: %v", ts)
	}

	// Второй раз снимать нечего: предупреждение вместо «Убраны», карточку не сохраняем.
	out = resultText(mustCall(t, cs, "rx_update_ticket", map[string]any{"id": 5, "remove_tags": []any{"bug"}}, nil, ""))
	if strings.Contains(out, "Убраны") || !strings.Contains(out, `Внимание: тег "bug" на карточке нет, снимать нечего`) {
		t.Errorf("повторное снятие:\n%s", out)
	}
	mu.Lock()
	n = len(saves)
	mu.Unlock()
	if n != 1 {
		t.Errorf("пустое сохранение ушло в RX: %d", n)
	}

	// Параметры объявлены в схеме инструмента.
	tools := toolNames(t, connect(t, true, "http://127.0.0.1:1/odata"))
	b, _ := json.Marshal(tools["rx_update_ticket"].InputSchema)
	var sc struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(b, &sc); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"remove_performers", "remove_tags"} {
		if _, ok := sc.Properties[p]; !ok {
			t.Errorf("в схеме rx_update_ticket нет %s: %s", p, b)
		}
	}
}
