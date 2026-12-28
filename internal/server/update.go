package server

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/drxinfra/rxmcp/internal/update"
	"github.com/drxinfra/rxmcp/internal/usage"
)

// notices разовые сообщения пользователю: вышла новая версия, что изменилось после обновления,
// просьба об отзыве. Проверка версии идёт в фоне при старте; пока она не закончилась,
// сказать нечего, и новость уйдёт с одним из следующих вызовов.
//
// Все фразы вшиты в программу. Извне приходит только номер версии, и он проверен.
type notices struct {
	mu    sync.Mutex
	upd   update.Info
	shown bool // новость о версии в этом процессе уже сказана
	said  bool // в этом процессе уже было любое сообщение
}

// SetUpdate сообщает серверу, что вышла версия. Вызывается из фоновой проверки.
func (s *Server) SetUpdate(i update.Info) {
	if !update.Release(i.Version) {
		return
	}
	s.note.mu.Lock()
	s.note.upd = i
	s.note.mu.Unlock()
}

// updateText строка для пользователя о новой версии; пусто, если новости нет.
func (s *Server) updateText() string {
	s.note.mu.Lock()
	defer s.note.mu.Unlock()
	return s.updateLine()
}

func (s *Server) updateLine() string {
	i := s.note.upd
	if i.Version == "" {
		return ""
	}
	head := fmt.Sprintf("Вышла rxmcp %s (сейчас %s).", i.Version, s.opt.Version)
	if i.Security {
		head = fmt.Sprintf("Вышла rxmcp %s (сейчас %s). В вашей версии есть уязвимость, новая её закрывает, обновитесь сразу.", i.Version, s.opt.Version)
	}
	return head + " Обновить: `rxmcp update` в терминале, затем перезапустить ИИ-клиент. Что нового: https://drxinfra.ru/rxmcp-changelog.html"
}

// updateSaid отмечает, что новость о версии уже в ответе (rx_whoami показывает её сам).
func (s *Server) updateSaid() {
	s.note.mu.Lock()
	s.note.shown, s.note.said = true, true
	s.note.mu.Unlock()
}

// takeNotice одно сообщение за ответ, важное раньше. Новость о версии повторяется в каждом
// процессе, остальные два показываются один раз на компьютере.
func (s *Server) takeNotice() string {
	s.note.mu.Lock()
	defer s.note.mu.Unlock()
	t := ""
	if !s.note.shown {
		if t = s.updateLine(); t != "" {
			s.note.shown = true
		}
	}
	if t == "" {
		t = s.changesLine()
	}
	if t == "" && !s.note.said {
		t = s.feedbackLine()
	}
	if t != "" {
		s.note.said = true
	}
	return t
}

// changesLine что изменилось после обновления. Старая версия, которую держит второй клиент,
// отметку не трогает: иначе два клиента перебрасывали бы её друг другу.
func (s *Server) changesLine() string {
	if s.opt.News == nil {
		return ""
	}
	prev := s.opt.Usage.Snapshot().Version
	if !update.Newer(prev, s.opt.Version) {
		return ""
	}
	if !s.opt.Usage.Claim(func(d *usage.Data) bool {
		if !update.Newer(d.Version, s.opt.Version) {
			return false
		}
		d.Version = s.opt.Version
		return true
	}) {
		return ""
	}
	news := s.opt.News(prev, s.opt.Version)
	if news == "" {
		return ""
	}
	return fmt.Sprintf("rxmcp обновлена до %s. %s Подробнее: `rxmcp changelog` в терминале.", s.opt.Version, news)
}

// feedbackLine просьба об отзыве после usage.AskAfter дней работы.
func (s *Server) feedbackLine() string {
	if !s.opt.AskFeedback {
		return ""
	}
	if d := s.opt.Usage.Snapshot(); d.Asked || d.UsedDays < usage.AskAfter {
		return ""
	}
	if !s.opt.Usage.Claim(func(d *usage.Data) bool {
		if d.Asked {
			return false
		}
		d.Asked = true
		return true
	}) {
		return ""
	}
	return fmt.Sprintf("Вы работаете с rxmcp уже %d дней. Расскажите автору, для чего она вам и чего не хватает: `rxmcp feedback` в терминале. Команда сначала покажет текст, отправите его вы сами. Больше эта просьба не появится.", usage.AskAfter)
}

// noticeMiddleware дописывает сообщение к ответу инструмента. Так его увидит пользователь
// любого клиента: уведомления MCP большинство клиентов не показывает.
func (s *Server) noticeMiddleware(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		res, err := next(ctx, method, req)
		if err != nil || method != "tools/call" {
			return res, err
		}
		r, ok := res.(*mcp.CallToolResult)
		// К ошибке не дописываем: модель занята ею и новость потеряется. К форме
		// подтверждения (inputRequests) тоже: ответ с ней не может нести текст, а модель
		// увидит только ответ на повтор.
		if !ok || r == nil || r.IsError || r.InputRequests != nil {
			return res, err
		}
		if t := s.takeNotice(); t != "" {
			r.Content = append(r.Content, &mcp.TextContent{Text: "Служебное от rxmcp, передайте пользователю: " + t})
		}
		return res, err
	}
}

// usageMiddleware считает вызовы и ошибки по инструментам для `rxmcp stats`. Только имя
// инструмента из нашего списка: параметры и придуманные моделью имена на диск не попадают.
func (s *Server) usageMiddleware(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		res, err := next(ctx, method, req)
		cr, ok := req.(*mcp.CallToolRequest)
		if method != "tools/call" || !ok || cr.Params == nil || !known(cr.Params.Name) {
			return res, err
		}
		failed := err != nil
		if r, ok := res.(*mcp.CallToolResult); ok && r != nil {
			if r.InputRequests != nil {
				return res, err // показана форма; вызов посчитаем на повторе с ответом
			}
			failed = failed || r.IsError
		}
		if cr.Session != nil {
			if p := cr.Session.InitializeParams(); p != nil && p.ClientInfo != nil {
				s.opt.Usage.Client(p.ClientInfo.Name)
			}
		}
		s.opt.Usage.Add(cr.Params.Name, failed)
		return res, err
	}
}

// auditMiddleware журнал вызовов в HTTP-режиме с персональными учётками: кто, какой
// инструмент, какие параметры (только имена, без значений: в значениях бывают
// персональные данные), успех и время. Нужен ИБ, чтобы отвечать на вопрос «кто что делал».
func (s *Server) auditMiddleware(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if method != "tools/call" {
			return next(ctx, method, req)
		}
		start := time.Now()
		res, err := next(ctx, method, req)
		name, keys := "", []string{}
		if cr, ok := req.(*mcp.CallToolRequest); ok && cr.Params != nil {
			name = cr.Params.Name
			var args map[string]any
			if json.Unmarshal(cr.Params.Arguments, &args) == nil {
				for k := range args {
					keys = append(keys, k)
				}
				sort.Strings(keys)
			}
		}
		failed, asked := err != nil, false
		if r, ok := res.(*mcp.CallToolResult); ok && r != nil {
			failed = failed || r.IsError
			asked = r.InputRequests != nil
		}
		attrs := []any{"user", s.opt.User, "tool", name, "params", strings.Join(keys, ","),
			"error", failed, "ms", time.Since(start).Milliseconds()}
		if asked {
			// Протокол 2026-07-28: этот заход только показал форму подтверждения, действие
			// будет (или не будет) в следующей строке журнала, на повторе с ответом.
			attrs = append(attrs, "awaiting", "confirmation")
		}
		s.log.Info("tool call", attrs...)
		return res, err
	}
}
