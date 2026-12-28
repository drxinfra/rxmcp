package rx

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Запись связей: действие AgileBoards/BatchUpdateRelations. В каждом подзапросе карточка-источник,
// добавляемые связи {ToTicket, LinkType} и Id карточек, связи с которыми снять. Действие ничего
// не проверяет, поэтому проверки здесь:
//   - повтор связи RX записал бы второй строкой;
//   - родитель у карточки один (так в справке), второй RX запишет молча;
//   - кольцо «родитель — дочерняя» RX тоже запишет, а его запросы по иерархии рекурсивные
//     и на кольце не остановятся: это нагрузка на базу всего стенда, а не одной доски;
//   - снятие идёт по паре карточек без типа и убирает все связи источника с целью.

// linkKind связь от лица карточки: тип в RX и сторона ребра, на которой стоит карточка.
type linkKind struct {
	typ     int
	inbound bool // карточка из запроса это цель ребра
}

const (
	linkParent  = 2
	linkRelated = 3 // у «связана с» сторона не важна
)

// linkKinds связи, которые можно ставить и снимать, теми же словами, что в блоке «Связи».
// Дублей нет намеренно: на доске пометка дубля ещё и удаляет карточку.
var linkKinds = map[string]linkKind{
	"дочерняя для":    {typ: linkParent, inbound: true},
	"родитель для":    {typ: linkParent},
	"зависит от":      {typ: 0},
	"обязательна для": {typ: 0, inbound: true},
	"связана с":       {typ: linkRelated},
}

// LinkKinds допустимые связи в постоянном порядке, для схемы инструмента и ошибок.
func LinkKinds() []string {
	var out []string
	for _, k := range relationOrder {
		if _, ok := linkKinds[k]; ok {
			out = append(out, k)
		}
	}
	return out
}

// maxAncestors сколько уровней иерархии вверх проверяем на кольцо.
const maxAncestors = 50

type outgoingLink struct {
	To   int64 `json:"ToTicket"`
	Type int   `json:"LinkType"`
}

type linkSubrequest struct {
	TicketID int64          `json:"TicketId"`
	Added    []outgoingLink `json:"AddedRelations"`
	Deleted  []int64        `json:"DeletedRelationIds"`
}

// LinkPlan проверенное изменение связей: что именно уйдёт в RX.
type LinkPlan struct {
	Kind   string
	Remove bool
	Ticket Ticket
	Others []Ticket // карточки, связь с которыми действительно меняется
	Notes  Notes

	edges []relationEdge
}

