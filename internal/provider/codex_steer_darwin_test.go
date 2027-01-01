package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

const darwinOrdinaryFixtureReply = "Darwin ordinary Codex synthetic response"
const darwinOrdinaryTestModel = "gpt-5.5"

func TestCodexSteerFollowsLatestProbe(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	p := newCodexDriver(map[string]string{"codex": fixture(t, "codex", "probe-steer")}, t.TempDir())
	defer p.Close()
	req := domain.RunRequest{ProviderID: "codex", CWD: t.TempDir(), SessionID: "steer", ClaimToken: "claim", Prompt: "only new input"}
	for _, flag := range []string{"1", "0"} {
		t.Setenv("AW_TEST_STEER", flag)
		want := flag == "1"
		status, err := p.Probe(t.Context())
		if err != nil || !status.ObservedCapabilities.Resume || status.ObservedCapabilities.AppendInput != want {
			t.Fatalf("steer probe = %+v, %v", status, err)
		}
		accepted := false
		r, err := p.Run(t.Context(), req, func(event domain.ProviderEvent) error {
			if event.AcceptedAt != nil {
				accepted = true
				target, ok := p.ActiveSteerTarget(req.SessionID, req.ClaimToken)
				if ok != want || ok && target.Selection != status.Selection() {
					t.Errorf("active steer target = %+v, available = %v, want %v", target, ok, want)
				}
			}
			return nil
		})
		if err != nil || !accepted || r.State != domain.RunSucceeded {
			t.Fatalf("run after probe = %+v, %v", r, err)
		}
	}
}

