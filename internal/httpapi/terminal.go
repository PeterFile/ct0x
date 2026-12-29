package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/remote"
)

const terminalPath = channelPath + "/terminal-runs"
const terminalRunPath = terminalPath + "/{run}"
const terminalEventsPath = terminalRunPath + "/events"

const terminalWindowHeader = "X-CT0X-Terminal-Window"
const terminalStreamHeader = "X-CT0X-Terminal-Stream"
const terminalGenerationHeader = "X-CT0X-Terminal-Generation"

type terminalAction struct {
	Action string `json:"action"`
	domain.TerminalProof
}

type terminalProgram struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
}

type terminalOptions struct {
	CanControl bool              `json:"can_control"`
	Providers  []terminalProgram `json:"providers"`
}

func terminalProof(r *http.Request) (domain.TerminalProof, error) {
	window, stream, sequence := r.Header.Values(terminalWindowHeader), r.Header.Values(terminalStreamHeader), r.Header.Values(terminalGenerationHeader)
	if len(window) != 1 || len(stream) != 1 || len(sequence) != 1 || !validKey(window[0]) || !validKey(stream[0]) {
		return domain.TerminalProof{}, domain.Forbidden
	}
	generation, err := strconv.ParseUint(sequence[0], 10, 53)
	if err != nil || generation == 0 {
		return domain.TerminalProof{}, domain.Forbidden
	}
	return domain.TerminalProof{WindowID: window[0], StreamID: stream[0], Generation: generation}, nil
}

func visibleTerminal(run domain.TerminalRun) domain.TerminalRun {
	run.Reason = ""
	return run
}

func terminalResult[T any](ctx context.Context, result T, err error) (T, error) {
	if err != nil && remote.DeviceID(ctx) != "" {
		return result, resolveProblem(err).Code
	}
	return result, err
}

func terminalChange[B any](path string, status int, call func(request, B, domain.TerminalProof, domain.Mutation) (domain.TerminalRun, error)) Route {
	return change(http.MethodPost, path, "", status, func(q request, body B, m domain.Mutation) (domain.TerminalRun, error) {
		proof, err := terminalProof(q.r)
		if err != nil {
			return domain.TerminalRun{}, err
		}
		if m.Key == "" {
			return domain.TerminalRun{}, domain.Invalid
		}
		run, err := call(q, body, proof, m)
		if remote.DeviceID(q.ctx) != "" {
			run = visibleTerminal(run)
		}
		return terminalResult(q.ctx, run, err)
	})
}

func terminalRoutes(s domain.TerminalService, service domain.Service, paired bool) []Route {
	routes := []Route{
		read(terminalPath, "", func(q request) ([]domain.TerminalRun, error) {
			runs, err := s.Terminals(q.ctx, q.scope)
			if paired {
				for i, run := range runs {
					runs[i] = visibleTerminal(run)
				}
			}
			return terminalResult(q.ctx, runs, err)
		}),
		read(terminalPath+"/options", "", func(q request) (terminalOptions, error) {
			options := terminalOptions{CanControl: !paired || s.RemoteTerminalControl(), Providers: []terminalProgram{}}
			if _, err := s.Terminals(q.ctx, q.scope); err != nil || !options.CanControl {
				return terminalResult(q.ctx, options, err)
			}
			providers, err := service.Providers(q.ctx)
			if err != nil {
				return terminalResult(q.ctx, options, err)
			}
			for _, p := range providers {
				if p.Capabilities.Terminal && p.Install == domain.InstallPresent {
					options.Providers = append(options.Providers, terminalProgram{ID: p.ID, DisplayName: p.DisplayName})
				}
			}
			return options, nil
		}),
		change(http.MethodPost, terminalPath+"/control", "", http.StatusOK, func(q request, in terminalAction, _ domain.Mutation) (domain.TerminalControl, error) {
			if in.Action != "prepare" || in.StreamID != "" || in.Generation != 0 || !validKey(in.WindowID) {
				return domain.TerminalControl{}, domain.Invalid
			}
			result, err := s.PrepareTerminal(q.ctx, q.scope, in.WindowID)
			return terminalResult(q.ctx, result, err)
		}),
		change(http.MethodPost, terminalRunPath+"/control", "", http.StatusOK, func(q request, in terminalAction, _ domain.Mutation) (domain.TerminalControl, error) {
			if paired && in.Action == "revoke" {
				return domain.TerminalControl{}, domain.Forbidden
			}
			if !validKey(in.WindowID) || !validKey(in.StreamID) {
				return domain.TerminalControl{}, domain.Invalid
			}
			result, err := s.ControlTerminal(q.ctx, q.scope, q.id("run"), in.Action, in.TerminalProof)
			return terminalResult(q.ctx, result, err)
		}),
		terminalChange(terminalPath, http.StatusCreated, func(q request, input domain.TerminalStart, proof domain.TerminalProof, m domain.Mutation) (domain.TerminalRun, error) {
			return s.StartTerminal(q.ctx, q.scope, input, proof, m)
		}),
		terminalControl(http.MethodPost, terminalRunPath+"/input", func(q request, input domain.TerminalInput, proof domain.TerminalProof) error {
			return s.TerminalInput(q.ctx, q.scope, q.id("run"), input, proof)
		}),
		terminalControl(http.MethodPut, terminalRunPath+"/size", func(q request, size domain.TerminalSize, proof domain.TerminalProof) error {
			return s.ResizeTerminal(q.ctx, q.scope, q.id("run"), size, proof)
		}),
		terminalChange(terminalRunPath+"/cancel", http.StatusOK, func(q request, _ struct{}, proof domain.TerminalProof, m domain.Mutation) (domain.TerminalRun, error) {
			return s.CancelTerminal(q.ctx, q.scope, q.id("run"), proof, m)
		}),
		{http.MethodGet, terminalEventsPath, terminalEvents(s)},
	}
	routes = append(routes,
		remoteReceipt(service, http.MethodPost, terminalPath, receiptTarget[domain.TerminalStart]("start_terminal", ""), visibleTerminal),
		remoteReceipt(service, http.MethodPost, terminalRunPath+"/cancel", receiptTarget[struct{}]("cancel_terminal", "run"), visibleTerminal))
	if !paired {
		routes = append(routes, terminalChange(terminalRunPath+"/reconcile", http.StatusOK, func(q request, _ struct{}, proof domain.TerminalProof, m domain.Mutation) (domain.TerminalRun, error) {
			return s.ReconcileTerminal(q.ctx, q.scope, q.id("run"), proof, m)
		}), remoteReceipt(service, http.MethodPost, terminalRunPath+"/reconcile", receiptTarget[struct{}]("reconcile_terminal", "run"), visibleTerminal))
	}
	return routes
}

