package platform_test

import (
	"context"
	"fmt"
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

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/webassets"
)

func TestInboxBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_INBOX_E2E") != "1" {
		t.Skip("set AW_RUN_INBOX_E2E=1 to run local Chromium")
	}
	f := newFixture(t)
	var scopes []domain.Scope
	for _, project := range []string{"支付团队", "结算团队"} {
		p, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: project}, key(project))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"日常", "验收", "数据分析", "技术评审", "设计与交付", "长标题频道里的技术评审和跨项目协作记录与跟进事项"} {
			channel, err := f.s.CreateChannel(f.ctx, p.ID, domain.ChannelInput{Name: name}, key(project+name))
			if err != nil {
				t.Fatal(err)
			}
			local := f
			local.scope = domain.Scope{ProjectID: p.ID, ChannelID: channel.ID}
			scopes = append(scopes, local.scope)
			member := local.member(t, "小夏", domain.Permanent)
			local.message(t, domain.MessageInput{Content: "核对导出范围", RecipientMemberIDs: []domain.ID{member.ID}}, key(project+name+"核对"))
		}
	}
	continued := "已按决定继续核对" + strings.Repeat("\n\n已排除周末样本。", 40)
	var continuations atomic.Int32
	continueAnswer := make(chan struct{})
	f.p.run = func(ctx context.Context, request domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		result := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return result, err
		}
		id, err := f.s.AuthenticateMember(ctx, request.MCPToken)
		if err != nil {
			return result, err
		}
		run, err := f.s.AgentRun(ctx, id.TurnID)
		if err != nil || run.Trigger == nil {
			return result, fmt.Errorf("缺少来源消息 %v", err)
		}
		switch run.Trigger.Content {
		case "核对导出范围":
			_, err = f.s.CallMemberTool(ctx, id, domain.MemberCall{Name: domain.ToolProposeTaskDecision, PayloadSHA256: key("gap").PayloadSHA256, Input: domain.ToolProposeDecisionInput{
				ToolWrite: domain.ToolWrite{IdempotencyKey: "gap"}, Question: "是否纳入周末样本？", Facts: "已核对工作日，增加周末样本会影响导出范围。",
			}})
			if err != nil {
				t.Errorf("提出决定失败 %v", err)
				return result, err
			}
		case "再看一次":
			result.Text = "点击全部已读后到达的新消息"
		case "只看工作日":
			if id.Scope != scopes[0] || run.Trigger.SourceKind != domain.SourcePolicy {
				t.Errorf("决定未回到原频道")
			}
			continuations.Add(1)
			select {
			case <-continueAnswer:
			case <-ctx.Done():
				return result, ctx.Err()
			}
			result.Text = continued
		default:
			t.Errorf("出现意外续办")
		}
		done := time.Now().UTC()
		result.FinishedAt = &done
		return result, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		page, err := f.s.PendingDecisions(f.ctx, domain.Scope{}, domain.PageQuery{Limit: 100})
		return err == nil && len(page.Items) == len(scopes)
	})
	evidence := os.Getenv("AW_INBOX_EVIDENCE")
	if evidence == "" {
		evidence = t.TempDir()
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
	streams, disconnect := context.WithCancel(t.Context())
	t.Cleanup(disconnect)
	mux := http.NewServeMux()
	mux.Handle("/", original)
	mux.HandleFunc("POST /__fixture/continue", func(w http.ResponseWriter, r *http.Request) {
		close(continueAnswer)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/v1/events", func(w http.ResponseWriter, r *http.Request) {
		if streams.Err() == nil {
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			stop := context.AfterFunc(streams, cancel)
			defer stop()
			r = r.WithContext(ctx)
		}
		original.ServeHTTP(w, r)
	})
	mux.HandleFunc("POST /__fixture/disconnect", func(w http.ResponseWriter, _ *http.Request) {
		disconnect()
		w.WriteHeader(http.StatusNoContent)
	})
	server.Handler = mux
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	root, err := filepath.Abs("../../web/e2e")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "bash", filepath.Join(root, "live-chat.sh"), "http://"+listener.Addr().String(), root, "inbox")
	cmd.Dir = evidence
	if err := os.MkdirAll(cmd.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("浏览器验收失败 %v\n%s", err, out)
	}
	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	api := reopenDecisionREST(t, f)
	get := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		return libraryRequest(t, api, http.MethodGet, path, "", "", nil)
	}
	pending := libraryResponse[domain.Page[domain.Decision]](t, get("/api/v1/me/pending-decisions"), http.StatusOK)
	receipts := libraryResponse[domain.Page[domain.Decision]](t, get("/api/v1/me/pending-decisions?status=answered"), http.StatusOK)
	if len(pending.Items) != 11 || len(receipts.Items) != 1 || receipts.Items[0].Scope != scopes[0] || receipts.Items[0].AnswerText != "只看工作日" ||
		receipts.Items[0].AnswerProgress != domain.AnswerResumed || continuations.Load() != 1 {
		t.Fatalf("待决 %d，回执 %d，续办 %d", len(pending.Items), len(receipts.Items), continuations.Load())
	}
	history := libraryResponse[domain.Page[domain.Message]](t, get(channelAPI(scopes[0])+"/history"), http.StatusOK)
	answers := 0
	for _, m := range history.Items {
		if m.SourceKind == domain.SourcePolicy && m.Content == "只看工作日" {
			answers++
			if m.ID != receipts.Items[0].AnswerMessageID || m.ReplyToMessageID != receipts.Items[0].SourceMessageID {
				t.Fatal("答复与决定的来源不一致")
			}
		}
	}
	if answers != 1 {
		t.Fatalf("频道答复数 %d", answers)
	}
	list := libraryResponse[[]domain.InboxChannel](t, get(inboxPath), http.StatusOK)
	messages := libraryResponse[domain.Page[domain.InboxMessage]](t, get(channelAPI(scopes[0])+"/inbox"), http.StatusOK)
	if len(list) != 1 || list[0].Scope != scopes[0] || list[0].Unread != 2 || len(messages.Items) != 2 ||
		messages.Items[1].Content != "点击全部已读后到达的新消息" || messages.Items[0].Content != continued {
		t.Fatalf("重启后没有保留标记时新到的消息与续办结果，未读频道 %d，未读消息 %d", len(list), len(messages.Items))
	}
	t.Log("重启后 11 项待决、1 条回执、1 条答复、续办 1 次、2 条未读。")
}
