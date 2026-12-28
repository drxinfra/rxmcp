package server_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type fakeEdge struct {
	Source   int64
	Target   int64
	LinkType int
}

// fakeLinks доска, которая хранит связи как RX: BatchUpdateRelations ничего не проверяет,
// снятие убирает все связи источника с целью.
type fakeLinks struct {
	mu     sync.Mutex
	edges  []fakeEdge
	denied map[int64]int // невидимые карточки на входящих связях
	writes []map[string]any
	ignore bool // принять запрос и ничего не сделать
}

func (f *fakeLinks) relations(id int64) map[string]any {
	node := func(id int64) map[string]any {
		return map[string]any{"Depth": 0, "TicketInfo": map[string]any{"Id": id, "BoardId": 9, "Uid": fmt.Sprintf("AB-%d", id), "Name": "Карточка", "Status": "Active"}}
	}
	in, out := []any{}, []any{}
	inN, outN := []any{node(id)}, []any{node(id)}
	for _, e := range f.edges {
		if e.Target == id {
			in, inN = append(in, e), append(inN, node(e.Source))
		}
		if e.Source == id {
			out, outN = append(out, e), append(outN, node(e.Target))
		}
	}
	return map[string]any{"Id": id,
		"InboundGraph":  map[string]any{"Nodes": inN, "Edges": in, "AccessDeniedNodeCount": f.denied[id]},
		"OutboundGraph": map[string]any{"Nodes": outN, "Edges": out}}
}

func (f *fakeLinks) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	var id int64
	if i := strings.LastIndex(r.URL.Path, "/ITickets("); i >= 0 {
		fmt.Sscanf(r.URL.Path[i:], "/ITickets(%d)", &id)
		status := "Active"
		if id == 99 {
			status = "Deleted"
		}
		json.NewEncoder(w).Encode(map[string]any{"Id": id, "Name": "Карточка", "Uid": fmt.Sprintf("AB-%d", id), "BoardId": 9, "Status": status})
		return
	}
	switch {
	case strings.HasSuffix(r.URL.Path, "/AgileBoards/BatchGetRelations"):
		var in struct{ TicketIds []int64 }
		json.NewDecoder(r.Body).Decode(&in)
		rels := []any{}
		for _, id := range in.TicketIds {
			rels = append(rels, f.relations(id))
		}
		json.NewEncoder(w).Encode(map[string]any{"Relations": rels})
	case strings.HasSuffix(r.URL.Path, "/AgileBoards/BatchUpdateRelations"):
		var raw map[string]any
		json.NewDecoder(r.Body).Decode(&raw)
		f.writes = append(f.writes, raw)
		b, _ := json.Marshal(raw["request"])
		var in struct {
			Subrequests []struct {
				TicketId       int64
				AddedRelations []struct {
					ToTicket int64
					LinkType int
				}
				DeletedRelationIds []int64
			}
		}
		json.Unmarshal(b, &in)
		for _, s := range in.Subrequests {
			if s.AddedRelations == nil || s.DeletedRelationIds == nil {
				http.Error(w, "null", 500)
				return
			}
			if f.ignore {
				continue
			}
			for _, d := range s.DeletedRelationIds {
				var kept []fakeEdge
				for _, e := range f.edges {
					if e.Source != s.TicketId || e.Target != d {
						kept = append(kept, e)
					}
				}
				f.edges = kept
			}
			for _, a := range s.AddedRelations {
				f.edges = append(f.edges, fakeEdge{s.TicketId, a.ToTicket, a.LinkType})
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"value": []any{}})
	default:
		http.NotFound(w, r)
	}
}

