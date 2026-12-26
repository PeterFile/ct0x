package platform_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/provider"
)

type switchBrowserDriver struct {
	fixtureAgentDriver
	id, name string
}

func (d switchBrowserDriver) Spec() domain.DriverSpec {
	spec := d.fixtureAgentDriver.Spec()
	spec.ID, spec.DisplayName = d.id, d.name
	spec.Capabilities.Workspace = true
	return spec
}

func (d switchBrowserDriver) Probe(ctx context.Context) (domain.ProviderStatus, error) {
	status, err := d.fixtureAgentDriver.Probe(ctx)
	status.Models = []domain.ProviderModel{{ID: "draft"}, {ID: "review", ThinkingLevels: []string{"low", "high"}}}
	return status, err
}

func TestTaskExecutorSwitchBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_EXECUTOR_SWITCH_E2E") != "1" {
		t.Skip("设置 AW_RUN_EXECUTOR_SWITCH_E2E=1 验证任务切换与未提交文件")
	}
	repo := answerWorkspace{root: t.TempDir()}
	repo.git(t, "init", "-q")
	repo.git(t, "commit", "--allow-empty", "-qm", "base")
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), repo.root)
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	registry := provider.NewDriverRegistry()
	t.Cleanup(func() { _ = registry.Close() })
	for _, driver := range []switchBrowserDriver{
		{fixtureAgentDriver{f.p}, "test", "星河"},
		{fixtureAgentDriver{f.p}, "morning", "晨光"},
	} {
		if err := registry.Register(driver); err != nil {
			t.Fatal(err)
		}
	}
	service, err := platform.New(f.serviceConfig, f.db, registry)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	f.s = service
	botID := f.documentBot(t, "林星")
	owner := f.joinReferenceBot(t, botID)
	area, err := service.CreateSubarea(f.ctx, f.scope, domain.SubareaInput{TaskInput: domain.TaskInput{
		Title: "修订周报导出", AssigneeMemberID: owner.ID, Kind: domain.CodingTask,
	}}, key("create-export"))
	if err != nil {
		t.Fatal(err)
	}
	const file = "report.txt"
	cancelled := make(chan string, 1)
	f.p.cancelRun = func(_ string, _ domain.ProcessIdentity, claim string) error {
		select {
		case cancelled <- claim:
		default:
			t.Error("重复请求停止旧执行")
		}
		return nil
	}
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, AcceptedAt: &at, Process: process}
		path := filepath.Join(req.CWD, file)
		if req.CWD == "" || req.CWD == repo.root || req.NativeSessionID != "" {
			t.Error("切换复用了项目目录或不兼容的原生会话")
			return receipt, domain.Forbidden
		}
		var before, after string
		switch {
		case req.ProviderID == "test" && req.Model == "":
			after = "日期"
		case req.ProviderID == "test" && req.Model == "review" && req.ThinkingLevel == "high":
			before, after = "日期", "日期,金额"
		case req.ProviderID == "morning" && req.Model == "draft":
			before, after = "日期,金额", "日期,金额,备注"
		default:
			t.Errorf("意外的执行选择 %s %s %s", req.ProviderID, req.Model, req.ThinkingLevel)
			return receipt, domain.Invalid
		}
		if before != "" && !strings.Contains(req.Prompt, "日期列已写入，金额待补。") {
			t.Error("后续执行缺少已确认的文字进度")
		}
		data, err := os.ReadFile(path)
		if before == "" && !errors.Is(err, os.ErrNotExist) || before != "" && (err != nil || string(data) != before) {
			t.Errorf("未提交进度不符，预期 %q，得到 %q，错误 %v", before, data, err)
			return receipt, domain.PreconditionFailed
		}
		if err := os.WriteFile(path, []byte(after), 0600); err != nil {
			return receipt, err
		}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return receipt, err
		}
		switch after {
		case "日期":
			ticker := time.NewTicker(100 * time.Millisecond)
			defer ticker.Stop()
			for waiting := true; waiting; {
				select {
				case <-ctx.Done():
					return receipt, ctx.Err()
				case <-ticker.C:
					targets, err := service.RunTargets(ctx, f.scope)
					if err != nil {
						return receipt, err
					}
					for _, target := range targets.Items {
						if pending := target.PendingSwitch; target.TaskID == area.ID && pending != nil && pending.Target.Model == "review" {
							waiting = false
						}
					}
				}
			}
			receipt.Text = "日期列已写入，金额待补。"
		case "日期,金额":
			select {
			case claim := <-cancelled:
				if claim != req.ClaimToken {
					t.Error("中断请求没有指向当前执行")
				}
				receipt.State = domain.RunAborted
			case <-ctx.Done():
				return receipt, ctx.Err()
			}
		default:
			receipt.Text = "已保留日期和金额，补齐备注。"
		}
		end := time.Now().UTC()
		receipt.FinishedAt = &end
		return receipt, nil
	}
	if err := service.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	runChatBrowser(t, service, os.Getenv("AW_EXECUTOR_SWITCH_EVIDENCE"), "executor-switch")
	seen := map[string]bool{}
	for _, expected := range []string{"日期", "日期,金额", "日期,金额,备注"} {
		req := nextRun(t, f.p)
		data, err := os.ReadFile(filepath.Join(req.CWD, file))
		if seen[req.CWD] || err != nil || string(data) != expected {
			t.Fatalf("切换覆盖了历史工作树，预期 %q，得到 %q，错误 %v", expected, data, err)
		}
		seen[req.CWD] = true
	}
	if len(f.p.runs) != 0 || repo.git(t, "status", "--porcelain") != "" {
		t.Fatal("切换重复启动或自动写回了项目")
	}
	bot, err := service.Bot(f.ctx, botID)
	if err != nil || bot.ProviderID != "test" || bot.Model != "" || bot.ThinkingLevel != "" {
		t.Fatal("切换改写了 Bot 默认配置")
	}
}

func TestExecutorRetryBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_EXECUTOR_SWITCH_E2E") != "1" {
		t.Skip("设置 AW_RUN_EXECUTOR_SWITCH_E2E=1 验证切换失败后的显式重试")
	}
	reset := time.Now().UTC().Add(-time.Minute)
	f := switchFixture(t, true, domain.ExecutionReceipt{
		State: domain.RunNotStarted, WriteEvidence: domain.WriteInputNotSent,
		Provider: &domain.ProviderRunEvidence{Outcome: domain.ModelQuotaExhausted, ResetsAt: &reset},
	})
	first := f.next(t)
	if err := os.WriteFile(filepath.Join(first.request.CWD, "retained"), []byte("已核对日期"), 0600); err != nil {
		t.Fatal(err)
	}
	requestSwitch(t, f, first, domain.SwitchWait)
	failedSwitch(t, f, first)
	runChatBrowser(t, f.s, os.Getenv("AW_EXECUTOR_SWITCH_EVIDENCE"), "executor-retry")
	resumed := f.next(t)
	data, err := os.ReadFile(filepath.Join(resumed.request.CWD, "retained"))
	if err != nil || string(data) != "已核对日期" || resumed.request.ProviderID != "other" || resumed.request.Model != "pro" || resumed.request.ThinkingLevel != "high" {
		t.Fatalf("从界面重试未能恢复原文件或目标执行配置，错误 %v", err)
	}
	f.complete(t, resumed)
	got, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || got.Status != domain.TaskCompleted || got.CompletedAttemptID != resumed.identity.AttemptID || len(f.p.runs) != 3 {
		t.Fatalf("重试没有在原任务完成，状态 %s，调用数 %d，错误 %v", got.Status, len(f.p.runs), err)
	}
}
