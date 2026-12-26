package platform_test

import (
	"context"
	"encoding/json"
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
	"agentworkspace/internal/webassets"
)

func TestTaskGraphBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_TASK_GRAPH_E2E") != "1" {
		t.Skip("设置 AW_RUN_TASK_GRAPH_E2E=1 运行任务依赖图检查")
	}
	f := newFixture(t)
	f.serviceConfig.MaxActive = 3
	reopenFixture(t, &f)
	reporter := f.member(t, "周报负责人", domain.Permanent)
	setChatDefault(t, f, reporter.ID, "reporter")
	orders := openSubarea(t, f, "核对交付数量", f.member(t, "发货专员", domain.Permanent).ID)
	returns := openSubarea(t, f, "收集退货原因", f.member(t, "售后专员", domain.Permanent).ID)
	const orderResult = "本周共交付 127 件。"
	const returnResult = "退货集中在包装破损。"
	releaseOrders, releaseReturns := make(chan struct{}), make(chan struct{})
	var joined atomic.Int32
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		result := domain.ExecutionReceipt{Process: process, State: domain.RunSucceeded, AcceptedAt: &at}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return result, err
		}
		who, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return result, err
		}
		var release <-chan struct{}
		switch who.TaskID {
		case orders.ID:
			release, result.Text = releaseOrders, orderResult
		case returns.ID:
			release, result.Text = releaseReturns, returnResult
		default:
			joined.Add(1)
			var input struct {
				Results []struct {
					TaskID    domain.ID `json:"task_id"`
					AttemptID domain.ID `json:"attempt_id"`
					Summary   string    `json:"summary"`
				} `json:"task_dependencies"`
			}
			if err := json.Unmarshal([]byte(req.Prompt), &input); err != nil {
				return result, err
			}
			if who.MemberID != reporter.ID || len(input.Results) != 2 {
				t.Errorf("汇总负责人或前置结论数量不符，共 %d 条", len(input.Results))
			}
			for id, want := range map[domain.ID]string{orders.ID: orderResult, returns.ID: returnResult} {
				task, err := f.s.Task(ctx, f.scope, id)
				if err != nil || task.Status != domain.TaskCompleted || task.CompletedAttemptID == "" {
					t.Errorf("汇总启动时前置任务 %s 尚未完成 %v", id, err)
				}
				found := false
				for _, item := range input.Results {
					if item.TaskID == id && item.AttemptID == task.CompletedAttemptID && item.Summary == want {
						found = true
					}
				}
				if !found {
					t.Errorf("汇总任务没有收到前置任务 %s 的本次结论", id)
				}
			}
			result.Text = "周报已汇总。"
		}
		if release != nil {
			select {
			case <-release:
			case <-ctx.Done():
				return result, ctx.Err()
			}
		}
		end := time.Now().UTC()
		result.FinishedAt = &end
		return result, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}

	assets, err := webassets.Open("../../web/dist")
	if err != nil {
		t.Fatal(err)
	}
	defer assets.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: listener.Addr().String()}, f.s, assets)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/", server.Handler)
	for stage, gate := range map[string]chan struct{}{"orders": releaseOrders, "returns": releaseReturns} {
		release := sync.OnceFunc(func() { close(gate) })
		mux.HandleFunc("POST /__fixture/finish/"+stage, func(w http.ResponseWriter, r *http.Request) {
			runs, err := f.s.AgentRuns(r.Context(), f.scope, reporter.ID, domain.PageQuery{})
			if err != nil || len(runs.Items) != 0 || joined.Load() != 0 {
				t.Errorf("结束 %s 前汇总已启动或无法核对运行记录 %v", stage, err)
				w.WriteHeader(http.StatusConflict)
				return
			}
			release()
			w.WriteHeader(http.StatusNoContent)
		})
	}
	server.Handler = mux
	go func() { _ = server.Serve(listener) }()
	defer server.Close()
	evidence := os.Getenv("AW_TASK_GRAPH_E2E_EVIDENCE")
	if evidence == "" {
		evidence = t.TempDir()
	}
	if err := os.MkdirAll(evidence, 0700); err != nil {
		t.Fatal(err)
	}
	scripts, err := filepath.Abs("../../web/e2e")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "bash", filepath.Join(scripts, "live-chat.sh"), "http://"+listener.Addr().String(), scripts, "task-graph")
	cmd.Dir = evidence
	if output, err := cmd.CombinedOutput(); err != nil {
		receipt, _ := os.ReadFile(filepath.Join(evidence, "browser-receipt.txt"))
		t.Fatalf("任务依赖图检查失败 %v\n%s\n%s", err, output, receipt)
	}
	runs, err := f.s.AgentRuns(f.ctx, f.scope, reporter.ID, domain.PageQuery{})
	if err != nil || len(runs.Items) != 1 || runs.Items[0].State != domain.RunSucceeded || joined.Load() != 1 {
		t.Fatalf("汇总任务的提供方调用 %d 次，运行记录 %d 条，错误 %v", joined.Load(), len(runs.Items), err)
	}
	t.Logf("两个并行任务完成后汇总执行一次，收到两份对应的结论，证据目录 %s", evidence)
}
