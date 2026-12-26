package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestCodexInterruptFixture(t *testing.T) {
	separator := slices.Index(os.Args, "--")
	if separator < 0 || separator+1 >= len(os.Args) {
		return
	}
	mode := os.Args[separator+1]
	input := json.NewDecoder(os.Stdin)
	var steerID json.RawMessage
	cancelNow := json.RawMessage(`{"method":"item/agentMessage/delta","params":{"threadId":"session","turnId":"turn","itemId":"activity","delta":"cancel-now"}}`)
	interrupted := json.RawMessage(`{"method":"turn/completed","params":{"threadId":"session","turn":{"id":"turn","status":"interrupted"}}}`)
	for {
		var frame codexFrame
		if err := input.Decode(&frame); err == io.EOF {
			os.Exit(0)
		} else if err != nil {
			os.Exit(2)
		}
		reply := func(result string) {
			emit(map[string]any{"id": frame.ID, "result": json.RawMessage(result)})
		}
		switch frame.Method {
		case "initialize":
			reply(`{"userAgent":"fixture"}`)
		case "initialized":
		case "thread/start":
			reply(`{"thread":{"id":"session","ephemeral":false,"status":{"type":"idle"}}}`)
		case "turn/start":
			reply(`{"turn":{"id":"turn","status":"inProgress"}}`)
			switch {
			case mode == "question" || mode == "answer":
				emit(json.RawMessage(codexAskFrame))
			case strings.HasPrefix(mode, "approval"):
				emit(json.RawMessage(permissionStart))
				emit(json.RawMessage(permissionRequest))
			}
		case "":
			if !frame.matchesID(14) || string(frame.Result) != `{"decision":"cancel"}` {
				os.Exit(6)
			}
			emit(json.RawMessage(`{"method":"serverRequest/resolved","params":{"threadId":"session","requestId":14}}`))
			switch mode {
			case "approval-late":
				emit(json.RawMessage(`{"method":"item/completed","params":{"threadId":"session","turnId":"turn","item":{"type":"commandExecution","id":"call","status":"declined","cwd":"/project","command":"cp source.txt result.txt"}}}`))
				emit(cancelNow)
			case "approval-stale":
				emit(json.RawMessage(`{"method":"item/completed","params":{"threadId":"session","turnId":"turn","item":{"type":"agentMessage","id":"reply","text":"finished"}}}`))
				emit(interrupted)
			case "approval-forbidden-completed":
				emit(json.RawMessage(codexCompleted))
			default:
				os.Exit(7)
			}
		case "turn/steer":
			steerID = frame.ID
			emit(cancelNow)
		case "turn/interrupt":
			if _, err := os.Stat("interrupt"); !os.IsNotExist(err) || os.WriteFile("interrupt", frame.Params, 0600) != nil {
				os.Exit(3)
			}
			switch mode {
			case "unsupported":
				emit(map[string]any{"id": frame.ID, "error": map[string]any{"code": -32601, "message": "method not found"}})
				continue
			case "malformed":
				reply(`false`)
				os.Exit(0)
			case "completed":
				emit(json.RawMessage(`{"method":"turn/completed","params":{"threadId":"session","turn":{"id":"turn","status":"completed","items":[{"type":"agentMessage","text":"finished"}]}}}`))
				continue
			}
			reply(`{}`)
			if steerID != nil {
				emit(map[string]any{"id": steerID, "result": map[string]string{"turnId": "turn"}})
			}
			switch mode {
			case "missing":
				os.Exit(0)
			case "stuck":
				continue
			case "foreign":
				emit(json.RawMessage(`{"method":"turn/completed","params":{"threadId":"other","turn":{"id":"turn","status":"interrupted"}}}`))
				emit(json.RawMessage(`{"method":"turn/completed","params":{"threadId":"session","turn":{"id":"other","status":"interrupted"}}}`))
				os.Exit(0)
			}
			emit(interrupted)
			if mode == "bad-exit" || mode == "approval-bad-exit" {
				os.Exit(5)
			}
		default:
			os.Exit(4)
		}
	}
}