func TestLinkTickets(t *testing.T) {
	for _, x := range []struct {
		name   string
		edges  []fakeEdge
		denied map[int64]int
		args   map[string]any
		want   string // часть ответа
		after  []fakeEdge
		writes int
		isErr  bool
	}{
		{name: "подзадачи", args: map[string]any{"id": 5, "relation": "родитель для", "ticket_ids": []int{6, 7, 6}},
			want: "Поставлена связь: AB-5", after: []fakeEdge{{5, 6, 2}, {5, 7, 2}}, writes: 1},
		{name: "родитель", args: map[string]any{"id": 5, "relation": "Дочерняя  для", "ticket_ids": []int{3}},
			want: "дочерняя для:\n    AB-3 (id 3)", after: []fakeEdge{{3, 5, 2}}, writes: 1},
		{name: "зависит", args: map[string]any{"id": 5, "relation": "зависит от", "ticket_ids": []int{8}},
			want: "зависит от:\n    AB-8 (id 8)", after: []fakeEdge{{5, 8, 0}}, writes: 1},
		{name: "обязательна", args: map[string]any{"id": 5, "relation": "обязательна для", "ticket_ids": []int{8, 9}},
			want: "обязательна для:\n    AB-8 (id 8)", after: []fakeEdge{{8, 5, 0}, {9, 5, 0}}, writes: 1},
		{name: "уже есть", edges: []fakeEdge{{8, 5, 3}}, args: map[string]any{"id": 5, "relation": "связана с", "ticket_ids": []int{8}},
			want: "Внимание: связь «связана с» с карточкой AB-8 уже есть", after: []fakeEdge{{8, 5, 3}}},
		{name: "снять связана с, записанную с другой стороны", edges: []fakeEdge{{8, 5, 3}, {5, 6, 2}}, args: map[string]any{"id": 5, "relation": "связана с", "ticket_ids": []int{8}, "remove": true},
			want: "Снята связь: AB-5", after: []fakeEdge{{5, 6, 2}}, writes: 1},
		{name: "снять родителя", edges: []fakeEdge{{3, 5, 2}, {3, 6, 2}}, args: map[string]any{"id": 5, "relation": "дочерняя для", "ticket_ids": []int{3}, "remove": true},
			want: "Связей с другими карточками нет.", after: []fakeEdge{{3, 6, 2}}, writes: 1},
		{name: "снимать нечего", edges: []fakeEdge{{5, 8, 0}}, args: map[string]any{"id": 5, "relation": "обязательна для", "ticket_ids": []int{8}, "remove": true},
			want: "снимать нечего", after: []fakeEdge{{5, 8, 0}}},
		{name: "две связи пары", edges: []fakeEdge{{5, 8, 0}, {5, 8, 3}}, args: map[string]any{"id": 5, "relation": "зависит от", "ticket_ids": []int{8}, "remove": true},
			want: "ещё связь другого типа", after: []fakeEdge{{5, 8, 0}, {5, 8, 3}}, isErr: true},
		{name: "второй родитель", edges: []fakeEdge{{3, 6, 2}}, args: map[string]any{"id": 5, "relation": "родитель для", "ticket_ids": []int{6}},
			want: "у карточки AB-6 уже есть родитель (id 3)", after: []fakeEdge{{3, 6, 2}}, isErr: true},
		{name: "кольцо через уровень", edges: []fakeEdge{{5, 6, 2}, {6, 7, 2}}, args: map[string]any{"id": 7, "relation": "родитель для", "ticket_ids": []int{5}},
			want: "получилось бы кольцо", after: []fakeEdge{{5, 6, 2}, {6, 7, 2}}, isErr: true},
		{name: "кольцо со стороны дочерней", edges: []fakeEdge{{5, 6, 2}}, args: map[string]any{"id": 5, "relation": "дочерняя для", "ticket_ids": []int{6}},
			want: "получилось бы кольцо", after: []fakeEdge{{5, 6, 2}}, isErr: true},
		{name: "готовое кольцо выше не зацикливает", edges: []fakeEdge{{1, 2, 2}, {2, 1, 2}}, args: map[string]any{"id": 2, "relation": "родитель для", "ticket_ids": []int{6}},
			want: "Поставлена связь", after: []fakeEdge{{1, 2, 2}, {2, 1, 2}, {2, 6, 2}}, writes: 1},
		{name: "скрытый предок", edges: []fakeEdge{{3, 5, 2}}, denied: map[int64]int{3: 1}, args: map[string]any{"id": 5, "relation": "родитель для", "ticket_ids": []int{6}},
			want: "проверить иерархию на кольцо нельзя", after: []fakeEdge{{3, 5, 2}}, isErr: true},
		{name: "сама с собой", args: map[string]any{"id": 5, "relation": "связана с", "ticket_ids": []int{5}}, want: "с ней самой", isErr: true},
		{name: "два родителя сразу", args: map[string]any{"id": 5, "relation": "дочерняя для", "ticket_ids": []int{3, 4}}, want: "родитель у карточки один", isErr: true},
		{name: "дубль", args: map[string]any{"id": 5, "relation": "дублирует", "ticket_ids": []int{3}}, want: "можно: дочерняя для, родитель для, зависит от, обязательна для, связана с", isErr: true},
		{name: "удалённая", args: map[string]any{"id": 5, "relation": "связана с", "ticket_ids": []int{99}}, want: "AB-99 удалена с доски", isErr: true},
	} {
		t.Run(x.name, func(t *testing.T) {
			f := &fakeLinks{edges: x.edges, denied: x.denied}
			srv := httptest.NewServer(f)
			defer srv.Close()
			cs := connect(t, true, srv.URL+"/odata")
			res := mustCall(t, cs, "rx_link_tickets", x.args, nil, "")
			if out := resultText(res); res.IsError != x.isErr || !strings.Contains(out, x.want) {
				t.Errorf("ждали %q (ошибка %v), получили (%v):\n%s", x.want, x.isErr, res.IsError, out)
			}
			if !reflect.DeepEqual(f.edges, x.after) {
				t.Errorf("связи в RX: %v, ждали %v", f.edges, x.after)
			}
			if len(f.writes) != x.writes {
				t.Errorf("записей в RX %d, ждали %d", len(f.writes), x.writes)
			}
		})
	}
}

