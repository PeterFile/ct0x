package platform_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/webassets"
)

const (
	liveQueuedMessage = "请接着确认旧版 CSV 的列名"
	liveQueuedReply   = "旧版 CSV 的列名已经确认"
	liveCSVRequest    = "请开始修复导出列顺序，必须兼容旧版 CSV"
	liveCSVSummary    = "旧版 CSV 列顺序已经修复"
)

func TestLiveChatBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_LIVE_CHAT_E2E") != "1" {
		t.Skip("set AW_RUN_LIVE_CHAT_E2E=1 to run the local Chromium flow")
	}
	var routeUnavailable atomic.Bool
	router := testMessageRouter(func(ctx context.Context, request routeproposal.Request) (routeproposal.Proposal, error) {
		if routeUnavailable.Load() {
			return routeproposal.Proposal{}, errors.New("离线路由夹具已暂停")
		}
		return fixtureDiscussion(ctx, request)
	})
	f := newFixtureWithRouter(t, router, "")
	fallback := f
	fallback.scope = f.fixtureChannel(t, "历史频道", "legacy channel without administrator")
	fallback.member(t, "导出开发", domain.Permanent)
	worker := f.member(t, "导出开发", domain.Permanent)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true,
		AllowPreparation: true, AllowAutoText: true, CoordinatorMemberID: worker.ID}, key("allow CSV text task")); err != nil {
		t.Fatal(err)
	}
	content := "空导出应保留表头。"
	artifact, err := f.s.PublishArtifact(f.ctx, f.scope, domain.PublishInput{Name: "导出说明.txt", Content: &content}, key("live export attachment"))
	if err != nil {
		t.Fatal(err)
	}
	var imageBuffer bytes.Buffer
	if err := png.Encode(&imageBuffer, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	imageContent := imageBuffer.String()
	if _, err := f.s.PublishArtifact(f.ctx, f.scope, domain.PublishInput{Name: "导出截图.png", Content: &imageContent}, key("live export image")); err != nil {
		t.Fatal(err)
	}
	attachment := fmt.Sprintf("/api/v1/projects/%s/channels/%s/artifacts/%s/versions/%s/content",
		f.scope.ProjectID, f.scope.ChannelID, artifact.ArtifactID, artifact.ID)
	reviewer := f.member(t, "导出复核", domain.Permanent)
	toolStart := make(chan struct{})
	finishFailure := make(chan struct{})
	stopped := make(chan domain.ID, 1)
	advance := make(chan struct{})
	var advanced sync.Once
	f.p.run = func(ctx context.Context, request domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		started := time.Now().UTC()
		result := domain.ExecutionReceipt{State: domain.RunUnknown, Process: process, NativeSessionID: "fixture"}
		tool := domain.ProviderToolActivity{Key: "fixture-tool-key", Kind: domain.LiveCommand, State: domain.LiveToolRunning,
			LiveToolDetails: domain.LiveToolDetails{Name: "bash", Summary: "go test"}}
		for _, event := range []domain.ProviderEvent{
			{Process: &process}, {NativeSessionID: "fixture", AcceptedAt: &started},
		} {
			if err := emit(event); err != nil {
				return result, err
			}
		}
		result.AcceptedAt = &started
		identity, err := f.s.AuthenticateMember(ctx, request.MCPToken)
		if err != nil {
			return result, err
		}
		record, err := f.s.AgentRun(ctx, identity.TurnID)
		if err != nil {
			return result, err
		}
		if identity.MemberID == reviewer.ID && record.Trigger != nil && record.Trigger.Content == "请并行复核" {
			if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Text: "正在比对两份样本", Phase: domain.LiveResponding}}); err != nil {
				return result, err
			}
			ticker := time.NewTicker(30 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return result, ctx.Err()
				case <-ticker.C:
					current, err := f.s.AgentRun(ctx, identity.TurnID)
					if err != nil {
						return result, err
					}
					if current.State == domain.RunCancelRequested {
						finished := time.Now().UTC()
						result.State, result.FinishedAt = domain.RunAborted, &finished
						stopped <- identity.TurnID
						return result, nil
					}
				}
			}
		}
		if record.Trigger != nil && record.Trigger.Content == "请检查失败后的答复" {
			tool.State = domain.LiveToolFailed
			result.Text = "检查命令未成功，请查看日志后再试。"
			for _, part := range []domain.ProviderActivity{
				{Tool: &tool, Phase: domain.LiveWorking},
				{Text: result.Text, Phase: domain.LiveResponding},
			} {
				if err := emit(domain.ProviderEvent{Activity: &part}); err != nil {
					return result, err
				}
			}
			select {
			case <-finishFailure:
			case <-ctx.Done():
				return result, ctx.Err()
			}
			finished := time.Now().UTC()
			result.State, result.FinishedAt = domain.RunSucceeded, &finished
			return result, nil
		}
		if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Text: "先核对导出路径", Phase: domain.LiveResponding}}); err != nil {
			return result, err
		}
		select {
		case <-toolStart:
		case <-ctx.Done():
			return result, ctx.Err()
		}
		if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Tool: &tool, Phase: domain.LiveWorking}}); err != nil {
			return result, err
		}
		if strings.Contains(request.Prompt, liveCSVRequest) {
			handled, err := performLiveCSVWork(ctx, f, request)
			if err != nil {
				t.Errorf("CSV 夹具执行失败：%v", err)
				return result, err
			}
			if handled {
				finished := time.Now().UTC()
				result.State, result.FinishedAt = domain.RunSucceeded, &finished
				return result, nil
			}
		}
		if strings.Contains(request.Prompt, "本轮模拟故障") {
			result.State = domain.RunFailed
			result.Reason = "合成验证工具失败"
			if strings.Contains(request.Prompt, "隐藏技术诊断") {
				result.Reason = "无法访问 /private/host/synthetic-secret"
			}
		} else {
			select {
			case <-advance:
			case <-ctx.Done():
				return result, ctx.Err()
			}
			tool.State = domain.LiveToolSucceeded
			if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{
				Text: "，已经完成验证。", Phase: domain.LiveResponding, Tool: &tool,
			}}); err != nil {
				return result, err
			}
			result.State = domain.RunSucceeded
			result.Text = "已完成 `go test`。 [导出说明.txt](" + attachment + ")\n\n```bash\ngo test ./...\n```"
			if strings.Contains(request.Prompt, liveQueuedMessage) {
				result.Text = liveQueuedReply
			} else if strings.Contains(request.Prompt, "离线直接投递") {
				result.Text = "已收到明确发给我的消息"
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
	for action, gate := range map[string]chan struct{}{"start-tool": toolStart, "finish-failure": finishFailure} {
		release := sync.OnceFunc(func() { close(gate) })
		mux.HandleFunc("POST /__fixture/"+action, func(w http.ResponseWriter, _ *http.Request) {
			release()
			w.WriteHeader(http.StatusNoContent)
		})
	}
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
	mux.HandleFunc("POST /__fixture/disconnect-events", func(w http.ResponseWriter, _ *http.Request) {
		disconnect()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /__fixture/reconnect-events", func(w http.ResponseWriter, _ *http.Request) {
		reconnected.Do(func() { close(reconnect) })
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /__fixture/advance", func(w http.ResponseWriter, r *http.Request) {
		advanced.Do(func() { close(advance) })
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		ticker := time.NewTicker(25 * time.Millisecond)
		defer ticker.Stop()
		for {
			page, err := f.s.History(ctx, f.scope, domain.HistoryQuery{})
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if slices.ContainsFunc(page.Items, func(m domain.Message) bool {
				return m.SourceKind == domain.SourceMember && m.Content == liveQueuedReply
			}) {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			select {
			case <-ctx.Done():
				http.Error(w, "未收到已排队消息的回复", http.StatusGatewayTimeout)
				return
			case <-ticker.C:
			}
		}
	})
	mux.HandleFunc("POST /__fixture/route-unavailable", func(w http.ResponseWriter, _ *http.Request) {
		routeUnavailable.Store(true)
		w.WriteHeader(http.StatusNoContent)
	})
	server.Handler = mux
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	evidence := os.Getenv("AW_LIVE_CHAT_E2E_EVIDENCE")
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
	command := exec.CommandContext(t.Context(), "bash", filepath.Join(root, "live-chat.sh"), "http://"+listener.Addr().String(), root)
	command.Dir = evidence
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("聊天浏览器验收失败：%v\n%s", err, output)
	}
	select {
	case id := <-stopped:
		run, err := f.s.AgentRun(f.ctx, id)
		if err != nil || run.State != domain.RunAborted || run.MemberID != reviewer.ID || run.ReplyMessageID != "" {
			t.Fatalf("复核成员停止回执异常，状态 %s，错误 %v", run.State, err)
		}
	default:
		t.Fatal("缺少复核成员停止请求")
	}
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 1 || tasks.Items[0].Status != domain.TaskAccepted {
		t.Fatalf("待决接纳后的任务状态：%+v %v", tasks.Items, err)
	}
	taskID := tasks.Items[0].ID
	submissions, err := f.s.Submissions(f.ctx, f.scope, taskID, domain.PageQuery{})
	if err != nil || len(submissions.Items) != 1 || len(submissions.Items[0].Artifacts) != 1 {
		t.Fatalf("提交的固定成果版本：%+v %v", submissions.Items, err)
	}
	reviews, err := f.s.Reviews(f.ctx, f.scope, taskID, domain.PageQuery{})
	if err != nil || len(reviews.Items) != 1 || reviews.Items[0].SubmissionID != submissions.Items[0].ID ||
		reviews.Items[0].Outcome != domain.ReviewAccepted || reviews.Items[0].Reason != "已核对旧版 CSV 列名和顺序" {
		t.Fatalf("提交对应的用户验收：%+v %v", reviews.Items, err)
	}
	t.Logf("聊天浏览器验收通过，证据目录 %s", evidence)
}

