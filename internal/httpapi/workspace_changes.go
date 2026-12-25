package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"agentworkspace/internal/domain"
)

const (
	workspaceChangesPath       = projectPath + "/workspace-changes"
	workspaceChangesStreamPath = workspaceChangesPath + "/stream"
	workspaceChangesFilePath   = workspaceChangesPath + "/file"
	workspaceChangesDebounce   = 60 * time.Millisecond
)

func workspaceChangesStream(s domain.Service) http.HandlerFunc {
	slots := make(chan struct{}, 32)
	return func(w http.ResponseWriter, r *http.Request) {
		q, err := readRequest(r, "")
		if err != nil {
			writeProblem(w, err)
			return
		}
		projectID := q.id("project")
		if projectID == "" {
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

		var updates <-chan struct{}
		if bus := s.Events(); bus != nil {
			if live, ok := bus.(domain.WorkspaceChangesBus); ok {
				updates, err = live.SubscribeWorkspaceChanges(ctx, projectID)
				if err != nil {
					writeProblem(w, err)
					return
				}
			}
		}

		initCtx, initCancel := context.WithTimeout(ctx, restRequestTimeout)
		initial, err := s.WorkspaceChanges(initCtx, projectID)
		initCancel()
		if err != nil {
			writeProblem(w, err)
			return
		}
		if initial.Files == nil {
			initial.Files = []domain.WorkspaceFileChange{}
		}
		lastJSON, err := json.Marshal(initial)
		if err != nil {
			writeProblem(w, err)
			return
		}

		h := w.Header()
		h.Set("Content-Type", "text/event-stream; charset=utf-8")
		h.Set("Cache-Control", "no-cache, no-transform")
		h.Set("X-Content-Type-Options", "nosniff")
		send := newSSEFrameWriter(w)
		if !send(fmt.Sprintf("event: workspace_changes\ndata: %s\n\n", lastJSON)) {
			return
		}

		keepalive := time.NewTicker(10 * time.Second)
		defer keepalive.Stop()
		notices := updates
		var timer *time.Timer
		var ready <-chan time.Time
		for {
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
					timer = time.NewTimer(workspaceChangesDebounce)
					defer timer.Stop()
				} else {
					timer.Reset(workspaceChangesDebounce)
				}
				notices, ready = nil, timer.C
			case <-ready:
				select {
				case <-updates:
				default:
				}
				notices, ready = updates, nil
				fetchCtx, fetchCancel := context.WithTimeout(ctx, restRequestTimeout)
				snap, err := s.WorkspaceChanges(fetchCtx, projectID)
				fetchCancel()
				if err != nil {
					return
				}
				if snap.Files == nil {
					snap.Files = []domain.WorkspaceFileChange{}
				}
				data, err := json.Marshal(snap)
				if err != nil {
					return
				}
				if bytes.Equal(data, lastJSON) {
					continue
				}
				if !send(fmt.Sprintf("event: workspace_changes\ndata: %s\n\n", data)) {
					return
				}
				lastJSON = data
			}
		}
	}
}
