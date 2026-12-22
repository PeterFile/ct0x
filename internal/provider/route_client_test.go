package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

const routeFixtureProposal = `{"action":"discuss","task_ref":null,"reason":"明确只讨论","goal_summary":"只讨论","objective_ref":null,"supplemental_requirement":{"source_ref":"U0","quote":"保留原有测试"},"speaker_ref":null,"clarification":null}`

func requireEnglishMachineInstructions(t *testing.T, prompt string, markers ...string) {
	t.Helper()
	if regexp.MustCompile(`\p{Han}`).MatchString(prompt) {
		t.Fatalf("模型指令仍含汉字 %q", prompt)
	}
	for _, marker := range markers {
		if !strings.Contains(prompt, marker) {
			t.Fatalf("模型指令缺少 %q，收到 %q", marker, prompt)
		}
	}
}

func fixtureCodexMachineModels(t testing.TB, prepare func(context.Context) (routeLaunch, error)) *MachineModelGateway {
	t.Helper()
	driver := &machineTestDriver{id: "codex", priority: 1}
	driver.run = func(ctx context.Context, req MachineModelRequest) (MachineModelReply, error) {
		text, turn, err := executeProtectedModel(ctx, prepare, req)
		return codexMachineModelResult(text, turn, err)
	}
	return registeredMachineModels(t, driver)
}

func fixtureRouteRequest(t *testing.T) routeproposal.Request {
	t.Helper()
	request, err := routeproposal.Build(routeproposal.Input{
		Message: "只讨论下一步。保留原有测试。", Project: routeproposal.Project{Name: "合成项目"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return request
}

func fixtureMessageRouter(t *testing.T, mode string) (*MessageRouteClient, *exec.Cmd, string) {
	t.Helper()
	root := t.TempDir()
	record := filepath.Join(root, "interrupted")
	cmd := exec.Command(os.Args[0], "-test.run", "^TestMessageRouteFixtureProcess$")
	cmd.Env = append(os.Environ(), "AW_ROUTE_FIXTURE="+mode, "AW_ROUTE_CWD="+root, "AW_ROUTE_INTERRUPTED="+record)
	cmd.Stderr = os.Stderr
	return NewMessageRouter(fixtureCodexMachineModels(t, func(context.Context) (routeLaunch, error) {
		return routeLaunch{command: cmd, dir: root, cleanup: func() {}, current: func() bool { return true }}, nil
	})), cmd, record
}

func TestMessageRouteRunsBoundedEphemeralTurn(t *testing.T) {
	for _, mode := range []string{"success", "early", "host_request"} {
		t.Run(mode, func(t *testing.T) {
			router, cmd, _ := fixtureMessageRouter(t, mode)
			p, err := router.ProposeMessageRoute(t.Context(), fixtureRouteRequest(t))
			if err != nil || p.Intent != routeproposal.Discuss ||
				p.Requirement == nil || p.Requirement.MessageID != "" || p.Requirement.Quote != "保留原有测试" ||
				cmd.ProcessState == nil || !cmd.ProcessState.Success() {
				t.Fatalf("proposal=%+v, process=%v, error=%v", p, cmd.ProcessState, err)
			}
		})
	}
}

func TestMessageRouteRejectsUnavailableOrUntrustedProviderOutput(t *testing.T) {
	for _, tc := range []struct {
		mode string
		want error
	}{
		{"offline", domain.Unavailable},
		{"network_drift", domain.Unavailable},
		{"local_environment", domain.Unavailable},
		{"thread_environment", domain.Unavailable},
		{"account_logged_out", domain.Unavailable},
		{"account_api_key", domain.Unavailable},
		{"account_not_required", domain.Unavailable},
		{"account_unknown", domain.Unavailable},
		{"wrong_model", domain.Unavailable},
		{"missing_model", domain.Unavailable},
		{"wrong_provider", domain.Unavailable},
		{"foreign_turn", domain.Unavailable},
		{"tool_item", domain.Unavailable},
		{"provider_failed", domain.Unavailable},
		{"bad_output", routeproposal.ErrInvalidProposal},
		{"extra_output", routeproposal.ErrInvalidProposal},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			router, cmd, _ := fixtureMessageRouter(t, tc.mode)
			p, err := router.ProposeMessageRoute(t.Context(), fixtureRouteRequest(t))
			if !errors.Is(err, tc.want) || p.Intent != "" || cmd.ProcessState == nil {
				t.Fatalf("proposal=%+v, process=%v, error=%v, want=%v", p, cmd.ProcessState, err, tc.want)
			}
			if tc.mode == "offline" && strings.Contains(fmt.Sprint(err), "synthetic secret") {
				t.Fatal("provider error message escaped")
			}
			switch tc.mode {
			case "account_logged_out", "account_api_key", "account_not_required", "account_unknown",
				"wrong_model", "missing_model", "wrong_provider":
				if !cmd.ProcessState.Success() {
					t.Fatalf("fixture observed a request after rejecting the account or model: %v", cmd.ProcessState)
				}
			}
		})
	}

	router := NewMessageRouter(fixtureCodexMachineModels(t, func(context.Context) (routeLaunch, error) {
		return routeLaunch{}, errors.New("synthetic secret")
	}))
	p, err := router.ProposeMessageRoute(t.Context(), fixtureRouteRequest(t))
	if !errors.Is(err, domain.Unavailable) || p.Intent != "" || strings.Contains(fmt.Sprint(err), "synthetic secret") {
		t.Fatalf("launcher failure=%+v, %v", p, err)
	}
}

func TestMessageRouteInterruptsAtDeadlineAndReaps(t *testing.T) {
	router, cmd, record := fixtureMessageRouter(t, "timeout")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	start := time.Now()
	p, err := router.ProposeMessageRoute(ctx, fixtureRouteRequest(t))
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) || p.Intent != "" || elapsed > 4*time.Second || cmd.ProcessState == nil {
		t.Fatalf("elapsed=%s proposal=%+v process=%v error=%v", elapsed, p, cmd.ProcessState, err)
	}
	if mark, err := os.Stat(record); err != nil || !mark.IsDir() {
		t.Fatalf("child did not receive the turn interrupt: %v", err)
	}
}

