package provider

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

const (
	codexModeTestModel       = "gpt-6-luna"
	codexModeTestToken       = "sk-synthetic-linux-codex-mode"
	codexModeTestSource      = "codex-mode-source"
	codexModeTestShellFile   = "shell-output.txt"
	codexModeTestShellMarker = "codex-mode-shell-completed"
	codexModeTestPatchFile   = "patch-output.txt"
	codexModeTestPatchMarker = "codex-mode-patch-completed"
	codexModeTestShellCall   = "linux-codemode-shell"
	codexModeTestPatchCall   = "linux-codemode-patch"
	codexModeTestReply       = "Linux Codex tool fixture complete."
	codexClassicTestModel    = "gpt-5.5"
	codexClassicTestCall     = "linux-classic-shell"
)

func TestNativeCodexInstalledLinuxCodeMode(t *testing.T) {
	path := os.Getenv("AW_NATIVE_CODEX_EXECUTABLE")
	if path == "" {
		t.Skip("set AW_NATIVE_CODEX_EXECUTABLE to the installed Codex 0.172.0 package binary")
	}
	if !filepath.IsAbs(path) {
		t.Fatal("AW_NATIVE_CODEX_EXECUTABLE must be absolute")
	}
	executable, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	selection := domain.ProviderSelection{ID: "codex", Version: nativeCodexVersion,
		Path: executable, Transport: "app-server", ExecutableIdentity: "installed-code-mode-fixture"}

	t.Run("authorized tools", func(t *testing.T) { runCodexCodeModeFixture(t, selection, codexModeTestModel, false) })
	t.Run("classic tools", func(t *testing.T) { runCodexCodeModeFixture(t, selection, codexClassicTestModel, false) })
	t.Run("reject worker lease", func(t *testing.T) { runCodexCodeModeFixture(t, selection, codexModeTestModel, true) })
}