func terminalControl[B any](method, path string, apply func(request, B, domain.TerminalProof) error) Route {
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
		proof, err := terminalProof(r)
		if err != nil {
			writeProblem(w, err)
			return
		}
		if err := apply(q, body, proof); err != nil {
			if remote.DeviceID(q.ctx) != "" {
				err = resolveProblem(err).Code
			}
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
		ctx, cancel := context.WithCancel(q.ctx)
		defer cancel()
		const idleLimit = 5 * time.Minute
		expiry := time.AfterFunc(idleLimit, cancel)
		defer expiry.Stop()
		readFrame := domain.TerminalStream(func(offset uint64) (domain.TerminalFrame, <-chan struct{}, error) {
			return s.TerminalFrame(ctx, q.scope, q.id("run"), offset)
		})
		if ids := r.Header.Values(terminalWindowHeader); len(ids) != 0 {
			if len(ids) != 1 || !validKey(ids[0]) {
				writeProblem(w, domain.Invalid)
				return
			}
			readFrame, err = s.OpenTerminalStream(ctx, q.scope, q.id("run"), ids[0])
			if err != nil {
				writeProblem(w, resolveProblem(err).Code)
				return
			}
		}
		frame, changes, err := readFrame(after)
		if err != nil {
			writeProblem(w, resolveProblem(err).Code)
			return
		}
		h := w.Header()
		h.Set("Content-Type", "text/event-stream; charset=utf-8")
		h.Set("Cache-Control", "no-cache, no-transform")
		h.Set("X-Content-Type-Options", "nosniff")
		write := newSSEFrameWriter(w)
		keepalive := time.NewTicker(10 * time.Second)
		defer keepalive.Stop()
		var prior domain.TerminalRun
		var control *domain.TerminalControl
		var sequence uint64
		for count := 0; count < 256; {
			if remote.DeviceID(ctx) != "" {
				frame.Run = visibleTerminal(frame.Run)
			}
			controlChanged := !reflect.DeepEqual(control, frame.Control)
			if frame.Control != nil && frame.Control.Mine && controlChanged {
				expiry.Reset(idleLimit)
			}
			if controlChanged || frame.Gap || len(frame.Data) > 0 || frame.Run.State != prior.State || frame.Run.UpdatedAt != prior.UpdatedAt || frame.InputSequence != sequence {
				data, err := json.Marshal(frame)
				if err != nil || len(data) > 8192 || !write(fmt.Sprintf("id: %d\nevent: terminal\ndata: %s\n\n", frame.Next, data)) {
					return
				}
				after, prior, sequence, control = frame.Next, frame.Run, frame.InputSequence, frame.Control
				if control != nil && control.Mine {
					count = 0
				} else {
					count++
				}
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
			frame, changes, err = readFrame(after)
			if err != nil {
				return
			}
		}
	}
}
