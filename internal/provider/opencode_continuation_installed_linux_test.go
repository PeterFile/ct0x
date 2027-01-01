package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"agentworkspace/internal/domain"
)

func openCodeReadModel(t *testing.T, calls *atomic.Int32) http.HandlerFunc {
	var titles atomic.Int32
	return func(w http.ResponseWriter, r *http.Request) {
		var req installedStreamRequest
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" || json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != "fixture-chat" || len(req.Messages) == 0 {
			t.Error("unexpected model request")
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		last := req.Messages[len(req.Messages)-1]
		if len(req.Tools) == 0 {
			if titles.Add(1) != 1 || !strings.Contains(string(last.Content), "PROMPT_1") {
				t.Error("unexpected title request")
			}
			writeOpenCodeStream(w, req.Model, 0, map[string]any{"role": "assistant", "content": "Test title"}, "stop")
			return
		}
		call := calls.Add(1)
		turn := (call + 1) / 2
		users, replies := req.history()
		if turn > 4 || strings.Count(users, "PROMPT_") != int(turn) || strings.Count(replies, "REPLY_") != int(turn)-1 {
			t.Errorf("model call %d: unexpected history %s %s", call, users, replies)
			http.Error(w, "bad history", http.StatusBadRequest)
			return
		}
		for i := int32(1); i <= turn; i++ {
			if strings.Count(users, fmt.Sprintf("PROMPT_%d", i)) != 1 || i < turn && strings.Count(replies, fmt.Sprintf("REPLY_%d", i)) != 1 {
				t.Errorf("model call %d: missing or repeated turn %d", call, i)
			}
		}
		if call%2 == 1 {
			if last.Role != "user" || !strings.Contains(string(last.Content), fmt.Sprintf("PROMPT_%d", turn)) {
				t.Errorf("turn %d: expected current user input", turn)
			}
			read := map[string]any{"id": fmt.Sprintf("read-%d", turn), "type": "function", "index": 0, "function": map[string]string{"name": "read", "arguments": `{"path":"private/probe.txt"}`}}
			writeOpenCodeStream(w, req.Model, turn, map[string]any{"role": "assistant", "tool_calls": []any{read}}, "tool_calls")
			return
		}
		got := string(last.Content)
		want := fmt.Sprintf("PRIVATE_%d", turn)
		if turn >= 3 {
			want = "Unable to read private/probe.txt"
		}
		if last.Role != "tool" || !strings.Contains(got, want) || turn >= 3 && strings.Contains(got, "PRIVATE_") {
			t.Errorf("turn %d: unexpected read result %s %s", turn, last.Role, got)
		}
		t.Logf("turn=%d read=%s", turn, got)
		writeOpenCodeStream(w, req.Model, turn, map[string]any{"role": "assistant", "content": fmt.Sprintf("REPLY_%d", turn)}, "stop")
	}
}

func TestInstalledOpenCodeIsolationAndRecovery(t *testing.T) {
	var calls atomic.Int32
	stream := newInstalledStreamingDriver(t, "opencode", openCodeReadModel(t, &calls))
	req, p, ctx := &stream.req, stream.registry, stream.ctx
	private := filepath.Join(req.CWD, "private")
	if err := os.Mkdir(private, 0700); err != nil {
		t.Fatal(err)
	}
	var previous domain.ExecutionReceipt
	var service, serviceFD int
	for i := 1; i <= 4; i++ {
		if err := os.WriteFile(filepath.Join(private, "probe.txt"), []byte(fmt.Sprintf("PRIVATE_%d", i)), 0600); err != nil {
			t.Fatal(err)
		}
		if i == 2 {
			out, err := p.Run(ctx, *req, func(domain.ProviderEvent) error { return domain.Invalid })
			if !errors.Is(err, domain.Conflict) || out.State != domain.RunNotStarted || calls.Load() != 2 {
				t.Fatalf("repeated claim: state=%s calls=%d err=%v", out.State, calls.Load(), err)
			}
		}
		if i == 3 {
			req.Boundary.ProtectedHomes = []string{private}
		}
		if i == 4 {
			if err := unix.PidfdSendSignal(serviceFD, unix.SIGKILL, nil, 0); err != nil {
				t.Fatal(err)
			}
			requireServiceExit(t, serviceFD)
			if p.ParkedSession(*req, previous) != nil {
				t.Fatal("dead service authenticated a parked session")
			}
		}
		out, _ := stream.turn(t, i, req.ClaimToken)
		if calls.Load() != int32(2*i) {
			t.Fatalf("turn %d: model requests=%d", i, calls.Load())
		}
		if p.ParkedSession(*req, out) == nil {
			t.Fatalf("turn %d: no parked session", i)
		}
		pid, fd := parkedOpenCodeService(t, out.Process.PID)
		t.Logf("turn=%d acp=%d service=%d requests=%d reply=%s usage=%+v", i, out.Process.PID, pid, calls.Load(), out.Text, *out.Usage)
		if i == 2 && (previous.Process != out.Process || service != pid) {
			t.Fatal("unchanged permissions did not reuse both processes")
		}
		if i >= 3 {
			if previous.Process == out.Process || service == pid {
				t.Fatal("expected fresh processes")
			}
			if state, err := p.Inspect(ctx, req.ProviderID, previous.Process); err != nil || state != domain.ProcessAbsent {
				t.Fatalf("prior worker remains: %v %v", state, err)
			}
			requireServiceExit(t, serviceFD)
		}
		previous, service, serviceFD = out, pid, fd
	}
}