// PlanLinks читает карточки и их связи и решает, что поставить или снять. Ничего не пишет.
func (s *Service) PlanLinks(ctx context.Context, id int64, kind string, others []int64, remove bool) (*LinkPlan, error) {
	kind = strings.ToLower(strings.Join(strings.Fields(kind), " "))
	k, ok := linkKinds[kind]
	if !ok {
		return nil, fmt.Errorf("связь %q не поддерживается, можно: %s", kind, strings.Join(LinkKinds(), ", "))
	}
	if slices.Contains(others, id) {
		return nil, errors.New("карточку нельзя связать с ней самой")
	}
	if kind == "дочерняя для" && !remove && len(others) > 1 {
		return nil, errors.New("родитель у карточки один, передайте одну карточку")
	}
	ts, err := s.TicketsByIDs(ctx, append([]int64{id}, others...))
	if err != nil {
		return nil, err
	}
	rels, err := s.BatchRelations(ctx, []int64{id})
	if err != nil {
		return nil, fmt.Errorf("связи карточки: %w", err)
	}
	cur := rels[0].edges
	p := &LinkPlan{Kind: kind, Remove: remove, Ticket: ts[0]}
	for _, o := range ts[1:] {
		want := relationEdge{Source: id, Target: o.ID, Type: k.typ}
		if k.inbound {
			want.Source, want.Target = o.ID, id
		}
		found := slices.DeleteFunc(slices.Clone(cur), func(e relationEdge) bool { return !sameLink(e, want) })
		switch {
		case remove && len(found) == 0:
			p.Notes.add("связи «%s» с карточкой %s нет, снимать нечего", kind, ticketLabel(o))
			continue
		case remove:
			for _, f := range found {
				for _, e := range cur {
					if e.Source == f.Source && e.Target == f.Target && e.Type != f.Type {
						return nil, fmt.Errorf("с карточкой %s есть ещё связь другого типа, а RX снимает связи пары карточек вместе: уберите связь в интерфейсе доски", ticketLabel(o))
					}
				}
			}
			p.edges = append(p.edges, found...)
		case len(found) > 0:
			p.Notes.add("связь «%s» с карточкой %s уже есть", kind, ticketLabel(o))
			continue
		case p.Ticket.Status == "Deleted":
			return nil, fmt.Errorf("карточка %s удалена с доски, связывать её нельзя", ticketLabel(p.Ticket))
		case o.Status == "Deleted":
			return nil, fmt.Errorf("карточка %s удалена с доски, связывать её нельзя", ticketLabel(o))
		default:
			p.edges = append(p.edges, want)
		}
		p.Others = append(p.Others, o)
	}
	if !remove && k.typ == linkParent && len(p.edges) > 0 {
		if err := s.checkHierarchy(ctx, p.edges, ts); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// sameLink та же связь: у «связана с» направление ребра не важно.
func sameLink(a, b relationEdge) bool {
	return a == b || (a.Type == linkRelated && b.Type == linkRelated && a.Source == b.Target && a.Target == b.Source)
}

// checkHierarchy новые рёбра «родитель → дочерняя» (родитель у всех один) не дают второго
// родителя и не замыкают иерархию в кольцо.
func (s *Service) checkHierarchy(ctx context.Context, edges []relationEdge, ts []Ticket) error {
	label := func(id int64) string {
		for _, t := range ts {
			if t.ID == id {
				return ticketLabel(t)
			}
		}
		return fmt.Sprintf("#%d", id)
	}
	parent := edges[0].Source
	children := make([]int64, len(edges))
	for i, e := range edges {
		children[i] = e.Target
	}
	rels, err := s.BatchRelations(ctx, children)
	if err != nil {
		return fmt.Errorf("связи карточек: %w", err)
	}
	for _, r := range rels {
		for _, e := range r.edges {
			if e.Type == linkParent && e.Target == r.ID {
				return fmt.Errorf("у карточки %s уже есть родитель (id %d), а родитель может быть один: сначала снимите ту связь", label(r.ID), e.Source)
			}
		}
		if r.deniedIn > 0 {
			return fmt.Errorf("часть связей карточки %s скрыта правами, среди них может быть её родитель: поставьте связь в интерфейсе доски", label(r.ID))
		}
	}
	// Вверх от будущего родителя: встретили дочернюю — получилось бы кольцо.
	seen := map[int64]bool{parent: true}
	level := []int64{parent}
	for depth := 0; len(level) > 0; depth++ {
		if depth == maxAncestors {
			return fmt.Errorf("иерархия над карточкой %s глубже %d уровней, проверить её на кольцо не вышло", label(parent), maxAncestors)
		}
		rels, err := s.BatchRelations(ctx, level)
		if err != nil {
			return fmt.Errorf("связи карточек: %w", err)
		}
		level = nil
		for _, r := range rels {
			if r.deniedIn > 0 {
				return fmt.Errorf("часть связей карточки %s скрыта правами, проверить иерархию на кольцо нельзя: поставьте связь в интерфейсе доски", label(r.ID))
			}
			for _, e := range r.edges {
				if e.Type != linkParent || e.Target != r.ID || seen[e.Source] {
					continue
				}
				if slices.Contains(children, e.Source) {
					return fmt.Errorf("карточка %s уже стоит выше %s в иерархии, получилось бы кольцо", label(e.Source), label(parent))
				}
				seen[e.Source] = true
				level = append(level, e.Source)
			}
		}
	}
	return nil
}

// ApplyLinks записывает план и перечитывает связи карточки. Действие отвечает счётчиками
// дочерних, а не связями, поэтому результат сверяется по перечитанному.
func (s *Service) ApplyLinks(ctx context.Context, p *LinkPlan) (*TicketRelations, error) {
	var subs []linkSubrequest
	for _, e := range p.edges {
		i := slices.IndexFunc(subs, func(r linkSubrequest) bool { return r.TicketID == e.Source })
		if i < 0 {
			i = len(subs)
			// Пустые списки, а не null: на null действие падает.
			subs = append(subs, linkSubrequest{TicketID: e.Source, Added: []outgoingLink{}, Deleted: []int64{}})
		}
		if p.Remove {
			subs[i].Deleted = append(subs[i].Deleted, e.Target)
		} else {
			subs[i].Added = append(subs[i].Added, outgoingLink{To: e.Target, Type: e.Type})
		}
	}
	if len(subs) > 0 {
		if _, err := s.c.Action(ctx, "AgileBoards", "BatchUpdateRelations", map[string]any{
			"appId": appID, "request": map[string]any{"Subrequests": subs},
		}); err != nil {
			return nil, err
		}
	}
	rels, err := s.BatchRelations(ctx, []int64{p.Ticket.ID})
	if err != nil {
		return nil, fmt.Errorf("RX принял изменение, но перечитать связи не вышло, проверьте карточку: %w", err)
	}
	for _, e := range p.edges {
		if slices.Contains(rels[0].edges, e) == p.Remove {
			return nil, errors.New("RX принял запрос, но связи карточки не изменились: проверьте их в rx_ticket_relations")
		}
	}
	return &rels[0], nil
}

func ticketLabel(t Ticket) string {
	if t.UID != "" {
		return t.UID
	}
	return fmt.Sprintf("#%d", t.ID)
}