func TestCodexInterrupt(t *testing.T) {
	for _, tc := range []struct {
		mode string
		want domain.RunState
	}{
		{"interrupted", domain.RunAborted},
		{"question", domain.RunAborted},
		{"answer", domain.RunAborted},
		{"approval", domain.RunAborted},
		{"approval-bad-exit", domain.RunUnknown},
		{"approval-open", domain.RunAborted},
		{"approval-late", domain.RunAborted},
		{"approval-allow", domain.RunAborted},
		{"approval-stale", domain.RunFailed},
		{"approval-forbidden", domain.RunFailed},
		{"approval-forbidden-completed", domain.RunFailed},
		{"steer", domain.RunAborted},
		{"shutdown", domain.RunAborted},
		{"completed", domain.RunSucceeded},
		{"missing", domain.RunUnknown},
		{"malformed", domain.RunUnknown},
		{"foreign", domain.RunUnknown},
		{"bad-exit", domain.RunUnknown},
		{"unsupported", domain.RunUnknown},
		{"stuck", domain.RunUnknown},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Setenv("CODEX_HOME", t.TempDir())
			ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
			defer stop()
			command := fmt.Sprintf("#!/bin/sh\nexec %q -test.run '^TestCodexInterruptFixture$' -- %s \"$@\"\n", os.Args[0], tc.mode)
			path := canonicalPath(packageFixture(t, "codex", command))
			p := newCodexDriver(map[string]string{"codex": path}, t.TempDir())
			defer p.Close()
			req := domain.RunRequest{ProviderID: "codex", CWD: t.TempDir(), Prompt: "fixture", SessionID: "workspace", ClaimToken: "claim", SingleUse: true}
			var id domain.ProcessIdentity
			cancelTurn := func() {
				stale := id
				stale.StartedAt += "-stale"
				if err := p.Cancel(ctx, stale, req.ClaimToken); !errors.Is(err, domain.PreconditionFailed) {
					t.Fatalf("stale process: %v", err)
				}
				if err := p.Cancel(ctx, id, "stale"); !errors.Is(err, domain.PreconditionFailed) {
					t.Fatalf("stale claim: %v", err)
				}
				for range 2 {
					if err := p.Cancel(ctx, id, req.ClaimToken); err != nil {
						t.Fatal(err)
					}
				}
				if _, ok := p.ActiveSteerTarget(req.SessionID, req.ClaimToken); ok {
					t.Fatal("cancelled turn remains steerable")
				}
			}
			closed := 0
			withoutInterrupt := tc.mode == "approval-stale" || tc.mode == "approval-forbidden-completed"
			if tc.mode == "question" || tc.mode == "answer" || strings.HasPrefix(tc.mode, "approval") {
				req.OpenQuestion = func(_ context.Context, q domain.NativeQuestion) (domain.NativePrompt, error) {
					if q.Permission != strings.HasPrefix(tc.mode, "approval") {
						t.Fatalf("unexpected permission prompt=%t", q.Permission)
					}
					if tc.mode == "approval-open" {
						cancelTurn()
						return domain.NativePrompt{}, domain.PreconditionFailed
					}
					ready := make(chan struct{})
					if tc.mode == "question" {
						cancelTurn()
					} else {
						close(ready)
					}
					return domain.NativePrompt{Ready: ready, Close: func() {
						if _, err := os.Stat(filepath.Join(req.CWD, "interrupt")); err != nil && !withoutInterrupt {
							t.Error("prompt closed before the server received turn/interrupt")
						}
						closed++
					}, Record: func(_ context.Context, state domain.NativeReplyState) error {
						t.Errorf("recorded %s for an undelivered reply", state)
						return domain.PreconditionFailed
					}, Claim: func(context.Context) (domain.NativeAnswer, error) {
						if tc.mode != "approval-late" && !withoutInterrupt {
							cancelTurn()
						}
						switch tc.mode {
						case "approval-allow":
							return domain.NativeAnswer{Permission: domain.AllowOnce}, nil
						case "approval-forbidden", "approval-forbidden-completed":
							return domain.NativeAnswer{}, domain.Forbidden
						}
						if q.Permission {
							return domain.NativeAnswer{}, domain.PreconditionFailed
						}
						return domain.NativeAnswer{Text: "must not be sent"}, nil
					}}, nil
				}
			}
			steered := make(chan domain.SteerReceipt, 1)
			if tc.mode == "steer" {
				b := inspectExecutable("codex", path)
				if b == nil {
					t.Fatal("unbound fixture")
				}
				b.selection.Transport = "app-server"
				b.selection.Version = p.versionPrefix + b.version
				b.selection.ExecutableIdentity = b.identity("")
				b.capabilities.AppendInput = true
				p.rememberExecutable(b)
			}
			r, err := p.Run(ctx, req, func(e domain.ProviderEvent) error {
				if e.Process != nil {
					id = *e.Process
				}
				if e.Activity != nil && e.Activity.Text == "cancel-now" {
					cancelTurn()
				}
				if e.AcceptedAt == nil || req.OpenQuestion != nil {
					return nil
				}
				if tc.mode == "steer" {
					target, ok := p.ActiveSteerTarget(req.SessionID, req.ClaimToken)
					if !ok {
						t.Fatal("missing steer target")
					}
					go func() {
						steered <- p.Steer(ctx, domain.SteerRequest{SessionID: req.SessionID, ClaimToken: req.ClaimToken, Target: target, MessageID: "extra", Text: "input"})
					}()
				} else {
					cancelTurn()
					if tc.mode == "shutdown" {
						return p.Close()
					}
				}
				return nil
			})
			if ctx.Err() != nil || r.Process != id || r.AcceptedAt == nil || r.State != tc.want || (r.FinishedAt != nil) != (tc.want != domain.RunUnknown) || tc.want != domain.RunUnknown && err != nil {
				t.Fatalf("run=%s want=%s accepted=%t finished=%t err=%v context=%v", r.State, tc.want, r.AcceptedAt != nil, r.FinishedAt != nil, err, ctx.Err())
			}
			var params map[string]string
			raw, readErr := os.ReadFile(filepath.Join(req.CWD, "interrupt"))
			if withoutInterrupt {
				if !os.IsNotExist(readErr) {
					t.Fatal("an automatic decline requested a turn interrupt")
				}
			} else if readErr != nil || json.Unmarshal(raw, &params) != nil || len(params) != 2 || params["threadId"] != "session" || params["turnId"] != "turn" {
				t.Fatalf("turn/interrupt params=%s err=%v", raw, readErr)
			}
			if tc.want == domain.RunFailed && r.Reason != approvalBlocked {
				t.Fatalf("permission failure reason=%q", r.Reason)
			}
			if state, err := p.Inspect(ctx, id); err != nil || state != domain.ProcessAbsent {
				t.Fatalf("process=%s err=%v", state, err)
			}
			if req.OpenQuestion != nil && tc.mode != "approval-open" && closed != 1 {
				t.Fatalf("prompt closed %d times", closed)
			}
			if tc.mode == "completed" && r.Text != "finished" {
				t.Fatalf("lost natural completion: %q", r.Text)
			}
			if tc.mode == "steer" {
				select {
				case got := <-steered:
					if got.Outcome != domain.SteerAccepted || got.NativeTurnID != "turn" {
						t.Fatalf("steer receipt=%+v", got)
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
		})
	}
}

func TestCodexInterruptDuringLaunch(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	p := newCodexDriver(map[string]string{"codex": fixture(t, "codex", "warm")}, t.TempDir())
	defer p.Close()
	req := domain.RunRequest{ProviderID: "codex", SessionID: "launch", CWD: t.TempDir(), Prompt: "only new input", ClaimToken: "claim"}
	var id domain.ProcessIdentity
	out, _ := p.Run(t.Context(), req, func(e domain.ProviderEvent) error {
		if e.Process != nil {
			id = *e.Process
			if err := p.Cancel(t.Context(), id, req.ClaimToken); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	})
	if id.PID <= 1 || out.AcceptedAt != nil || out.State != domain.RunNotStarted {
		t.Fatalf("launch cancellation: process=%d state=%s accepted=%t", id.PID, out.State, out.AcceptedAt != nil)
	}
	if state, err := p.Inspect(t.Context(), id); err != nil || state != domain.ProcessAbsent {
		t.Fatalf("process=%s err=%v", state, err)
	}
}
