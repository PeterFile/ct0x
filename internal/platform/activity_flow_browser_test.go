package platform_test

import (
	"bytes"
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
	"agentworkspace/internal/webassets"
)

type activityStreamRecorder struct {
	http.ResponseWriter
	file *os.File
}

func (w activityStreamRecorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w activityStreamRecorder) Write(data []byte) (int, error) {
	if bytes.HasPrefix(data, []byte("event: activity\n")) {
		if _, err := w.file.Write(data); err != nil {
			return 0, err
		}
	}
	return w.ResponseWriter.Write(data)
}

func TestActivityFlowBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_ACTIVITY_E2E") != "1" {
		t.Skip("set AW_RUN_ACTIVITY_E2E=1 to run the local Chromium flow")
	}
	f := newFixture(t)
	worker := f.member(t, "导出开发", domain.Permanent)
	setChatDefault(t, f, worker.ID, "activity default")

	tool := func(id, name, summary string, kind domain.LiveToolKind, state domain.LiveToolState) domain.ProviderActivity {
		return domain.ProviderActivity{Phase: domain.LiveWorking, Tool: &domain.ProviderToolActivity{
			Key: id, Kind: kind, State: state, LiveToolDetails: domain.LiveToolDetails{Name: name, Summary: summary},
		}}
	}
	const lint = "npm run check.projects.experimental.column.integration.samples.export.layout"
	steps := []domain.ProviderActivity{
		{Phase: domain.LiveThinking},
		{Phase: domain.LiveResponding, Text: "我"},
		{Phase: domain.LiveResponding, Text: "先核对表头。"},
		tool("private-sample", "读取样例", "导出样例.csv", domain.LiveRead, domain.LiveToolPending),
		tool("private-sample", "读取样例", "导出样例.csv", domain.LiveRead, domain.LiveToolRunning),
		tool("private-sample", "读取样例", "导出样例.csv", domain.LiveRead, domain.LiveToolSucceeded),
		tool("private-headers", "核对列名", "旧版表头.csv", domain.LiveRead, domain.LiveToolSucceeded),
		tool("private-test", "运行测试", "go test ./...", domain.LiveCommand, domain.LiveToolFailed),
		tool("private-lint", "bash", lint, domain.LiveCommand, domain.LiveToolRunning),
		tool("private-lint", "bash", lint, domain.LiveCommand, domain.LiveToolSucceeded),
		{Phase: domain.LiveResponding, Text: "表头一致，测试未通过。"},
		{Phase: domain.LiveResponding, Text: "我会排查失败原因。"},
	}
	advance := make(chan struct{})
	var rounds atomic.Int32
	f.p.run = func(ctx context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		started := time.Now().UTC()
		result := domain.ExecutionReceipt{State: domain.RunUnknown, Process: process, NativeSessionID: "fixture"}
		for _, event := range []domain.ProviderEvent{
			{Process: &process}, {NativeSessionID: result.NativeSessionID, AcceptedAt: &started},
		} {
			if err := emit(event); err != nil {
				return result, err
			}
		}
		result.AcceptedAt = &started
		if round := rounds.Add(1); round > 1 {
			var actions []domain.ProviderActivity
			switch round {
			case 2:
				result.Text = "已读取列名。"
				actions = []domain.ProviderActivity{tool("private-read", "读取列名", "列名.csv", domain.LiveRead, domain.LiveToolSucceeded)}
			case 3:
				result.Text = "检查未通过。"
				actions = []domain.ProviderActivity{
					tool("private-fail", "检查列名", "", domain.LiveCommand, domain.LiveToolFailed),
					tool("private-wait", "比较样本", "", domain.LiveRead, domain.LiveToolRunning),
				}
			case 4:
				result.Text = "可以继续讨论。"
			default:
				t.Errorf("重复运行，轮次 %d", round)
			}
			for _, action := range actions {
				if err := emit(domain.ProviderEvent{Activity: &action}); err != nil {
					return result, err
				}
			}
			finished := time.Now().UTC()
			result.State, result.FinishedAt = domain.RunSucceeded, &finished
			return result, nil
		}
		for _, step := range steps {
			if err := emit(domain.ProviderEvent{Activity: &step}); err != nil {
				return result, err
			}
			select {
			case <-advance:
			case <-ctx.Done():
				return result, ctx.Err()
			}
		}
		runs, err := f.s.AgentRuns(ctx, f.scope, "", domain.PageQuery{})
		if err != nil || len(runs.Items) != 1 || runs.Items[0].State != domain.RunCancelRequested || runs.Items[0].Receipt != nil {
			t.Errorf("停止请求应已落盘，尚无终态回执，运行数 %d，错误 %v", len(runs.Items), err)
			return result, err
		}
		finished := time.Now().UTC()
		result.State, result.FinishedAt = domain.RunAborted, &finished
		cacheWrite := int64(64)
		result.Usage = &domain.Usage{InputTokens: 1024, CacheReadTokens: 256, OutputTokens: 48}
		result.FirstCallUsage = &domain.Usage{InputTokens: 640, CacheReadTokens: 128, OutputTokens: 24}
		result.Accounting = &domain.InferenceAccounting{Usage: result.Usage, CacheWriteTokens: &cacheWrite, Complete: true,
			Cost: &domain.MonetaryCost{Amount: "0.003", Currency: "USD", Basis: domain.CostCLIEstimate}}
		return result, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	evidence := os.Getenv("AW_ACTIVITY_E2E_EVIDENCE")
	if evidence == "" {
		evidence = t.TempDir()
	}
	if err := os.MkdirAll(evidence, 0700); err != nil {
		t.Fatal(err)
	}
	frames, err := os.Create(filepath.Join(evidence, "activity.sse"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = frames.Close() })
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
	var reconnected sync.Once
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
		original.ServeHTTP(activityStreamRecorder{w, frames}, r)
	})
	mux.HandleFunc("POST /__fixture/disconnect-events", func(w http.ResponseWriter, _ *http.Request) {
		disconnect()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /__fixture/reconnect-events", func(w http.ResponseWriter, _ *http.Request) {
		reconnected.Do(func() { close(reconnect) })
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /__fixture/advance", func(w http.ResponseWriter, r *http.Request) {
		select {
		case advance <- struct{}{}:
			w.WriteHeader(http.StatusNoContent)
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			http.Error(w, "提供方没有等待下一步", http.StatusGatewayTimeout)
		}
	})
	server.Handler = mux
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	root, err := filepath.Abs("../../web/e2e")
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), "bash", filepath.Join(root, "live-chat.sh"), "http://"+listener.Addr().String(), root, "activity-flow")
	command.Dir = evidence
	if output, err := command.CombinedOutput(); err != nil {
		receipt, _ := os.ReadFile(filepath.Join(evidence, "browser-receipt.txt"))
		t.Fatalf("运行活动浏览器验收失败，证据目录 %s，错误 %v\n%s\n%s", evidence, err, output, receipt)
	}
	runs, err := f.s.AgentRuns(f.ctx, f.scope, "", domain.PageQuery{})
	if err != nil || len(runs.Items) != 4 {
		t.Fatalf("重连及刷新后应有四次运行，实际 %d，错误 %v", len(runs.Items), err)
	}
	for i, count := range []int{0, 2, 1} {
		run := runs.Items[i]
		if run.State != domain.RunSucceeded || run.Receipt == nil || len(run.Receipt.Tools) != count || run.Reply == nil {
			t.Fatalf("运行 %s 的步骤或答复不符", run.ID)
		}
	}
	run := runs.Items[3]
	if run.State != domain.RunAborted || run.Receipt == nil || run.Receipt.State != domain.RunAborted || run.CancelRequestedAt == nil || run.Reply != nil {
		t.Fatalf("停止回执异常，状态 %s，有回执 %t，有回复 %t", run.State, run.Receipt != nil, run.Reply != nil)
	}
	t.Logf("运行活动浏览器验收通过，已核对停止请求和终态回执，证据目录 %s", evidence)
}
