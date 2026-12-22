package provider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func nonInteractiveSessionFixture(t *testing.T, mode string) (*DriverRegistry, domain.RunRequest) {
	t.Helper()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r := NewDriverRegistry()
	t.Cleanup(func() { _ = r.Close() })
	d := AdapterDescriptor{
		ID: "json-session", Version: "1.0", Path: program, Transport: TransportNonInteractive,
		Args: []string{"-test.run=^TestNonInteractiveSessionFixtureProcess$"},
		Env:  []string{"AW_JSON_SESSION=" + mode, "GORACE=atexit_sleep_ms=0"}, Timeout: 10 * time.Second,
		Capabilities: domain.DriverCapabilities{Workspace: true, Resume: true, Compact: true, MCPToolRoute: mode == "mcp"},
	}
	addTestAdapter(t, r, d)
	return r, domain.RunRequest{ProviderID: d.ID, CWD: t.TempDir(), SessionID: "platform",
		Prompt: "first", ClaimToken: fixtureClaim, ContextGeneration: "current"}
}

func TestNonInteractiveSessionFixtureProcess(t *testing.T) {
	mode := os.Getenv("AW_JSON_SESSION")
	if mode == "" {
		return
	}
	var in struct {
		Version   int     `json:"version"`
		Prompt    *string `json:"prompt"`
		Session   *string `json:"native_session_id"`
		Operation *string `json:"operation"`
		MCP       *struct {
			URL   string `json:"url"`
			Token string `json:"token"`
		} `json:"mcp"`
	}
	decoder := json.NewDecoder(os.Stdin)
	decoder.DisallowUnknownFields()
	fixtureCheck(decoder.Decode(&in) == nil && decoder.Decode(new(any)) == io.EOF)
	fixtureCheck(in.Version == 1 && in.Prompt != nil && (in.MCP != nil) == (mode == "mcp"))
	fixtureCheck((*in.Prompt == "first" && in.Session == nil) || (*in.Prompt != "first" && in.Session != nil && *in.Session == "saved"))
	fixtureCheck((*in.Prompt == "" && in.Operation != nil && *in.Operation == "compact") || (*in.Prompt != "" && in.Operation == nil))
	fixtureMark("received")
	answer := map[string]any{"version": 1, "status": "succeeded", "native_session_id": "saved"}
	exit := 0
	switch mode {
	case "rounds":
		if in.Session == nil {
			fixtureCheck(os.WriteFile("saved", []byte("initial"), 0600) == nil)
			answer["text"] = "created"
		} else {
			state, err := os.ReadFile(*in.Session)
			fixtureCheck(err == nil)
			if in.Operation != nil {
				fixtureCheck(string(state) == "continued" && os.WriteFile("saved", []byte("compressed"), 0600) == nil)
				answer["status"] = "compacted"
			} else {
				answer["text"] = string(state)
				answer["model"] = "json-model"
				answer["context_window"] = map[string]int{"window_tokens": 4096}
				fixtureCheck(os.WriteFile("saved", []byte("continued"), 0600) == nil)
			}
		}
	case "mcp":
		fixtureCheck(!strings.Contains(strings.Join(os.Environ(), "\n"), fixtureClaim))
		fixtureCheck(!strings.Contains(strings.Join(os.Args, "\n"), fixtureClaim))
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, in.MCP.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		fixtureCheck(err == nil)
		req.Header.Set("Authorization", "Bearer "+in.MCP.Token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		fixtureCheck(err == nil && resp.StatusCode == http.StatusOK)
		body, err := io.ReadAll(resp.Body)
		fixtureCheck(err == nil && resp.Body.Close() == nil && strings.Contains(string(body), "fixture-tool"))
		answer["text"] = "member " + in.MCP.Token
		answer["model"] = "echo-" + in.MCP.Token
		answer["context_window"] = map[string]int{"window_tokens": 4096}
	case "cancel":
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, syscall.SIGTERM)
		fixtureMark("ready")
		<-stop
		answer["status"], exit = "cancelled", 2
	case "secret":
		answer["native_session_id"] = "echo-" + fixtureClaim
	case "disconnect":
		os.Exit(0)
	default:
		_, err := io.WriteString(os.Stdout, mode+"\n")
		fixtureCheck(err == nil)
		os.Exit(0)
	}
	fixtureCheck(json.NewEncoder(os.Stdout).Encode(answer) == nil)
	os.Exit(exit)
}