// RX принял запрос, а связи нет: успехом это не называем.
func TestLinkTicketsNotApplied(t *testing.T) {
	f := &fakeLinks{ignore: true}
	srv := httptest.NewServer(f)
	defer srv.Close()
	res := mustCall(t, connect(t, true, srv.URL+"/odata"), "rx_link_tickets", map[string]any{"id": 5, "relation": "связана с", "ticket_ids": []int{8}}, nil, "")
	if !res.IsError || !strings.Contains(resultText(res), "связи карточки не изменились") {
		t.Errorf("ответ: %s", resultText(res))
	}
}

// Отказ в форме: в RX ничего не ушло, а форма называет обе карточки. Без записи инструмента нет.
func TestLinkTicketsConfirm(t *testing.T) {
	if _, ok := toolNames(t, connect(t, false, "http://127.0.0.1:1/odata"))["rx_link_tickets"]; ok {
		t.Error("rx_link_tickets виден без RXMCP_ALLOW_WRITE")
	}
	for _, proto := range protos {
		f := &fakeLinks{}
		srv := httptest.NewServer(f)
		fc := &formClient{answer: &mcp.ElicitResult{Action: "decline"}}
		cs := dial(t, newWriteServer(t, writeServerOpts{RXURL: srv.URL + "/odata"}), proto, fc.options(), nil)
		res := mustCall(t, cs, "rx_link_tickets", map[string]any{"id": 5, "relation": "зависит от", "ticket_ids": []int{8}}, nil, "")
		if resultText(res) != declinedText || len(f.writes) != 0 {
			t.Errorf("%s: отказ: %q, записей %d", proto, resultText(res), len(f.writes))
		}
		if got := fc.shown(); len(got) != 1 || !strings.Contains(got[0], "Поставить связь: AB-5") || !strings.Contains(got[0], "зависит от AB-8") {
			t.Errorf("%s: формы: %q", proto, got)
		}
		srv.Close()
	}
}