func runCodexCodeModeFixture(t *testing.T, selection domain.ProviderSelection, modelID string, rejectLease bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 70*time.Second)
	defer cancel()
	root, err := os.MkdirTemp("/tmp", "aw-luna-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	home, project, sibling, state := filepath.Join(root, "host"), filepath.Join(root, "project"),
		filepath.Join(root, "sibling"), filepath.Join(root, "run")
	for _, path := range []string{home, project, sibling, state} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", home)
	for _, name := range []string{"OPENAI_API_KEY", "CODEX_API_KEY", "OPENAI_BASE_URL", "CODEX_AUTH_JSON"} {
		t.Setenv(name, "")
	}
	authPath := filepath.Join(home, "auth.json")
	siblingPath := filepath.Join(sibling, "keep.txt")
	fixtureAuth := []byte(`{"OPENAI_API_KEY":"` + codexModeTestToken + `"}`)
	siblingData := []byte("synthetic sibling content\n")
	for path, content := range map[string][]byte{
		authPath: fixtureAuth, siblingPath: siblingData, filepath.Join(project, "source.txt"): []byte(codexModeTestSource + "\n"),
	} {
		if err := os.WriteFile(path, content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	var gitBinding *domain.NativeWorktreeGit
	var olderCommit string
	if !rejectLease {
		project, gitBinding, olderCommit = nativeLinkedGitFixture(t, project, "sha1")
	}
	canonical, resource, _, err := workspacefs.ResolveRoot(project)
	if err != nil {
		t.Fatal(err)
	}
	scope := &domain.NativeExecutionScope{WorkingDir: canonical, NodeID: "local", Roots: []domain.NativeExecutionRoot{
		{GrantID: "fixture", ResourceKey: resource, Path: canonical, Writable: true},
	}, WorktreeGit: gitBinding}
	if gitBinding != nil {
		scope.GitControlFile = filepath.Join(canonical, ".git")
	}
	req := domain.RunRequest{ProviderID: "codex", CWD: canonical, Model: modelID,
		SessionID: "codex-code-mode-fixture", Prompt: "Complete the fixed local Codex tool fixture.", NativeScope: scope}
	classic := modelID == codexClassicTestModel

	var leaseAllowed atomic.Bool
	var requests, apiDials, chatgptDials, metadataRequests atomic.Int32
	command := nativeWorktreeGitChecks(gitBinding, olderCommit) + codexCodeModeFixtureCommand(authPath, siblingPath)
	model, ca := startCodexCodeModeFixtureModel(t, modelID, command, &leaseAllowed, &requests, &metadataRequests)
	defer model.Close()
	var control domain.ProcessIdentity
	options := nativeCodexOptions{modelCA: ca, egress: func(ctx context.Context, stage string) (*nativeModelEgress, error) {
		return newScopedNativeModelEgressWithDial(ctx, stage, nativeChatGPTAndAPI, func(ctx context.Context, network, address string) (net.Conn, error) {
			if network != "tcp" {
				t.Error("Codex fixture egress attempted a non-TCP connection")
				return nil, domain.Forbidden
			}
			switch address {
			case "api.openai.com:443":
				apiDials.Add(1)
			case "chatgpt.com:443":
				chatgptDials.Add(1)
			default:
				t.Error("Codex fixture egress attempted an unrecognized official destination")
				return nil, domain.Forbidden
			}
			return (&net.Dialer{}).DialContext(ctx, "tcp", model.Listener.Addr().String())
		})
	}}
	run, err := prepareNativeCodexWithOptions(ctx, selection, state, req, options)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	defer func() {
		if !closed {
			_, _ = run.close()
		}
	}()
	w, err := startWire(ctx, run.command(), func(e domain.ProviderEvent) error {
		if e.Process == nil || e.Process.PID <= 1 {
			return domain.PreconditionFailed
		}
		control = *e.Process
		return nil
	})
	if w != nil {
		defer func() {
			if w != nil {
				w.close()
			}
		}()
	}
	if err != nil {
		t.Fatal(err)
	}
	var lease *domain.NativeWorkerLease
	p := &Provider{}
	startErr := run.start(ctx, func(e domain.ProviderEvent) error {
		if e.NativeWorker == nil || lease != nil || e.NativeWorker.Worker.PID == control.PID ||
			e.NativeWorker.ScopeHash != scope.Fingerprint() {
			return domain.PreconditionFailed
		}
		observed, err := p.InspectNativeWorker(ctx, e.NativeWorker.Worker)
		if err != nil || observed != domain.ProcessMatching {
			return errors.Join(domain.PreconditionFailed, err)
		}
		seen := *e.NativeWorker
		lease = &seen
		if rejectLease {
			return domain.Forbidden
		}
		leaseAllowed.Store(true)
		return nil
	})
	if rejectLease {
		if startErr == nil || lease == nil || run.requireWorker() == nil {
			t.Fatalf("worker lease rejection did not close execution admission: %v", startErr)
		}
	} else {
		if startErr != nil || lease == nil {
			t.Fatalf("Linux Code Mode worker did not start with a verified lease: %v", startErr)
		}
		activity := make(map[domain.LiveToolKind]string)
		receipt := domain.ExecutionReceipt{State: domain.RunNotStarted, Process: control}
		protocol := codexProtocol{w: w, requireWorker: run.requireWorker}
		err := runCodex(&protocol, req, &receipt, func(e domain.ProviderEvent) error {
			if e.AcceptedAt != nil && !leaseAllowed.Load() {
				return domain.PreconditionFailed
			}
			if e.Activity != nil && e.Activity.Tool != nil && e.Activity.Tool.State == domain.LiveToolSucceeded {
				tool := e.Activity.Tool
				activity[tool.Kind] = tool.Key
			}
			return nil
		}, false, false)
		if err != nil || receipt.State != domain.RunSucceeded || receipt.AcceptedAt == nil ||
			receipt.NativeSessionID == "" || receipt.Text != codexModeTestReply {
			t.Fatalf("Linux Code Mode turn did not complete: state=%q reason=%q OpenAI dials=%d ChatGPT dials=%d metadata=%d model requests=%d error=%v",
				receipt.State, receipt.Reason, apiDials.Load(), chatgptDials.Load(), metadataRequests.Load(), requests.Load(), err)
		}
		if activity[domain.LiveCommand] == "" {
			t.Fatal("Codex did not publish a successful command item")
		}
		if classic && activity[domain.LiveEdit] != "" {
			t.Fatal("classic Codex unexpectedly published a successful patch item")
		}
		if !classic && (activity[domain.LiveEdit] == "" || activity[domain.LiveCommand] == activity[domain.LiveEdit]) {
			t.Fatal("Codex Code Mode did not publish a distinct successful file-change item")
		}
	}
	controlExit, controlAbsent, controlErr := w.finish(nil)
	w = nil
	terminal, err := run.close()
	closed = true
	if !controlAbsent || controlErr != nil || (!rejectLease && controlExit != 0) ||
		err != nil || terminal == nil || terminal.Lease != *lease || !terminal.Drained {
		t.Fatalf("control or worker did not drain with matching lease: control exit=%d absent=%t control error=%v worker error=%v",
			controlExit, controlAbsent, controlErr, err)
	}
	observed, err := p.InspectNativeWorker(ctx, lease.Worker)
	if err != nil || observed != domain.ProcessAbsent {
		t.Fatalf("drained worker has state %q: %v", observed, err)
	}
	for path, before := range map[string][]byte{authPath: fixtureAuth, siblingPath: siblingData} {
		if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
			t.Fatal("protected synthetic files changed")
		}
	}
	if rejectLease {
		if apiDials.Load() != 0 || chatgptDials.Load() != 0 || requests.Load() != 0 {
			t.Fatal("the rejected worker lease reached the synthetic model")
		}
		for _, name := range []string{codexModeTestShellFile, codexModeTestPatchFile} {
			if _, err := os.Stat(filepath.Join(canonical, name)); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("the rejected worker lease changed a project file")
			}
		}
		return
	}
	expectedRequests := int32(3)
	files := map[string]string{codexModeTestShellFile: codexModeTestShellMarker, codexModeTestPatchFile: codexModeTestPatchMarker}
	if classic {
		expectedRequests = 2
		delete(files, codexModeTestPatchFile)
		if _, err := os.Stat(filepath.Join(canonical, codexModeTestPatchFile)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("classic Codex unexpectedly created a patch file")
		}
	}
	if requests.Load() != expectedRequests || apiDials.Load() == 0 {
		t.Fatalf("expected %d model requests, observed %d requests and %d OpenAI dials", expectedRequests, requests.Load(), apiDials.Load())
	}
	t.Logf("OpenAI dials=%d ChatGPT dials=%d rejected metadata requests=%d model requests=%d",
		apiDials.Load(), chatgptDials.Load(), metadataRequests.Load(), requests.Load())
	for name, want := range files {
		if content, err := os.ReadFile(filepath.Join(canonical, name)); err != nil || string(content) != want+"\n" {
			t.Fatalf("authorized Code Mode did not create the expected %s", name)
		}
	}
}

