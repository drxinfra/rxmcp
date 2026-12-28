package server

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/drxinfra/rxmcp/internal/rx"
)

// maxLinkTickets сколько карточек связать за раз: каждая читается отдельно до записи.
const maxLinkTickets = 20

type linkTicketsIn struct {
	ID        int64   `json:"id" jsonschema:"Id карточки, от лица которой читается связь (число из rx_tickets или rx_board, не код вида ABC-12)"`
	Relation  string  `json:"relation" jsonschema:"связь от лица карточки id: «родитель для», «дочерняя для», «зависит от», «обязательна для» или «связана с»"`
	TicketIDs []int64 `json:"ticket_ids" jsonschema:"Id карточек на другом конце связи, до 20; для «дочерняя для» ровно одна, это родитель"`
	Remove    bool    `json:"remove,omitempty" jsonschema:"true = снять эту связь, а не поставить"`
}

func (s *Server) registerLinkTickets() {
	mcp.AddTool(s.MCP, &mcp.Tool{
		Name: "rx_link_tickets",
		Description: "Поставить или снять (remove=true) связи карточки agile-доски с другими карточками, как в блоке «Связи» на доске. Связь читается от карточки id: id=5, relation=«родитель для», ticket_ids=[6,7] делает 6 и 7 подзадачами пятой; id=5, relation=«зависит от», ticket_ids=[8] значит, что пятую держит восьмая. " +
			"Используйте, чтобы разложить эпик на подзадачи, отметить блокировку или связать карточки по теме. Родитель у карточки один; второго родителя и кольцо в иерархии инструмент не поставит, уже стоящую связь пропустит. Дубли не ставит: на доске пометка дубля удаляет карточку. " +
			"RX при этом сам меняет привязку к плану проекта: дочерние карточки получают работу плана родителя, а при снятии связи привязка карточки к работе плана может очиститься. Нужны числовые Id из rx_tickets или rx_board. Текущие связи: rx_ticket_relations. Меняет данные сразу; перед вызовом перескажите пользователю, что с чем связываете.",
		Annotations: rw("Связать карточки", true),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in linkTicketsIn) (*mcp.CallToolResult, any, error) {
		ids := uniqueIDs(in.TicketIDs)
		if in.ID <= 0 || len(ids) == 0 {
			return fail(errors.New("нужны id карточки и хотя бы один Id в ticket_ids"))
		}
		if len(ids) > maxLinkTickets {
			return fail(fmt.Errorf("за раз не больше %d карточек, передано %d", maxLinkTickets, len(ids)))
		}
		p, err := s.svc.PlanLinks(ctx, in.ID, in.Relation, ids, in.Remove)
		if err != nil {
			return fail(err)
		}
		head := "Связи не изменились."
		if len(p.Others) > 0 {
			ask, done := "Поставить связь", "Поставлена связь"
			if p.Remove {
				ask, done = "Снять связь", "Снята связь"
			}
			what := fmt.Sprintf(": %s %s %s", ticketLabels([]rx.Ticket{p.Ticket}, 1), p.Kind, ticketLabels(p.Others, maxLinkTickets))
			if res := s.confirm(ctx, req, ask+what+"?"); res != nil {
				return res, nil, nil
			}
			head = done + what + "."
		}
		r, err := s.svc.ApplyLinks(ctx, p)
		if err != nil {
			return fail(err)
		}
		if len(p.Others) > 0 {
			s.log.Info("ticket links changed", "ticket", p.Ticket.ID, "relation", p.Kind, "removed", p.Remove, "count", len(p.Others))
		}
		var b strings.Builder
		b.WriteString(head + "\n" + s.svc.F.Relations(*r, p.Ticket.BoardID))
		for _, n := range p.Notes {
			b.WriteString("\nВнимание: " + n)
		}
		return text(b.String()), nil, nil
	})
}