func performLiveCSVWork(ctx context.Context, f fixture, request domain.RunRequest) (bool, error) {
	identity, err := f.s.AuthenticateMember(ctx, request.MCPToken)
	if err != nil {
		return false, err
	}
	call := func(name domain.ToolName, input any) (any, error) {
		return f.s.CallMemberTool(ctx, identity, domain.MemberCall{Name: name, Input: input, PayloadSHA256: key(string(name)).PayloadSHA256})
	}
	if identity.TaskID == "" {
		run, err := f.s.AgentRun(ctx, identity.TurnID)
		if err != nil || run.Trigger == nil || run.Trigger.Content != liveCSVRequest {
			return false, err
		}
		out, err := call(domain.ToolCreateTask, domain.ToolCreateTaskInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: "propose-csv"}, SourceMessageID: run.Trigger.ID,
			Title: "修复导出列顺序", AcceptanceQuote: "必须兼容旧版 CSV",
		})
		if err != nil {
			return false, err
		}
		if out.(domain.MessageResult).Task == nil {
			return false, errors.New("CSV 请求未准入")
		}
		return true, nil
	}
	content := "城市,地区\n北京,华北\n"
	published, err := call(domain.ToolPublishArtifact, domain.ToolPublishInput{
		ToolWrite:    domain.ToolWrite{IdempotencyKey: "publish-csv"},
		PublishInput: domain.PublishInput{Name: "旧版导出样本.csv", Content: &content},
	})
	if err != nil {
		return false, err
	}
	artifact := published.(domain.ArtifactVersion)
	_, err = call(domain.ToolSubmitResult, domain.ToolSubmitInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "submit-csv"}, Summary: liveCSVSummary,
		Artifacts: []domain.ArtifactRef{{ArtifactID: artifact.ArtifactID, VersionID: artifact.ID}},
	})
	return err == nil, err
}
