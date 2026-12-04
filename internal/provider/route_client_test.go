package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

const routeFixtureProposal = `{"intent":"discuss","topic":{"kind":"timeline","candidate_ref":null,"new_title":null},"goal_summary":"只讨论","objective_ref":null,"acceptance_criterion":{"source_ref":"U0","quote":"全部回归检查通过"},"speaker_refs":[],"workspace_need":"none","clarification":null,"workspace_target":{"kind":"none","root_ref":null},"directory_limit":"no_access"}`

func fixtureRouteRequest(t *testing.T) routeproposal.Request {
	t.Helper()
	request, err := routeproposal.Build(routeproposal.Input{
		Message: "只讨论下一步。验收条件：全部回归检查通过。", Project: routeproposal.Project{Name: "合成项目"},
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
	return &MessageRouteClient{prepare: func(context.Context) (routeLaunch, error) {
		return routeLaunch{command: cmd, dir: root, cleanup: func() {}, current: func() bool { return true }}, nil
	}}, cmd, record
}

func TestMessageRouteRunsBoundedEphemeralTurn(t *testing.T) {
	for _, mode := range []string{"success", "early", "host_request"} {
		t.Run(mode, func(t *testing.T) {
			router, cmd, _ := fixtureMessageRouter(t, mode)
			p, err := router.ProposeMessageRoute(t.Context(), fixtureRouteRequest(t))
			if err != nil || p.Intent != routeproposal.Discuss || p.Workspace.Limit != routeproposal.NoAccess ||
				p.Acceptance == nil || p.Acceptance.MessageID != "" || p.Acceptance.Quote != "全部回归检查通过" ||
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
		{"login_drift", domain.Unavailable},
		{"local_environment", domain.Unavailable},
		{"thread_environment", domain.Unavailable},
		{"wrong_model", domain.Unavailable},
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
		})
	}

	router := &MessageRouteClient{prepare: func(context.Context) (routeLaunch, error) {
		return routeLaunch{}, errors.New("synthetic secret")
	}}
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

func TestMessageRouteProxyRejectsNonModelDestinationsBeforeDial(t *testing.T) {
	var calls atomic.Int64
	handle := routeProxyHandler(t.Context(), func(context.Context, string, string) (net.Conn, error) {
		calls.Add(1)
		return nil, errors.New("offline fixture")
	})
	do := func(method, url, host string) int {
		r := httptest.NewRequest(method, url, nil)
		if host != "" {
			r.Host = host
		}
		w := httptest.NewRecorder()
		handle.ServeHTTP(w, r)
		return w.Code
	}
	for _, target := range []string{"auth.openai.com:443", "chatgpt.com:80", "127.0.0.1:1", "https://chatgpt.com:443/path"} {
		if status := do(http.MethodConnect, target, ""); status != http.StatusForbidden {
			t.Errorf("target %q returned %d", target, status)
		}
	}
	if status := do(http.MethodGet, "https://chatgpt.com:443/", ""); status != http.StatusForbidden {
		t.Errorf("direct GET returned %d", status)
	}
	if status := do(http.MethodConnect, routeModelAuthority, "auth.openai.com:443"); status != http.StatusForbidden {
		t.Errorf("conflicting host returned %d", status)
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("denied requests attempted %d dials", got)
	}
	if status := do(http.MethodConnect, routeModelAuthority, ""); status != http.StatusBadGateway || calls.Load() != 1 {
		t.Fatalf("exact model CONNECT did not reach the single scoped dial, status=%d calls=%d", status, calls.Load())
	}
}

func TestMessageRouteProxyForwardsOnlyExactFixtureTunnel(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	tunnel := make(chan net.Conn, 1)
	httpServer := httptest.NewServer(routeProxyHandler(ctx, func(_ context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" || address != routeModelAuthority {
			return nil, errors.New("wrong fixture tunnel destination")
		}
		proxy, backend := net.Pipe()
		tunnel <- backend
		return proxy, nil
	}))
	defer httpServer.Close()
	actual := strings.TrimPrefix(httpServer.URL, "http://")
	client, err := (&net.Dialer{}).DialContext(ctx, "tcp", actual)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	deadline, _ := ctx.Deadline()
	_ = client.SetDeadline(deadline)
	if _, err := io.WriteString(client,
		"CONNECT "+routeModelAuthority+" HTTP/1.1\r\nHost: "+routeModelAuthority+"\r\n\r\nsynthetic payload"); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(client)
	resp, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT response=%v, error=%v", resp, err)
	}
	select {
	case backend := <-tunnel:
		defer backend.Close()
		_ = backend.SetDeadline(deadline)
		data := make([]byte, len("synthetic payload"))
		if _, err := io.ReadFull(backend, data); err != nil || string(data) != "synthetic payload" {
			t.Fatalf("fixture upstream received %q, error=%v", data, err)
		}
		if _, err := io.WriteString(backend, "fixture"); err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	reply := make([]byte, len("fixture"))
	if _, err := io.ReadFull(reader, reply); err != nil || string(reply) != "fixture" {
		t.Fatalf("fixture downstream received %q, error=%v", reply, err)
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
		case "thread/start":
			var args map[string]json.RawMessage
			if json.Unmarshal(f.Params, &args) != nil || string(args["model"]) != `"gpt-6-luna"` ||
				string(args["environments"]) != "[]" || string(args["ephemeral"]) != "true" ||
				string(args["approvalPolicy"]) != `"never"` || !bytes.Contains(args["baseInstructions"], []byte("workspace_target")) ||
				bytes.Contains(f.Params, []byte("mcpServers")) {
				t.Fatalf("unsafe thread/start %s", f.Params)
			}
			envs := []string{}
			if mode == "thread_environment" {
				envs = append(envs, "local")
			}
			model := messageRouteModel
			if mode == "wrong_model" {
				model = "synthetic-other"
			}
			approval := "never"
			if mode == "login_drift" {
				approval = "on-request"
			}
			reply(map[string]any{
				"model": model, "modelProvider": "openai", "approvalPolicy": approval,
				"sandbox": map[string]any{"type": "readOnly", "networkAccess": false},
				"thread": map[string]any{"id": threadID, "model": model, "cwd": os.Getenv("AW_ROUTE_CWD"), "ephemeral": true,
					"environments": envs, "status": map[string]string{"type": "idle"}},
			})
		case "turn/start":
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
				!bytes.Contains(args.OutputSchema["properties"], []byte("workspace_target")) ||
				!bytes.Contains(args.OutputSchema["required"], []byte(`"objective_ref"`)) ||
				!bytes.Contains(args.OutputSchema["required"], []byte(`"acceptance_criterion"`)) {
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
				if json.Unmarshal(frames.Bytes(), &denied) != nil || denied.ID == nil || *denied.ID != 97 ||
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
