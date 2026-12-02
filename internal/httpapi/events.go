package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"agentworkspace/internal/domain"
)

const eventsPath = "/api/v1/events"

func events(s domain.Service) http.HandlerFunc {
	slots := make(chan struct{}, 32)
	return func(w http.ResponseWriter, r *http.Request) {
		q, err := readRequest(r, "project_id channel_id after")
		if err != nil {
			writeProblem(w, err)
			return
		}
		after := q.query.Get("after")
		if ids := r.Header.Values("Last-Event-ID"); len(ids) != 0 {
			if len(ids) != 1 || ids[0] == "" {
				writeProblem(w, domain.Invalid)
				return
			}
			after = ids[0]
		}
		if !bounded(after, 256) {
			writeProblem(w, domain.Invalid)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			writeProblem(w, domain.Unavailable)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
		defer cancel()
		stream, err := s.Events().Subscribe(ctx, q.scope, after)
		if err != nil {
			writeProblem(w, err)
			return
		}
		h := w.Header()
		h.Set("Content-Type", "text/event-stream; charset=utf-8")
		h.Set("Cache-Control", "no-cache, no-transform")
		h.Set("X-Content-Type-Options", "nosniff")
		controller := http.NewResponseController(w)
		send := func(frame string) bool {
			if err := controller.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
				return false
			}
			if _, err := fmt.Fprint(w, frame); err != nil {
				return false
			}
			return controller.Flush() == nil
		}
		if !send(": connected\n\n") {
			return
		}
		keepalive := time.NewTicker(10 * time.Second)
		defer keepalive.Stop()
		for count := 0; count < 256; {
			select {
			case <-ctx.Done():
				return
			case <-keepalive.C:
				if !send(": keepalive\n\n") {
					return
				}
			case event, ok := <-stream:
				if !ok {
					return
				}
				if !bounded(string(event.Type), 64) || event.Type == "" || !bounded(event.ID, 256) {
					return
				}
				data, err := json.Marshal(event)
				if err != nil || len(data) > 4096 {
					return
				}
				frame := fmt.Sprintf("event: %s\ndata: %s\n\n", event.Type, data)
				if event.ID != "" || event.Type == domain.EventReset {
					frame = fmt.Sprintf("id: %s\n%s", event.ID, frame)
				}
				if !send(frame) {
					return
				}
				count++
			}
		}
	}
}