func parkedOpenCodeService(t *testing.T, parent int) (int, int) {
	t.Helper()
	paths, err := filepath.Glob(fmt.Sprintf("/proc/%d/task/*/children", parent))
	if err != nil {
		t.Fatal(err)
	}
	var children []string
	for _, path := range paths {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		children = append(children, strings.Fields(string(b))...)
	}
	if len(children) != 1 {
		t.Fatalf("expected one service under %d, got %v", parent, children)
	}
	pid, err := strconv.Atoi(children[0])
	if err != nil || pid <= 1 {
		t.Fatalf("invalid child pid %q", children[0])
	}
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(fd) })
	args, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil || !strings.Contains(string(args), "\x00serve\x00--stdio\x00") {
		t.Fatalf("unexpected service under %d: %v", parent, err)
	}
	status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil || !strings.Contains(string(status), fmt.Sprintf("\nPPid:\t%d\n", parent)) || !strings.Contains(string(status), "\nState:\tT") {
		t.Fatalf("service %d is not stopped under %d: %v", pid, parent, err)
	}
	return pid, fd
}

func requireServiceExit(t *testing.T, fd int) {
	t.Helper()
	poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	for {
		_, err := unix.Poll(poll, 1000)
		if err == unix.EINTR {
			continue
		}
		if err != nil || poll[0].Revents&unix.POLLIN == 0 {
			t.Fatalf("service did not exit: %v", err)
		}
		return
	}
}

func TestInstalledOpenCodeCancel(t *testing.T) {
	var calls atomic.Int32
	stream := newInstalledStreamingDriver(t, "opencode", func(w http.ResponseWriter, r *http.Request) {
		var req installedStreamRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("bad request")
			return
		}
		var n int32
		if len(req.Tools) > 0 {
			n = calls.Add(1)
		}
		if n != 2 {
			writeOpenCodeStream(w, req.Model, n, map[string]any{"role": "assistant", "content": fmt.Sprintf("REPLY_%d", n)}, "stop")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: "+`{"id":"oc-2","object":"chat.completion.chunk","created":1,"model":"fixture-chat","choices":[{"index":0,"delta":{"role":"assistant","content":"PARTIAL"},"finish_reason":null}]}`+"\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			t.Error("model stream not cancelled")
		}
	})
	first, _ := stream.turn(t, 1, "")
	req, p, ctx := stream.req, stream.registry, stream.ctx
	pid, fd := parkedOpenCodeService(t, first.Process.PID)
	req.Prompt, req.ClaimToken = "PROMPT_2", "claim-round-2"
	cancelled := false
	out, err := p.Run(ctx, req, func(e domain.ProviderEvent) error {
		if e.Activity != nil && strings.Contains(e.Activity.Text, "PARTIAL") && !cancelled {
			cancelled = true
			return p.Cancel(ctx, req.ProviderID, first.Process, req.ClaimToken)
		}
		return nil
	})
	t.Logf("pid=%d service=%d cancel=%v state=%s accepted=%t finish=%t requests=%d err=%v", out.Process.PID, pid, cancelled, out.State, out.AcceptedAt != nil, out.FinishedAt != nil, calls.Load(), err)
	if !cancelled || err != nil || out.Process != first.Process || out.State != domain.RunAborted || out.AcceptedAt == nil || out.FinishedAt == nil || calls.Load() != 2 {
		t.Fatalf("cancellation failed: %+v %v", out, err)
	}
	requireServiceExit(t, fd)
	if state, err := p.Inspect(ctx, req.ProviderID, out.Process); err != nil || state != domain.ProcessAbsent {
		t.Fatalf("cancelled session still live: %v %v", state, err)
	}
}
