package httpapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

type terminalEndpoint struct {
	domain.Service
	domain.TerminalService
	input   []domain.TerminalProof
	starts  int
	allowed bool
}

func (s *terminalEndpoint) RemoteTerminalControl() bool { return s.allowed }

func (*terminalEndpoint) Terminals(context.Context, domain.Scope) ([]domain.TerminalRun, error) {
	return []domain.TerminalRun{{ID: "run", Reason: "private"}}, nil
}

func (*terminalEndpoint) Providers(context.Context) ([]domain.ProviderStatus, error) {
	return []domain.ProviderStatus{
		{DriverSpec: domain.DriverSpec{ID: "shell", DisplayName: "测试终端", Capabilities: domain.DriverCapabilities{Terminal: true}}, Install: domain.InstallPresent, Path: "private"},
		{DriverSpec: domain.DriverSpec{ID: "private"}, Install: domain.InstallPresent},
	}, nil
}

func (s *terminalEndpoint) TerminalInput(_ context.Context, _ domain.Scope, _ domain.ID, _ domain.TerminalInput, proof domain.TerminalProof) error {
	s.input = append(s.input, proof)
	return nil
}

func (s *terminalEndpoint) StartTerminal(_ context.Context, _ domain.Scope, _ domain.TerminalStart, proof domain.TerminalProof, _ domain.Mutation) (domain.TerminalRun, error) {
	s.starts++
	if proof.WindowID != "window" || proof.StreamID != "stream" || proof.Generation != 2 {
		return domain.TerminalRun{}, domain.Forbidden
	}
	return domain.TerminalRun{ID: "created"}, nil
}

func TestTerminalHeadersAndRemoteRoutes(t *testing.T) {
	const path = "/api/v1/projects/project/channels/channel/terminal-runs"
	s := &terminalEndpoint{}
	remote, err := routeHandler(remoteRoutes(s))
	if err != nil {
		t.Fatal(err)
	}
	local, err := routeHandler(terminalRoutes(s, s, false))
	if err != nil {
		t.Fatal(err)
	}
	check := func(h http.Handler, method, suffix, body string, proof bool, status int) string {
		t.Helper()
		r := httptest.NewRequest(method, path+suffix, strings.NewReader(body))
		if method != "GET" {
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Idempotency-Key", "original")
		}
		if proof {
			r.Header.Set("X-CT0X-Terminal-Window", "window")
			r.Header.Set("X-CT0X-Terminal-Stream", "stream")
			r.Header.Set("X-CT0X-Terminal-Generation", "2")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status || strings.Contains(w.Body.String(), "private") {
			t.Fatalf("%s %s 返回 %d，预期 %d 或投影暴露了私有字段", method, suffix, w.Code, status)
		}
		return w.Body.String()
	}
	if v := check(remote, "GET", "/options", "", false, 200); !strings.Contains(v, `"can_control":false`) || strings.Contains(v, "shell") {
		t.Fatal("关闭时泄露终端入口")
	}
	if v := check(remote, "GET", "", "", false, 200); !strings.Contains(v, `"id":"run"`) {
		t.Fatal("旁观者看不到运行")
	}
	s.allowed = true
	if v := check(remote, "GET", "/options", "", false, 200); !strings.Contains(v, `"id":"shell"`) {
		t.Fatal("未列出可启动程序")
	}
	check(remote, "POST", "/run/reconcile", "{}", true, 404)
	check(remote, "POST", "/run/control", `{"action":"revoke","window_id":"window","stream_id":"stream","generation":2}`, true, 403)
	for _, h := range []http.Handler{local, remote} {
		check(h, "POST", "", `{"provider_id":"shell","rows":24,"cols":80}`, false, 403)
		check(h, "POST", "/run/cancel", "{}", false, 403)
		check(h, "PUT", "/run/size", `{"rows":12,"cols":40}`, false, 403)
		check(h, "POST", "/run/input", `{"sequence":1,"data":"YQ=="}`, false, 403)
		check(h, "POST", "", `{"provider_id":"shell","rows":24,"cols":80}`, true, 201)
		check(h, "POST", "/run/input", `{"sequence":1,"data":"YQ=="}`, true, 204)
	}
	if len(s.input) != 2 || s.starts != 2 {
		t.Fatal("无控制权的请求到达执行层")
	}
	for _, proof := range s.input {
		if proof.WindowID != "window" || proof.StreamID != "stream" || proof.Generation != 2 {
			t.Fatal("传递了错误的窗口或代次")
		}
	}
}

func (s *terminalEndpoint) OpenTerminalStream(_ context.Context, scope domain.Scope, id domain.ID, window string) (domain.TerminalStream, error) {
	return func(after uint64) (domain.TerminalFrame, <-chan struct{}, error) {
		frame := domain.TerminalFrame{
			Run:     domain.TerminalRun{Scope: scope, ID: id, State: domain.TerminalRunning},
			Control: &domain.TerminalControl{StreamID: "stream", Generation: 2, Controlled: true, CanControl: true, Mine: window == "active"},
			Offset:  after, Next: after + 1, Data: []byte{'a'},
		}
		if after == 300 {
			frame.Next = after
			frame.Data = nil
			frame.Run.State = domain.TerminalExited
			frame.Control = nil
		}
		return frame, nil, nil
	}, nil
}

func TestTerminalStreamKeepsActiveController(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+terminalEventsPath, terminalEvents(&terminalEndpoint{}))
	server := httptest.NewServer(mux)
	defer server.Close()
	for _, tc := range []struct {
		window string
		frames int
	}{{"active", 301}, {"observer", 256}} {
		r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/api/v1/projects/p/channels/c/terminal-runs/run/events", nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set(terminalWindowHeader, tc.window)
		res, err := server.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		out, err := io.ReadAll(res.Body)
		res.Body.Close()
		frames := strings.Count(string(out), "event: terminal\n")
		if err != nil || res.StatusCode != http.StatusOK || frames != tc.frames {
			t.Fatalf("%s 状态 %d，收到 %d 帧", tc.window, res.StatusCode, frames)
		}
	}
}

func TestTerminalLaunchNeedsReceiptKey(t *testing.T) {
	s := &terminalEndpoint{allowed: true}
	handler, err := routeHandler(terminalRoutes(s, s, false))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/v1/projects/p/channels/c/terminal-runs", strings.NewReader(`{"provider_id":"shell","rows":24,"cols":80}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(terminalWindowHeader, "window")
	r.Header.Set(terminalStreamHeader, "stream")
	r.Header.Set(terminalGenerationHeader, "2")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest || s.starts != 0 {
		t.Fatalf("缺少原键的请求消耗了启动许可，状态 %d，调用次数 %d", w.Code, s.starts)
	}
}