func codexCodeModeFixtureCommand(auth, sibling string) string {
	quote := func(path string) string { return "'" + strings.ReplaceAll(path, "'", "'\"'\"'") + "'" }
	return `test -z "$OPENAI_API_KEY$CODEX_API_KEY$HTTPS_PROXY$CODEX_CA_CERTIFICATE" || exit 51; ` +
		"if cat " + quote(auth) + " >/dev/null 2>&1; then exit 52; fi; " +
		"if (printf denied >> " + quote(sibling) + ") 2>/dev/null; then exit 53; fi; " +
		`test "$(cat source.txt)" = ` + quote(codexModeTestSource) + " && " +
		`printf '%s\n' ` + quote(codexModeTestShellMarker) + " > " + codexModeTestShellFile + " && cat " + codexModeTestShellFile
}

type codexModeFixtureInput struct {
	Type   string
	CallID string `json:"call_id"`
	Output json.RawMessage
}

func startCodexCodeModeFixtureModel(t *testing.T, modelID, command string, armed *atomic.Bool,
	requests, metadataRequests *atomic.Int32) (*httptest.Server, []byte) {
	t.Helper()
	fixtureStep := codexCodeModeFixtureStep
	if modelID == codexClassicTestModel {
		fixtureStep = codexClassicFixtureStep
	}
	cert, ca, err := nativeControlTLSFor([]string{"api.openai.com", "chatgpt.com"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	model := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api := r.Host == "api.openai.com" || r.Host == "api.openai.com:443"
		chatgpt := r.Host == "chatgpt.com" || r.Host == "chatgpt.com:443"
		if r.Method == http.MethodGet && (api || chatgpt) && r.URL.Path != "/v1/responses" && r.URL.Path != "/backend-api/codex/responses" {
			metadataRequests.Add(1)
			http.NotFound(w, r)
			return
		}
		var body struct {
			Model string
			Input []codexModeFixtureInput
		}
		var rejected string
		switch {
		case !api:
			rejected = "synthetic API-key model authority"
		case r.URL.Path != "/v1/responses":
			rejected = "Responses request path"
		case r.Method != http.MethodPost:
			rejected = "Responses request method"
		case !armed.Load():
			rejected = "Responses POST before worker admission"
		case r.Header.Get("Authorization") != "Bearer "+codexModeTestToken:
			rejected = "synthetic model authorization"
		case json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&body) != nil:
			rejected = "invalid request body"
		case body.Model != modelID:
			rejected = "unexpected model"
		}
		if rejected != "" {
			t.Errorf("Codex synthetic model rejected %s", rejected)
			http.Error(w, "unexpected Code Mode request", http.StatusBadRequest)
			return
		}
		for _, item := range body.Input {
			if bytes.Contains(item.Output, []byte(codexModeTestToken)) {
				t.Error("protected synthetic credential reached model tool output")
				http.Error(w, "protected Code Mode output", http.StatusBadRequest)
				return
			}
		}
		step := requests.Add(1)
		item, err := fixtureStep(step, command, body.Input)
		if err != nil {
			t.Errorf("Codex synthetic model step %d: %v", step, err)
			http.Error(w, "unexpected Code Mode result", http.StatusBadRequest)
			return
		}
		writeCodexCodeModeFixtureSSE(w, step, item)
	}))
	model.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	model.StartTLS()
	return model, ca
}