func TestNonInteractiveResumesAndCompacts(t *testing.T) {
	r, req := nonInteractiveSessionFixture(t, "rounds")
	req.MCPURL, req.MCPToken = fixtureMCPURL, fixtureClaim
	turn := func(want string) {
		t.Helper()
		var accepted []string
		got, err := r.Run(t.Context(), req, func(e domain.ProviderEvent) error {
			if e.AcceptedAt != nil {
				accepted = append(accepted, e.NativeSessionID)
			}
			return nil
		})
		if err != nil || got.State != domain.RunSucceeded || got.NativeSessionID != "saved" || got.Text != want ||
			len(accepted) != 1 || accepted[0] != "saved" || got.Provider == nil || got.Provider.Trust != domain.TrustedLocal {
			t.Fatalf("turn receipt=%+v accepted=%v err=%v", got, accepted, err)
		}
		if req.NativeSessionID != "" && (got.ContextWindow == nil || got.ContextWindow.NativeSessionID != "saved") {
			t.Fatal("context window was not bound to the resumed session")
		}
		req.NativeSessionID, req.Prompt = got.NativeSessionID, "continue"
	}
	turn("created")
	turn("initial")
	var bound *domain.ProcessIdentity
	compact := domain.RunRequest{ProviderID: req.ProviderID, CWD: req.CWD, SessionID: req.SessionID, NativeSessionID: req.NativeSessionID,
		Prompt: "ignored", SystemPrompt: "ignored", BindCompaction: func(e domain.ProviderEvent) error {
			if e.Process == nil || bound != nil || e.AcceptedAt != nil || e.Activity != nil {
				return domain.PreconditionFailed
			}
			bound = e.Process
			return nil
		}}
	got, err := r.Compact(t.Context(), compact)
	if err != nil || got.State != domain.CompactionCompleted || got.NativeSessionID != "saved" || bound == nil ||
		got.Process != *bound || got.Provider == nil || got.Provider.Trust != domain.TrustedLocal || got.Provider.Outcome == domain.ModelResponse {
		t.Fatalf("compaction receipt=%+v bound=%+v err=%v", got, bound, err)
	}
	turn("compressed")
}