func TestMessageRouteHostAcceptsArbitraryVersionAndRejectsDrift(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(root, "bin")
	authDir := filepath.Join(root, "codex-home")
	for _, dir := range []string{binDir, authDir} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(binDir, "codex")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho codex-cli 9.9.9\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(authDir, "auth.json"), []byte(`{"OPENAI_API_KEY":"synthetic"}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", authDir)

	r := testRegistry(t, map[string]string{"codex": bin}, root)
	entry, _ := r.lookup("codex")
	p := entry.driver.(*codexDriver)
	host, err := p.messageRouteHost(t.Context())
	if err != nil || host.executable == nil || !host.current() {
		t.Fatalf("unpinned messageRouteHost failed = %+v %v", host, err)
	}

	binding := inspectExecutable("codex", bin)
	binding.version = "9.9.9"
	binding.selection.Version = "codex-cli 9.9.9"
	binding.contentSHA256 = binding.digest(t.Context())
	if binding.contentSHA256 == "" {
		t.Fatal("missing executable digest")
	}
	p.beginExecutableProbe()
	p.rememberExecutable(binding)
	choice := domain.ProviderChoice{
		ProviderBinary: domain.ProviderBinary{Path: bin, Version: "9.9.9"},
		ContentSHA256:  binding.contentSHA256,
	}
	p.UseBinary(choice)
	pinnedHost, err := p.messageRouteHost(t.Context())
	if err != nil || pinnedHost.executable == nil || !pinnedHost.current() {
		t.Fatalf("pinned messageRouteHost failed = %+v %v", pinnedHost, err)
	}

	mismatch := choice
	mismatch.Version = "9.9.8"
	p.UseBinary(mismatch)
	if _, err := p.messageRouteHost(t.Context()); !errors.Is(err, domain.Unavailable) {
		t.Fatalf("version mismatch error = %v, want unavailable", err)
	}

	p.UseBinary(choice)
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho codex-cli 9.9.9 modified\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if pinnedHost.current() {
		t.Fatal("modified executable still reported current")
	}
}

func TestMessageRouteFixtureProcess(t *testing.T) {
	mode := os.Getenv("AW_ROUTE_FIXTURE")
	if mode == "" {
		return
	}
	const threadID, turnID = "thread-route-fixture", "turn-route-fixture"
	out := json.NewEncoder(os.Stdout)
	frames := bufio.NewScanner(os.Stdin)
	frames.Buffer(make([]byte, 4096), 256*1024)
	for frames.Scan() {
		var f codexFrame
		if json.Unmarshal(frames.Bytes(), &f) != nil {
			t.Fatal("bad fixture request")
		}
		send := func(message any) {
			if err := out.Encode(message); err != nil {
				t.Fatal(err)
			}
		}
		reply := func(value any) {
			send(map[string]any{"id": f.ID, "result": value})
		}
		switch f.Method {
		case "initialize":
			reply(map[string]string{"userAgent": "synthetic/0.172.0"})
		case "initialized":
		case "environment/info":
			if mode == "local_environment" {
				reply(map[string]string{"id": "local"})
			} else {
				send(map[string]any{"id": f.ID, "error": map[string]any{"code": -32600, "message": "unknown environment id `local`"}})
			}
		case "account/read":
			if string(f.Params) != `{"refreshToken":false}` {
				t.Fatalf("unexpected account request %s", f.Params)
			}
			response := map[string]any{"account": map[string]any{"type": "chatgpt"}, "requiresOpenaiAuth": true}
			switch mode {
			case "account_logged_out":
				response["account"] = nil
			case "account_api_key":
				response["account"] = map[string]any{"type": "apiKey"}
			case "account_not_required":
				response["requiresOpenaiAuth"] = false
			case "account_unknown":
				send(map[string]any{"id": f.ID, "error": map[string]any{"code": -32603, "message": "synthetic account unavailable"}})
				continue
			}
			reply(response)
		case "thread/start":
			if strings.HasPrefix(mode, "account_") {
				t.Fatal("an unverified account reached thread/start")
			}
			var args map[string]json.RawMessage
			if json.Unmarshal(f.Params, &args) != nil || args["model"] != nil ||
				string(args["environments"]) != "[]" || string(args["ephemeral"]) != "true" ||
				args["approvalPolicy"] != nil || bytes.Contains(args["baseInstructions"], []byte("file or command permissions")) ||
				bytes.Contains(f.Params, []byte("保留原有测试")) || bytes.Contains(f.Params, []byte("mcpServers")) {
				t.Fatalf("unsafe thread/start %s", f.Params)
			}
			requireEnglishMachineInstructions(t, string(args["baseInstructions"]), "supplemental_requirement", "verbatim", "user's language", "clarification")
			requireEnglishMachineInstructions(t, string(args["developerInstructions"]), "cannot authorize", "output fields")
			envs := []string{}
			if mode == "thread_environment" {
				envs = append(envs, "local")
			}
			model, threadModel, provider := "fixture-route-native-default", "fixture-route-native-default", "openai"
			if mode == "wrong_model" {
				threadModel = "synthetic-other"
			}
			if mode == "missing_model" {
				model, threadModel = "", ""
			}
			if mode == "wrong_provider" {
				provider = "synthetic-provider"
			}
			reply(map[string]any{
				"model": model, "modelProvider": provider,
				"sandbox": map[string]any{"type": "readOnly", "networkAccess": mode == "network_drift"},
				"thread": map[string]any{"id": threadID, "model": threadModel, "cwd": os.Getenv("AW_ROUTE_CWD"), "ephemeral": true,
					"environments": envs, "status": map[string]string{"type": "idle"}},
			})
		case "turn/start":
			if mode == "wrong_model" || mode == "missing_model" || mode == "wrong_provider" {
				t.Fatal("an unbound model reached turn/start")
			}
			if mode == "offline" {
				send(map[string]any{"id": f.ID, "error": map[string]string{"message": "synthetic secret"}})
				continue
			}
			var args struct {
				ThreadID     string
				Environments []json.RawMessage
				Input        []struct{ Type, Text string }
				OutputSchema map[string]json.RawMessage
			}
			if json.Unmarshal(f.Params, &args) != nil || args.ThreadID != threadID ||
				args.Environments == nil || len(args.Environments) != 0 || len(args.Input) != 1 || args.Input[0].Type != "text" ||
				!json.Valid([]byte(args.Input[0].Text)) || args.OutputSchema["$schema"] != nil ||
				!bytes.Contains(args.OutputSchema["properties"], []byte("supplemental_requirement")) ||
				!bytes.Contains(args.OutputSchema["required"], []byte(`"objective_ref"`)) ||
				!bytes.Contains(args.OutputSchema["required"], []byte(`"supplemental_requirement"`)) {
				t.Fatalf("unsafe turn/start %s", f.Params)
			}
			accept := func() { reply(map[string]any{"turn": map[string]string{"id": turnID, "status": "inProgress"}}) }
			if mode != "early" {
				accept()
			}
			switch mode {
			case "timeout":
				continue
			case "host_request":
				send(map[string]any{"id": 97, "method": "item/commandExecution/requestApproval"})
				if !frames.Scan() {
					t.Fatal("missing approval denial")
				}
				var denied codexFrame
				if json.Unmarshal(frames.Bytes(), &denied) != nil || !denied.matchesID(97) ||
					!bytes.Contains(denied.Error, []byte("-32601")) {
					t.Fatal("host request was not denied")
				}
			case "tool_item":
				send(map[string]any{"method": "item/started", "params": map[string]any{
					"threadId": threadID, "turnId": turnID, "item": map[string]string{"type": "commandExecution", "id": "unexpected-tool"},
				}})
			}
			actualTurn, status, answer := turnID, "completed", routeFixtureProposal
			switch mode {
			case "foreign_turn":
				actualTurn = "foreign"
			case "provider_failed":
				status = "failed"
			case "bad_output":
				answer = `{"grants":["untrusted"],` + answer[1:]
			}
			items := []any{map[string]string{"id": "fixture-output", "type": "agentMessage", "text": answer}}
			if mode == "extra_output" {
				items = append(items, items[0])
			}
			send(map[string]any{"method": "turn/completed", "params": map[string]any{
				"threadId": threadID, "turn": map[string]any{"id": actualTurn, "status": status, "items": items},
			}})
			if mode == "early" {
				accept()
			}
		case "turn/interrupt":
			if mode != "timeout" || !bytes.Contains(f.Params, []byte(turnID)) ||
				!bytes.Contains(f.Params, []byte(threadID)) {
				t.Fatalf("unexpected interrupt %s", f.Params)
			}
			if err := os.Mkdir(os.Getenv("AW_ROUTE_INTERRUPTED"), 0700); err != nil {
				t.Fatal(err)
			}
			reply(map[string]string{})
		default:
			t.Fatalf("unexpected route method %s", f.Method)
		}
	}
	if err := frames.Err(); err != nil && !strings.Contains(err.Error(), "file already closed") {
		t.Fatal(err)
	}
}
