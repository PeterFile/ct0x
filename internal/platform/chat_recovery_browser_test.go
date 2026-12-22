package platform_test

import (
	"context"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/webassets"
)

type backgroundInspection struct{}

type recoveryProvider struct{ *testProvider }

func (p recoveryProvider) Inspect(ctx context.Context, providerID string, identity domain.ProcessIdentity) (domain.ProcessState, error) {
	if ctx.Value(backgroundInspection{}) == true {
		return domain.ProcessMatching, nil
	}
	return p.testProvider.Inspect(ctx, providerID, identity)
}

func startChatRecovery(t *testing.T) (fixture, domain.Member) {
	t.Helper()
	f := newFixture(t)
	config := f.serviceConfig
	config.DataDir = t.TempDir()
	service, err := platform.New(config, f.db, recoveryProvider{f.p})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	f.s = service
	member := f.member(t, "导出助手", domain.Permanent)
	setChatDefault(t, f, member.ID, "recovery default")
	var launched atomic.Int32
	f.p.run = func(_ context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		out := domain.ExecutionReceipt{State: domain.RunUnknown, Process: process, AcceptedAt: &at, NativeSessionID: "recovery"}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: out.NativeSessionID}); err != nil {
			return out, err
		}
		if launched.Add(1) == 1 {
			out.Reason = "private-reason"
		} else {
			out.State, out.FinishedAt, out.Text = domain.RunSucceeded, &at, "第二条已收到"
		}
		return out, nil
	}
	if err := f.s.Start(context.WithValue(f.ctx, backgroundInspection{}, true)); err != nil {
		t.Fatal(err)
	}
	return f, member
}

func TestChatRecoverySource(t *testing.T) {
	f, member := startChatRecovery(t)
	first := f.message(t, domain.MessageInput{Content: "查询进展"}, key("recovery first"))
	run := waitProviderRun(t, f, member.ID, domain.RunUnknown)
	waitFor(t, func() bool {
		for _, frame := range f.s.Events().(domain.LiveActivityBus).LiveActivityFrames(f.scope, nil) {
			if frame.TurnID == run.ID && frame.State == domain.RunUnknown {
				if frame.Reason == "private-reason" || run.Reason != "private-reason" {
					t.Fatal("内部原因应保留在原运行，不应发往聊天")
				}
				return true
			}
		}
		return false
	})
	next := f.message(t, domain.MessageInput{Content: "补充一个问题"}, key("recovery next"))
	waitFor(t, func() bool {
		page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
		if err != nil || len(page.Items) != 2 {
			return false
		}
		for _, item := range page.Items {
			if item.Route == nil || item.Route.QueueState != "awaiting_reconciliation" {
				return false
			}
		}
		return true
	})
	var page domain.Page[struct {
		ID               domain.ID `json:"id"`
		TriggerMessageID domain.ID `json:"trigger_message_id"`
		ActorID          domain.ID `json:"actor_id"`
	}]
	path := "/api/v1/me/unknown-attempts?project_id=" + string(f.scope.ProjectID) + "&channel_id=" + string(f.scope.ChannelID)
	consoleREST(t, f, path, &page)
	if len(page.Items) != 1 || page.Items[0].ID != run.ID || page.Items[0].TriggerMessageID != first.Message.ID || page.Items[0].ActorID != member.ID {
		t.Fatalf("待核对运行没有准确关联原消息和成员：%+v", page.Items)
	}
	f.p.inspect.Store(domain.ProcessAbsent)
	in := domain.ReconcileInput{Process: process, Mode: domain.ReconcileNoWriteOps}
	var audit domain.ID
	for range 2 {
		result, err := f.s.ReconcileAttempt(f.ctx, f.scope.ProjectID, run.ID, in, key("recovery confirm"))
		if err != nil || result.AuditID == "" || audit != "" && audit != result.AuditID {
			t.Fatalf("重放应返回原对账回执：%+v %v", result, err)
		}
		audit = result.AuditID
	}
	if current := waitProviderRun(t, f, member.ID, domain.RunSucceeded); current.Trigger == nil || current.Trigger.ID != next.Message.ID {
		t.Fatal("核对后没有按原队列处理后续输入")
	}
	consoleREST(t, f, path, &page)
	if len(page.Items) > 0 {
		t.Fatal("已对账的执行仍显示异常")
	}
}

func TestChatRecoveryBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_CHAT_RECOVERY_E2E") != "1" {
		t.Skip("set AW_RUN_CHAT_RECOVERY_E2E=1 to run the local Chromium flow")
	}
	f, member := startChatRecovery(t)
	f.p.inspect.Store(domain.ProcessAbsent)
	assets, err := webassets.Open("../../web/dist")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = assets.Close() })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: listener.Addr().String()}, f.s, assets)
	if err != nil {
		t.Fatal(err)
	}
	original := server.Handler
	streams, disconnect := context.WithCancel(f.ctx)
	t.Cleanup(disconnect)
	reconnect := make(chan struct{})
	var resume sync.Once
	mux := http.NewServeMux()
	mux.Handle("/", original)
	mux.HandleFunc("GET /api/v1/events", func(w http.ResponseWriter, r *http.Request) {
		if streams.Err() == nil {
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			stop := context.AfterFunc(streams, cancel)
			defer stop()
			r = r.WithContext(ctx)
		} else {
			select {
			case <-reconnect:
			case <-r.Context().Done():
				return
			}
		}
		original.ServeHTTP(w, r)
	})
	mux.HandleFunc("POST /__fixture/disconnect", func(w http.ResponseWriter, _ *http.Request) {
		disconnect()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /__fixture/reconnect", func(w http.ResponseWriter, _ *http.Request) {
		resume.Do(func() { close(reconnect) })
		w.WriteHeader(http.StatusNoContent)
	})
	server.Handler = mux
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	evidence := os.Getenv("AW_CHAT_RECOVERY_E2E_EVIDENCE")
	if evidence == "" {
		evidence = t.TempDir()
	}
	if err := os.MkdirAll(evidence, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs("../../web/e2e")
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), "bash", filepath.Join(root, "live-chat.sh"), "http://"+listener.Addr().String(), root, "chat-recovery")
	command.Dir = evidence
	if output, err := command.CombinedOutput(); err != nil {
		receipt, _ := os.ReadFile(filepath.Join(evidence, "browser-receipt.txt"))
		t.Fatalf("聊天核对失败，证据目录 %s，错误 %v\n%s\n%s", evidence, err, output, receipt)
	}
	runs, err := f.s.AgentRuns(f.ctx, f.scope, member.ID, domain.PageQuery{})
	if err != nil || len(runs.Items) != 2 || runs.Items[0].State != domain.RunSucceeded || runs.Items[1].State != domain.RunFailedReconciled {
		t.Fatalf("对账后运行记录不符，数量 %d，错误 %v", len(runs.Items), err)
	}
	first, err := f.s.AgentRun(f.ctx, runs.Items[1].ID)
	if err != nil || first.Reconciliation == nil || first.Reconciliation.Process != process || first.Reconciliation.Mode != domain.ReconcileNoWriteOps {
		t.Fatalf("原运行没有对账记录：%v", err)
	}
	t.Logf("聊天核对通过，证据目录 %s", evidence)
}
