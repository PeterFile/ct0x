package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"agentworkspace/internal/domain"
)

const terminalPath = channelPath + "/terminal-runs"
const terminalRunPath = terminalPath + "/{run}"
const terminalEventsPath = terminalRunPath + "/events"

func terminalRoutes(s domain.TerminalService) []Route {
	return []Route{
		read(terminalPath, "", func(q request) ([]domain.TerminalRun, error) {
			return s.Terminals(q.ctx, q.scope)
		}),
		change(http.MethodPost, terminalPath, "", http.StatusCreated, func(q request, input domain.TerminalStart, mutation domain.Mutation) (domain.TerminalRun, error) {
			return s.StartTerminal(q.ctx, q.scope, input, mutation)
		}),
		terminalControl(http.MethodPost, terminalRunPath+"/input", func(q request, input domain.TerminalInput) error {
			return s.TerminalInput(q.ctx, q.scope, q.id("run"), input)
		}),
		terminalControl(http.MethodPut, terminalRunPath+"/size", func(q request, size domain.TerminalSize) error {
			return s.ResizeTerminal(q.ctx, q.scope, q.id("run"), size)
		}),
		change(http.MethodPost, terminalRunPath+"/cancel", "", http.StatusOK, func(q request, _ struct{}, mutation domain.Mutation) (domain.TerminalRun, error) {
			return s.CancelTerminal(q.ctx, q.scope, q.id("run"), mutation)
		}),
		change(http.MethodPost, terminalRunPath+"/reconcile", "", http.StatusOK, func(q request, _ struct{}, mutation domain.Mutation) (domain.TerminalRun, error) {
			return s.ReconcileTerminal(q.ctx, q.scope, q.id("run"), mutation)
		}),
		{http.MethodGet, terminalEventsPath, terminalEvents(s)},
	}
}

func terminalControl[B any](method, path string, apply func(request, B) error) Route {
	slots := make(chan struct{}, 16)
	return Route{method, path, func(w http.ResponseWriter, r *http.Request) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			writeProblem(w, domain.Unavailable)
			return
		}
		q, err := readRequest(r, "")
		if err != nil {
			writeProblem(w, err)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 8192)
		var body B
		if !DecodeJSON(w, r, &body) {
			return
		}
		if err := apply(q, body); err != nil {
			writeProblem(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}}
}

func terminalEvents(s domain.TerminalService) http.HandlerFunc {
	slots := make(chan struct{}, 16)
	return func(w http.ResponseWriter, r *http.Request) {
		q, err := readRequest(r, "after")
		if err != nil {
			writeProblem(w, err)
			return
		}
		cursor := q.query.Get("after")
		if ids := r.Header.Values("Last-Event-ID"); len(ids) > 0 {
			if len(ids) != 1 || ids[0] == "" {
				writeProblem(w, domain.Invalid)
				return
			}
			cursor = ids[0]
		}
		after := uint64(0)
		if cursor != "" {
			after, err = strconv.ParseUint(cursor, 10, 63)
			if err != nil {
				writeProblem(w, domain.Invalid)
				return
			}
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			writeProblem(w, domain.Unavailable)
			return
		}
		ctx, cancel := context.WithTimeout(q.ctx, 5*time.Minute)
		defer cancel()
		frame, changes, err := s.TerminalFrame(ctx, q.scope, q.id("run"), after)
		if err != nil {
			writeProblem(w, err)
			return
		}
		h := w.Header()
		h.Set("Content-Type", "text/event-stream; charset=utf-8")
		h.Set("Cache-Control", "no-cache, no-transform")
		h.Set("X-Content-Type-Options", "nosniff")
		ctrl := http.NewResponseController(w)
		keepalive := time.NewTicker(10 * time.Second)
		defer keepalive.Stop()
		write := func(text string) bool {
			if ctrl.SetWriteDeadline(time.Now().Add(5*time.Second)) != nil {
				return false
			}
			_, err := fmt.Fprint(w, text)
			return err == nil && ctrl.Flush() == nil
		}
		var prior domain.TerminalRun
		var sequence uint64
		for count := 0; count < 256; {
			if frame.Gap || len(frame.Data) > 0 || frame.Run.State != prior.State || frame.Run.UpdatedAt != prior.UpdatedAt || frame.InputSequence != sequence {
				data, err := json.Marshal(frame)
				if err != nil || len(data) > 8192 || !write(fmt.Sprintf("id: %d\nevent: terminal\ndata: %s\n\n", frame.Next, data)) {
					return
				}
				after, prior, sequence = frame.Next, frame.Run, frame.InputSequence
				count++
			}
			if len(frame.Data) == 0 {
				if !frame.Run.State.Active() {
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-keepalive.C:
					if !write(": keepalive\n\n") {
						return
					}
				case <-changes:
				}
			}
			frame, changes, err = s.TerminalFrame(ctx, q.scope, q.id("run"), after)
			if err != nil {
				return
			}
		}
	}
}