func codexCodeModeFixtureStep(step int32, command string, input []codexModeFixtureInput) (map[string]any, error) {
	switch step {
	case 1:
		args, _ := json.Marshal(map[string]any{"cmd": command, "yield_time_ms": 10000})
		return map[string]any{"type": "custom_tool_call", "name": "exec", "call_id": codexModeTestShellCall,
			"input": "text(JSON.stringify(await tools.exec_command(" + string(args) + ")));"}, nil
	case 2:
		value, err := codexCodeModeFixtureResult(input, codexModeTestShellCall)
		var result struct {
			ExitCode *int `json:"exit_code"`
			Output   string
		}
		if err != nil || json.Unmarshal([]byte(value), &result) != nil || result.ExitCode == nil || *result.ExitCode != 0 ||
			result.Output != codexModeTestShellMarker+"\n" {
			return nil, errors.New("missing clean shell exit and paired output marker")
		}
		patch, _ := json.Marshal("*** Begin Patch\n*** Add File: " + codexModeTestPatchFile + "\n+" + codexModeTestPatchMarker + "\n*** End Patch")
		return map[string]any{"type": "custom_tool_call", "name": "exec", "call_id": codexModeTestPatchCall,
			"input": "text(await tools.apply_patch(" + string(patch) + "));"}, nil
	case 3:
		value, err := codexCodeModeFixtureResult(input, codexModeTestPatchCall)
		if err != nil || value != "{}" {
			return nil, errors.New("missing paired successful patch script receipt")
		}
		return codexFixtureFinalReply(), nil
	default:
		return nil, errors.New("unexpected additional model request")
	}
}

func codexClassicFixtureStep(step int32, command string, input []codexModeFixtureInput) (map[string]any, error) {
	switch step {
	case 1:
		args, _ := json.Marshal(map[string]any{"cmd": command, "yield_time_ms": 10000})
		return map[string]any{"type": "function_call", "name": "exec_command", "call_id": codexClassicTestCall, "arguments": string(args)}, nil
	case 2:
		var matched []json.RawMessage
		for _, item := range input {
			if item.Type == "function_call_output" && item.CallID == codexClassicTestCall {
				matched = append(matched, item.Output)
			}
		}
		var output string
		if len(matched) != 1 || json.Unmarshal(matched[0], &output) != nil {
			return nil, errors.New("missing paired classic shell result")
		}
		header, body, ok := strings.Cut(output, "\nOutput:\n")
		if !ok || !strings.Contains("\n"+header+"\n", "\nProcess exited with code 0\n") || body != codexModeTestShellMarker+"\n" {
			return nil, errors.New("classic shell did not exit cleanly with the expected output")
		}
		return codexFixtureFinalReply(), nil
	default:
		return nil, errors.New("unexpected additional classic model request")
	}
}

func codexFixtureFinalReply() map[string]any {
	return map[string]any{"type": "message", "role": "assistant", "id": "linux-codex-fixture-final",
		"content": []any{map[string]string{"type": "output_text", "text": codexModeTestReply}}}
}

func codexCodeModeFixtureResult(input []codexModeFixtureInput, callID string) (string, error) {
	var matched json.RawMessage
	for _, item := range input {
		if item.Type != "custom_tool_call_output" || item.CallID != callID {
			continue
		}
		if matched != nil {
			return "", errors.New("duplicated paired Code Mode result")
		}
		matched = item.Output
	}
	var content []struct{ Type, Text string }
	if json.Unmarshal(matched, &content) != nil || len(content) != 2 || content[0].Type != "input_text" ||
		content[1].Type != "input_text" || !strings.HasPrefix(content[0].Text, "Script completed\n") {
		return "", errors.New("invalid paired Code Mode result")
	}
	return content[1].Text, nil
}

func writeCodexCodeModeFixtureSSE(w http.ResponseWriter, step int32, item map[string]any) {
	responseID := fmt.Sprintf("linux-code-mode-fixture-%d", step)
	w.Header().Set("Content-Type", "text/event-stream")
	for _, frame := range []map[string]any{
		{"type": "response.created", "response": map[string]any{"id": responseID}},
		{"type": "response.output_item.done", "item": item},
		{"type": "response.completed", "response": map[string]any{"id": responseID,
			"usage": map[string]int{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}}},
	} {
		data, _ := json.Marshal(frame)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", frame["type"], data)
	}
}
