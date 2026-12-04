package provider

import (
	"bufio"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestPiWarmClaimRotationAndShutdown(t *testing.T) {
	for _, tc := range []struct {
		mode string
		want string
	}{
		{"pi-warm", "first tools/call,second tools/list,second tools/call,third tools/call"},
		{"pi-warm-no-ready", "first tools/call,second tools/list,second tools/call"},
		{"pi-warm-uncertain", "first tools/call,second tools/list,second tools/call"},
		{"pi-warm-control-started", "first tools/call,second tools/list"},
		{"pi-warm-stats-disconnect", "first tools/call,second tools/call"},
		{"pi-warm-stats-timeout", "first tools/call,second tools/call"},
		{"pi-warm-stats-rejected", "first tools/call,second tools/list,second tools/call"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
			var mu sync.Mutex
			expected := ""
			var received []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if expected == "" || r.Header.Get("Authorization") != "Bearer "+expected {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				body := bufio.NewScanner(r.Body)
				body.Scan()
				received = append(received, expected+" "+body.Text())
			}))
			defer srv.Close()

			root := t.TempDir()
			p := New(fixture(t, "pi", tc.mode), "", root)
			t.Cleanup(func() {
				if err := p.Close(); err != nil {
					t.Error(err)
				}
			})
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if tc.mode == "pi-warm" {
				if status, err := p.ProbeProvider(ctx, "pi"); err != nil || status.Account != domain.AccountLoggedIn {
					t.Fatalf("initial probe: %+v, %v", status, err)
				}
			}
			req := domain.RunRequest{ProviderID: "pi", SessionID: "warm-session", CWD: t.TempDir(),
				Prompt: "only new input", MCPURL: srv.URL + "/api/v1/member-tools/mcp",
				ClaimToken: "first", MCPToken: "first"}
			if strings.HasPrefix(tc.mode, "pi-warm-stats-") {
				req.ContextGeneration = "context-generation"
			}
			fenced := func(claim string) {
				mu.Lock()
				expected = claim
				mu.Unlock()
			}
			assertNoBinding := func() {
				for _, pattern := range []string{"pi-binding-*/*", "pi-*/" + piBindingAck} {
					if files, err := filepath.Glob(filepath.Join(root, pattern)); err != nil || len(files) != 0 {
						t.Fatalf("inactive binding data retained: %v %v", files, err)
					}
				}
			}
			first, err := p.Run(ctx, req, func(e domain.ProviderEvent) error {
				if e.Process != nil {
					fenced("first")
				}
				return nil
			})
			if err != nil || first.State != domain.RunSucceeded || first.Process.PID <= 1 || first.NativeSessionID == "" {
				t.Fatalf("first receipt %#v: %v", first, err)
			}
			fenced("")
			wantProcess := domain.ProcessMatching
			if tc.mode == "pi-warm-stats-disconnect" || tc.mode == "pi-warm-stats-timeout" {
				wantProcess = domain.ProcessAbsent
			}
			if state, err := p.Inspect(ctx, first.Process); err != nil || state != wantProcess {
				t.Fatalf("process state = %s, want %s: %v", state, wantProcess, err)
			}
			if wantProcess == domain.ProcessMatching {
				if err := p.Cancel(ctx, first.Process, "first"); !errors.Is(err, domain.PreconditionFailed) {
					t.Fatalf("idle claim cancel: %v", err)
				}
			}
			if req.ContextGeneration != "" && (first.ContextWindow != nil || first.AcceptedAt == nil || first.FinishedAt == nil) {
				t.Fatalf("optional stats changed the settled receipt: %#v", first)
			}
			assertNoBinding()
			if tc.mode == "pi-warm" {
				if status, err := p.ProbeProvider(ctx, "pi"); err != nil || status.Account != domain.AccountLoggedIn {
					t.Fatalf("probe before warm continuation: %+v, %v", status, err)
				}
			}

			req.NativeSessionID = first.NativeSessionID
			req.MCPToken, req.ClaimToken = "second", "second"
			var bindings []domain.ProcessIdentity
			second, err := p.Run(ctx, req, func(e domain.ProviderEvent) error {
				if e.Process == nil {
					if e.AcceptedAt != nil && tc.mode == "pi-warm" {
						if err := p.Cancel(ctx, first.Process, "first"); !errors.Is(err, domain.PreconditionFailed) {
							t.Fatalf("late stale cancel: %v", err)
						}
						if state, err := p.Inspect(ctx, first.Process); err != nil || state != domain.ProcessMatching {
							t.Fatalf("stale cancel reached the active new claim: %s %v", state, err)
						}
					}
					return nil
				}
				bindings = append(bindings, *e.Process)
				if *e.Process == first.Process {
					if err := p.Cancel(ctx, first.Process, "first"); !errors.Is(err, domain.PreconditionFailed) {
						t.Fatalf("stale cancel: %v", err)
					}
					if fixtureMCP(req.MCPURL, "Bearer second", "early") {
						t.Fatal("new claim accepted before its fence")
					}
				} else if state, err := p.Inspect(ctx, first.Process); err != nil || state != domain.ProcessAbsent {
					t.Fatalf("cold fallback overlapped the old process: %s %v", state, err)
				}
				fenced("second")
				return nil
			})
			assertNoBinding()

			switch tc.mode {
			case "pi-warm-control-started":
				if err == nil || second.State != domain.RunUnknown || second.Process != first.Process || second.AcceptedAt != nil ||
					second.FinishedAt != nil || len(bindings) != 1 {
					t.Fatalf("unexpected control receipt %#v, bindings %#v: %v", second, bindings, err)
				}
			case "pi-warm-uncertain":
				if err == nil || second.State != domain.RunUnknown || second.Process != first.Process || second.AcceptedAt == nil ||
					second.FinishedAt != nil || len(bindings) != 1 {
					t.Fatalf("uncertain receipt %#v, bindings %#v: %v", second, bindings, err)
				}
			case "pi-warm-no-ready":
				if err != nil || second.State != domain.RunSucceeded || second.Process == first.Process ||
					len(bindings) != 2 || bindings[0] != first.Process || bindings[1] != second.Process {
					t.Fatalf("missing rebind acknowledgement restarted incorrectly: %#v, bindings %#v: %v", second, bindings, err)
				}
			case "pi-warm-stats-disconnect", "pi-warm-stats-timeout", "pi-warm-stats-rejected":
				wantWarm := tc.mode == "pi-warm-stats-rejected"
				if err != nil || second.State != domain.RunSucceeded || second.NativeSessionID != first.NativeSessionID ||
					second.FinishedAt == nil || second.ContextWindow != nil || len(bindings) != 1 || bindings[0] != second.Process ||
					(second.Process == first.Process) != wantWarm {
					t.Fatalf("optional stats affected the next turn: %#v, bindings %#v: %v", second, bindings, err)
				}
			case "pi-warm":
				if err != nil || second.State != domain.RunSucceeded || second.Process != first.Process ||
					second.NativeSessionID != first.NativeSessionID || second.FinishedAt == nil || len(bindings) != 1 {
					t.Fatalf("warm receipt %#v, bindings %#v: %v", second, bindings, err)
				}
				req.CWD = t.TempDir()
				req.MCPToken, req.ClaimToken = "third", "third"
				third, err := p.Run(ctx, req, func(e domain.ProviderEvent) error {
					if e.Process != nil {
						if state, err := p.Inspect(ctx, second.Process); err != nil || state != domain.ProcessAbsent {
							t.Fatalf("directory change retained the old process: %s %v", state, err)
						}
						fenced("third")
					}
					return nil
				})
				if err != nil || third.State != domain.RunSucceeded || third.Process == second.Process {
					t.Fatalf("changed execution directory reused the process: %#v %v", third, err)
				}
				bindings = append(bindings, third.Process)
			}
			mu.Lock()
			actual := strings.Join(received, ",")
			mu.Unlock()
			if actual != tc.want {
				t.Fatalf("ingress %s, want %s", actual, tc.want)
			}
			if err := p.Close(); err != nil {
				t.Fatal(err)
			}
			assertNoBinding()
			if directories, err := filepath.Glob(filepath.Join(root, "pi-binding-*")); err != nil || len(directories) != 0 {
				t.Fatalf("binding directories retained on close: %v %v", directories, err)
			}
			for _, id := range bindings {
				if state, err := p.Inspect(ctx, id); err != nil || state != domain.ProcessAbsent {
					t.Fatalf("process leaked after close: %s %v", state, err)
				}
			}
		})
	}
}