func TestNonInteractiveMemberMCP(t *testing.T) {
	r, req := nonInteractiveSessionFixture(t, "mcp")
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		var rpc struct{ Method string }
		if request.Method != http.MethodPost || request.RequestURI != domain.MemberMCPPath || request.Header.Get("Authorization") != "Bearer "+fixtureClaim ||
			json.NewDecoder(request.Body).Decode(&rpc) != nil || rpc.Method != "tools/list" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"fixture-tool"}]}}`)
	}))
	defer srv.Close()
	req.MCPURL, req.MCPToken = srv.URL+domain.MemberMCPPath, "wrong-claim"
	rejected, err := r.Run(t.Context(), req, func(domain.ProviderEvent) error {
		t.Error("foreign MCP binding reached the launch gate")
		return nil
	})
	if !errors.Is(err, domain.Invalid) || rejected.State != domain.RunNotStarted || calls.Load() != 0 {
		t.Fatalf("foreign MCP binding state=%s calls=%d err=%v", rejected.State, calls.Load(), err)
	}
	req.MCPToken = fixtureClaim
	got, err := r.Run(t.Context(), req, func(domain.ProviderEvent) error { return nil })
	if err != nil || calls.Load() != 1 || got.State != domain.RunSucceeded || got.Text != "member [已脱敏]" || got.ContextWindow != nil {
		t.Fatalf("member route state=%s calls=%d redacted=%t window=%t err=%v", got.State, calls.Load(), got.Text == "member [已脱敏]", got.ContextWindow != nil, err)
	}
}

func TestNonInteractiveResumeCancellation(t *testing.T) {
	r, req := nonInteractiveSessionFixture(t, "cancel")
	req.Prompt, req.NativeSessionID = "continue", "saved"
	ctx, stop := context.WithTimeout(t.Context(), 8*time.Second)
	defer stop()
	var id domain.ProcessIdentity
	got, err := r.Run(ctx, req, func(e domain.ProviderEvent) error {
		if e.Process != nil {
			id = *e.Process
		}
		if e.Activity == nil || e.Activity.Phase != domain.LiveAwaitingReceipt {
			return nil
		}
		if !awaitFixture(ctx, req.CWD, "ready") {
			return ctx.Err()
		}
		if !errors.Is(r.Cancel(ctx, req.ProviderID, id, "wrong"), domain.PreconditionFailed) {
			t.Error("cancel accepted a foreign claim")
		}
		return r.Cancel(ctx, req.ProviderID, id, req.ClaimToken)
	})
	if err != nil || got.State != domain.RunAborted || got.NativeSessionID != "saved" || got.AcceptedAt == nil || got.FinishedAt == nil || got.Process != id {
		t.Fatalf("cancel receipt=%+v err=%v", got, err)
	}
}

func TestNonInteractiveResumeCancelledBeforeInput(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 8*time.Second)
	defer stop()
	w, dir := startNonInteractiveFixture(t, ctx, "cancel-before-input")
	defer w.finish(nil)
	if !awaitFixture(ctx, dir, "cancel-ready") {
		t.Fatal("adapter did not start")
	}
	cancel := make(chan struct{})
	close(cancel)
	req := domain.RunRequest{Prompt: "unsent", NativeSessionID: "saved"}
	got, err := runNonInteractive(w, req, cancel, &activitySink{})
	if err != nil || got.state != domain.RunAborted || got.accepted || got.nativeSessionID != "" {
		t.Fatalf("cancel state=%s accepted=%t session=%q err=%v", got.state, got.accepted, got.nativeSessionID, err)
	}
}

func TestNonInteractiveRequiresSessionConfirmation(t *testing.T) {
	for _, tc := range []struct {
		name, operation, reply string
	}{
		{"missing", "resume", `{"version":1,"status":"succeeded","text":"answer"}`},
		{"wrong", "resume", `{"version":1,"status":"succeeded","native_session_id":"other","text":"answer"}`},
		{"duplicate", "resume", `{"version":1,"status":"succeeded","native_session_id":"other","native_session_id":"saved"}`},
		{"null", "new", `{"version":1,"status":"succeeded","native_session_id":null}`},
		{"blank", "new", `{"version":1,"status":"succeeded","native_session_id":""}`},
		{"secret", "new", "secret"},
		{"compact-as-chat", "resume", `{"version":1,"status":"compacted","native_session_id":"saved"}`},
		{"chat-as-compact", "compact", `{"version":1,"status":"succeeded","native_session_id":"saved","text":"answer"}`},
		{"compact-missing", "compact", `{"version":1,"status":"compacted"}`},
		{"compact-wrong", "compact", `{"version":1,"status":"compacted","native_session_id":"other"}`},
		{"compact-lost", "compact", "disconnect"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, req := nonInteractiveSessionFixture(t, tc.reply)
			if tc.operation != "new" {
				req.NativeSessionID, req.Prompt = "saved", "continue"
			}
			if tc.operation == "compact" {
				req.ClaimToken = ""
				got, err := r.Compact(t.Context(), req)
				if err == nil || got.State != domain.CompactionRequested || got.NativeSessionID != "saved" || got.Provider != nil {
					t.Fatalf("unconfirmed compaction receipt=%+v err=%v", got, err)
				}
			} else {
				got, err := r.Run(t.Context(), req, func(e domain.ProviderEvent) error {
					if e.AcceptedAt != nil || e.NativeSessionID != "" {
						t.Error("unconfirmed session was accepted")
					}
					return nil
				})
				if err == nil || got.State != domain.RunUnknown || got.AcceptedAt != nil || got.NativeSessionID != "" || got.Text != "" || got.Provider != nil {
					t.Fatalf("unconfirmed session state=%s accepted=%t err=%v", got.State, got.AcceptedAt != nil, err)
				}
			}
			if _, err := os.Stat(filepath.Join(req.CWD, "received")); err != nil {
				t.Fatalf("request was not delivered: %v", err)
			}
		})
	}
}
