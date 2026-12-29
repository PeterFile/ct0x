package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"agentworkspace/internal/domain"
)

const (
	eventsPath           = "/api/v1/events"
	activityFrameSpacing = 40 * time.Millisecond
)

func events(s domain.Service) http.HandlerFunc {
	return eventStream(s, false)
}

func eventStream(s domain.Service, remote bool) http.HandlerFunc {
	slots := make(chan struct{}, 32)
	return func(w http.ResponseWriter, r *http.Request) {
		q, err := readRequest(r, "project_id channel_id after activity_project_id activity_channel_id activity_subarea_id")
		if err != nil {
			writeProblem(w, err)
			return
		}
		activityScope, err := activityStreamScope(q)
		if err != nil {
			writeProblem(w, err)
			return
		}
		subarea := domain.ID(q.query.Get("activity_subarea_id"))
		if subarea != "" && activityScope.ChannelID == "" {
			writeProblem(w, domain.Invalid)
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
		bus := s.Events()
		stream, err := bus.Subscribe(ctx, q.scope, after)
		if err != nil {
			writeProblem(w, err)
			return
		}
		var updates <-chan struct{}
		activityCursor := make(map[domain.ID]uint64)
		live, hasActivity := bus.(domain.LiveActivityBus)
		if hasActivity && activityScope.ProjectID != "" {
			updates, err = live.SubscribeLiveActivity(ctx, activityScope)
			if err != nil {
				writeProblem(w, err)
				return
			}
			for _, existing := range live.LiveActivityFrames(activityScope, nil) {
				if existing.SubareaID == subarea && existing.Closed && existing.State == domain.RunSucceeded && len(existing.Tools) == 0 {
					activityCursor[existing.TurnID] = existing.Sequence
				}
			}
		}
		h := w.Header()
		h.Set("Content-Type", "text/event-stream; charset=utf-8")
		h.Set("Cache-Control", "no-cache, no-transform")
		h.Set("X-Content-Type-Options", "nosniff")
		send := newSSEFrameWriter(w)
		if !send(": connected\n\n") {
			return
		}
		keepalive := time.NewTicker(10 * time.Second)
		defer keepalive.Stop()
		notices := updates
		var timer *time.Timer
		var activityReady <-chan time.Time
		for count := 0; count < 256; {
			select {
			case <-ctx.Done():
				return
			case <-keepalive.C:
				if !send(": keepalive\n\n") {
					return
				}
			case _, ok := <-notices:
				if !ok {
					return
				}
				if timer == nil {
					timer = time.NewTimer(activityFrameSpacing)
					defer timer.Stop()
				} else {
					timer.Reset(activityFrameSpacing)
				}
				notices, activityReady = nil, timer.C
			case <-activityReady:
				select {
				case <-updates:
				default:
				}
				notices, activityReady = updates, nil
				for _, update := range live.LiveActivityFrames(activityScope, activityCursor) {
					if update.Closed && update.State == "" && activityCursor[update.TurnID] > 0 {
						update.SubareaID = subarea
					}
					if update.SubareaID != subarea {
						continue
					}
					if remote {
						update.Tools, update.Reason, update.Steerable = nil, "", false
					}
					data, err := json.Marshal(update)
					if err != nil || len(data) > 4096 || !send(fmt.Sprintf("event: activity\ndata: %s\n\n", data)) {
						return
					}
					if update.Closed && update.State == "" {
						delete(activityCursor, update.TurnID)
					} else {
						activityCursor[update.TurnID] = update.Sequence
					}
				}
			case event, ok := <-stream:
				if !ok {
					return
				}
				if remote && !remoteEvent(event.Type) {
					continue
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

func newSSEFrameWriter(w http.ResponseWriter) func(string) bool {
	controller := http.NewResponseController(w)
	return func(frame string) bool {
		if err := controller.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
			return false
		}
		if _, err := fmt.Fprint(w, frame); err != nil {
			return false
		}
		if err := controller.Flush(); err != nil {
			return false
		}
		return controller.SetWriteDeadline(time.Time{}) == nil
	}
}

func activityStreamScope(q request) (domain.Scope, error) {
	if !q.query.Has("activity_project_id") && !q.query.Has("activity_channel_id") {
		return domain.Scope{}, nil
	}
	project, channel := q.query.Get("activity_project_id"), q.query.Get("activity_channel_id")
	if project == "" || channel == "" || !bounded(project, 256) || !bounded(channel, 256) {
		return domain.Scope{}, domain.Invalid
	}
	scope := domain.Scope{ProjectID: domain.ID(project), ChannelID: domain.ID(channel)}
	if (q.scope.ProjectID != "" && q.scope.ProjectID != scope.ProjectID) ||
		(q.scope.ChannelID != "" && q.scope.ChannelID != scope.ChannelID) {
		return domain.Scope{}, domain.Invalid
	}
	return scope, nil
}