func TestInstalledCodexSteer(t *testing.T) {
	executable := os.Getenv("AW_NATIVE_CODEX_EXECUTABLE")
	if executable == "" {
		t.Skip("AW_NATIVE_CODEX_EXECUTABLE is required for the installed CLI test")
	}
	path, err := filepath.EvalSymlinks(executable)
	if err != nil {
		t.Fatal(err)
	}
	binding := inspectExecutable("codex", path)
	if binding == nil {
		t.Fatal("could not bind the installed Codex fixture")
	}
	binding.selection.Transport = "app-server"
	binding.selection.ExecutableIdentity = binding.identity("")
	if binding.selection.Version != "0.172.0" {
		t.Fatalf("fixture executable version = %q, want 0.172.0", binding.selection.Version)
	}

	for _, name := range []string{"matching-receipt", "lost-receipt", "single-use"} {
		t.Run(name, func(t *testing.T) {
			lostReceipt := name == "lost-receipt"
			ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
			root := canonicalPath(t.TempDir())
			host := filepath.Join(root, "host")
			if err := os.Mkdir(host, 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("GIT_ALLOW_PROTOCOL", "file")
			t.Setenv("CODEX_HOME", host)
			const token = "sk-synthetic-ordinary-codex-steer"
			if err := os.WriteFile(filepath.Join(host, "auth.json"), []byte(`{"OPENAI_API_KEY":"`+token+`"}`), 0600); err != nil {
				t.Fatal(err)
			}
			modelContact := make(chan struct{})
			finishModel := make(chan struct{})
			model := darwinCodexSteerModel(t, ctx, token, modelContact, finishModel)
			defer model.Close()
			t.Setenv("HOME", root)
			t.Setenv("AW_SYNTHETIC_KEY", token)
			config := fmt.Sprintf(`model_provider="fixture"
model="gpt-5.5"
approval_policy="on-request"
sandbox_mode="workspace-write"
[features]
plugins=false
[model_providers.fixture]
name="fixture"
base_url="%s/v1"
wire_api="responses"
env_key="AW_SYNTHETIC_KEY"
`, model.URL)
			if err := os.WriteFile(filepath.Join(host, "config.toml"), []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			defer cancel()

			req := domain.RunRequest{
				ProviderID: "codex", CWD: root, SessionID: "steer-fixture", ClaimToken: "steer-fixture-claim",
				Model: darwinOrdinaryTestModel, Prompt: "Test the synthetic first input", SingleUse: name == "single-use",
			}
			probe, stopProbe := startDarwinSteerFixture(t, ctx, binding, root, req)
			challenge := codexProtocol{w: probe}
			if err := challenge.initialize(); err != nil {
				t.Fatal(err)
			}
			binding.capabilities.AppendInput = probeCodexSteer(&challenge)
			stopProbe()
			server, stopServer := startDarwinSteerFixture(t, ctx, binding, root, req)
			steering := newCodexSteering(binding, req, false)
			if steering == nil {
				t.Fatal("ordinary verified executable is not steerable")
			}
			owner := newCodexDriver(map[string]string{"codex": path}, root)
			owner.sessions[req.SessionID] = &sessionWorker[codexProtocol]{active: &sessionTurn[codexProtocol]{steering: steering, claim: newProcessClaim(req.ClaimToken)}}
			registry := NewDriverRegistry()
			if err := registry.Register(owner); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = registry.Close() })

			filterCtx, stopFilter := context.WithCancel(ctx)
			defer stopFilter()
			transport, dropped := server, (<-chan string)(nil)
			if lostReceipt {
				transport, dropped = dropNativeSteerResponse(filterCtx, server)
			}
			protocol := codexProtocol{w: transport, steering: steering}
			req.CWD = server.command.Dir
			initialAccepted := make(chan struct{})
			runDone := make(chan error, 1)
			var runReceipt domain.ExecutionReceipt
			go func() {
				runDone <- runCodex(&protocol, req, &runReceipt, func(event domain.ProviderEvent) error {
					if event.AcceptedAt != nil {
						close(initialAccepted)
					}
					return nil
				}, false, false)
			}()

			for _, ready := range []<-chan struct{}{initialAccepted, modelContact} {
				select {
				case <-ready:
				case err := <-runDone:
					t.Fatalf("turn ended before steering was ready: %v", err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}

			target, ok := registry.ActiveSteerTarget(req.SessionID, req.ClaimToken)
			if !ok || target.NativeSessionID == "" || target.NativeTurnID == "" {
				t.Fatalf("no bound native steer target: %+v", target)
			}
			if _, ok := registry.ActiveSteerTarget(req.SessionID, "unrelated-claim"); ok {
				t.Fatal("another claim can read the steer target")
			}
			stale := domain.SteerRequest{
				SessionID: req.SessionID, ClaimToken: req.ClaimToken, MessageID: "fixture-stale",
				Target: domain.SteerTarget{NativeSessionID: target.NativeSessionID, NativeTurnID: "unrelated-turn"},
				Text:   "This stale supplement must not reach the model",
			}
			if got := registry.Steer(ctx, stale); got.Outcome != domain.SteerRejected {
				t.Fatalf("stale target receipt = %+v", got)
			}

			input := domain.SteerRequest{
				SessionID: req.SessionID, ClaimToken: req.ClaimToken, MessageID: "fixture-supplement",
				Target: target, Text: "Test the synthetic supplement",
			}
			got := registry.Steer(ctx, input)
			if lostReceipt {
				select {
				case nativeTurn := <-dropped:
					if nativeTurn != target.NativeTurnID || got.Outcome != domain.SteerUnknown {
						t.Fatalf("lost response: native turn=%q target=%q platform receipt=%+v", nativeTurn, target.NativeTurnID, got)
					}
					t.Logf("native accepted %s; dropped reply leaves the submission unknown", nativeTurn)
				case <-ctx.Done():
					t.Fatal("fixture failed to drop a matching native response")
				}
			} else {
				want := domain.SteerReceipt{Outcome: domain.SteerAccepted, NativeTurnID: target.NativeTurnID}
				if got != want {
					t.Fatalf("matching target receipt = %+v, want %+v", got, want)
				}
				t.Logf("native accepted %s with a matching turn ID", got.NativeTurnID)
			}
			missing := input
			missing.MessageID = "fixture-missing"
			if got := registry.ReconcileSteer(ctx, missing); got.Outcome != domain.SteerUnknown {
				t.Fatalf("missing native history became a false receipt: %+v", got)
			}
			close(finishModel)
			if err := <-runDone; err != nil || runReceipt.State != domain.RunSucceeded || runReceipt.Text != darwinOrdinaryFixtureReply {
				t.Fatalf("running turn interrupted by steering: state=%q text=%q err=%v", runReceipt.State, runReceipt.Text, err)
			}
			if _, ok := registry.ActiveSteerTarget(req.SessionID, req.ClaimToken); ok {
				t.Fatal("finished turn remains steerable")
			}
			if got := registry.Steer(ctx, input); got.Outcome != domain.SteerRejected {
				t.Fatalf("finished turn receipt = %+v", got)
			}

			native, err := protocol.callResponse("turn/steer", map[string]any{
				"threadId": target.NativeSessionID, "expectedTurnId": target.NativeTurnID,
				"clientUserMessageId": "fixture-ended", "input": codexTextInput("Child input for a finished turn"),
			}, nil)
			if err != nil || codexSteerReceipt(native, target.NativeTurnID).Outcome != domain.SteerRejected {
				t.Fatalf("app-server did not reject a finished turn: result=%s error=%s transport=%v", native.Result, native.Error, err)
			}
			t.Logf("native rejected finished turn: %s", native.Error)

			stopFilter()
			stopServer()
			cold := newCodexDriver(map[string]string{"codex": path}, root)
			cold.beginExecutableProbe()
			cold.rememberExecutable(binding)
			if got := cold.ReconcileSteer(ctx, input); got.Outcome != domain.SteerAccepted {
				t.Fatalf("a cold app-server did not return exactly one bound input: %+v", got)
			}
			wrongTurn := input
			wrongTurn.Target.NativeTurnID = "other-native-turn"
			if got := cold.ReconcileSteer(ctx, wrongTurn); got.Outcome != domain.SteerUnknown {
				t.Fatalf("another native turn reconciled an input: %+v", got)
			}
			wrongBinding := input
			wrongBinding.Target.Selection.ExecutableIdentity = "different-installation"
			if got := cold.ReconcileSteer(ctx, wrongBinding); got.Outcome != domain.SteerUnknown {
				t.Fatalf("another executable identity reconciled an input: %+v", got)
			}
			for _, id := range []domain.ID{"fixture-ended", "fixture-stale"} {
				probe := input
				probe.MessageID = id
				if got := cold.ReconcileSteer(ctx, probe); got.Outcome != domain.SteerUnknown {
					t.Fatalf("unaccepted input %q appears in native history: %+v", id, got)
				}
			}
			t.Logf("cold history contains exactly one input %s on target turn %s", input.MessageID, target.NativeTurnID)
		})
	}
}

func startDarwinSteerFixture(t *testing.T, ctx context.Context, binding *executableBinding, root string, req domain.RunRequest) (*wire, func()) {
	t.Helper()
	cmd, err := codexCommand(binding.selection.Path, t.TempDir(), root, req)
	if err != nil {
		t.Fatal(err)
	}
	w, err := startWire(ctx, cmd, func(domain.ProviderEvent) error { return nil })
	if err != nil {

		t.Fatal(err)
	}
	stop := sync.OnceFunc(func() {
		_, absent, wireErr := w.finish(nil)
		if wireErr != nil || !absent {
			t.Errorf("fixture did not drain the native process group: absent=%t wire=%v launch=%v", absent, wireErr, err)
		}
	})
	t.Cleanup(stop)
	return w, stop
}

func dropNativeSteerResponse(ctx context.Context, w *wire) (*wire, <-chan string) {
	frames := make(chan json.RawMessage)
	dropped := make(chan string, 1)
	go func() {
		defer close(frames)
		for {
			select {
			case <-ctx.Done():
				return
			case raw, ok := <-w.incoming:
				if !ok {
					return
				}
				var frame struct {
					Result struct{ TurnID string }
				}
				if json.Unmarshal(raw, &frame) == nil && frame.Result.TurnID != "" {
					select {
					case dropped <- frame.Result.TurnID:
						continue
					default:
					}
				}
				select {
				case frames <- raw:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return &wire{ctx: w.ctx, input: w.input, incoming: frames}, dropped
}

func darwinCodexSteerModel(t *testing.T, ctx context.Context, token string, contacted chan<- struct{}, finish <-chan struct{}) *httptest.Server {
	t.Helper()
	var calls atomic.Int32
	model := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusUpgradeRequired)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unexpected synthetic request", http.StatusForbidden)
			t.Error("unexpected synthetic model request")
			return
		}
		call := calls.Add(1)
		id := fmt.Sprintf("steer-fixture-response-%d", call)
		if call == 1 {
			close(contacted)
			select {
			case <-finish:
			case <-ctx.Done():
				return
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []map[string]any{
			{"type": "response.created", "response": map[string]any{"id": id}},
			{"type": "response.output_item.done", "item": map[string]any{
				"type": "message", "id": id + "-item", "role": "assistant",
				"content": []map[string]string{{"type": "output_text", "text": darwinOrdinaryFixtureReply}},
			}},
			{"type": "response.completed", "response": map[string]any{"id": id, "usage": map[string]int{
				"input_tokens": 1, "output_tokens": 1, "total_tokens": 2,
			}}},
		} {
			data, _ := json.Marshal(event)
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], data)
		}
	}))
	model.Start()
	return model
}

func TestCodexSteerSingleUseTurn(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("AW_TEST_STEER", "1")
	registry := testRegistry(t, map[string]string{"codex": fixture(t, "codex", "probe-steer")}, t.TempDir())
	probe, err := registry.ProbeProvider(t.Context(), "codex")
	if err != nil || !probe.ObservedCapabilities.AppendInput {
		t.Fatalf("probe: %v", err)
	}
	req := domain.RunRequest{ProviderID: "codex", SessionID: "single-use", CWD: t.TempDir(), ClaimToken: "claim", Prompt: "only new input", SingleUse: true}
	var active bool
	result, err := registry.Run(t.Context(), req, func(ev domain.ProviderEvent) error {
		if ev.AcceptedAt != nil {
			target, ok := registry.ActiveSteerTarget(req.SessionID, req.ClaimToken)
			active = ok && target.NativeTurnID == "turn-1" && target.Selection == probe.Selection()
		}
		return nil
	})
	if err != nil || result.State != domain.RunSucceeded || !active {
		t.Fatalf("single-use steering available=%t state=%s err=%v", active, result.State, err)
	}
}
