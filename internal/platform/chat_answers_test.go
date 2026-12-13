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
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/webassets"
)

func TestChatAnswerSourceAndReplay(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	ask := fmt.Sprintf(`{"task_id":%q,"idempotency_key":"direct","question":"导出选项","items":%s}`, f.task.ID, exportQuestions)
	d := toolResponse[domain.Decision](t, f.tool(owner, domain.MemberMCPPath, "propose_task_decision", ask))
	path := "/api/v1/me/decisions/" + string(d.ID) + "/answer"
	const text = "只看工作日，用表格显示所有列"
	reply := func(scope domain.Scope, message domain.ID, version int64) string {
		return fmt.Sprintf(`{"version":%d,"text":%q,"chat_source":{"project_id":%q,"channel_id":%q,"message_id":%q}}`,
			version, text, scope.ProjectID, scope.ChannelID, message)
	}
	for i, body := range []string{
		reply(domain.Scope{ProjectID: "other", ChannelID: d.ChannelID}, d.SourceMessageID, d.Version),
		reply(domain.Scope{ProjectID: d.ProjectID, ChannelID: "other"}, d.SourceMessageID, d.Version),
		reply(d.Scope, "other", d.Version), reply(d.Scope, d.SourceMessageID, d.Version+1),
	} {
		response[any](t, f.request(http.MethodPost, path, body, fmt.Sprintf("bad-source-%d", i), ""), http.StatusPreconditionFailed)
	}
	results := make(chan *httptest.ResponseRecorder, 2)
	chat := reply(d.Scope, d.SourceMessageID, d.Version)
	for key, body := range map[string]string{"quote": chat, "inbox": fmt.Sprintf(`{"version":%d,"text":%q}`, d.Version, text)} {
		go func() { results <- f.request(http.MethodPost, path, body, key, "") }()
	}
	first := response[domain.Decision](t, <-results, http.StatusOK)
	second := response[domain.Decision](t, <-results, http.StatusOK)
	retry := response[domain.Decision](t, f.request(http.MethodPost, path, chat, "quote", ""), http.StatusOK)
	if first.AnswerID == "" || first.AnswerID != second.AnswerID || first.AnswerID != retry.AnswerID {
		t.Fatal("聊天与收件箱没有共用同一份回执")
	}
	close(owner.release)
	resumed := f.next(t)
	defer close(resumed.release)
	run, err := f.s.AgentRun(f.ctx, resumed.identity.TurnID)
	if err != nil || run.MemberID != d.OwnerMemberID || run.TaskID != d.TaskID || run.Trigger == nil ||
		run.Trigger.ID != first.AnswerMessageID || run.Trigger.ReplyToMessageID != d.SourceMessageID || run.Trigger.Content != text {
		t.Fatalf("续办的任务没有收到原问题及答复 %v", err)
	}
}

func TestChatAnswerDoesNotGrantAccess(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "执行成员", domain.Permanent)
	grant := writeGrant(t, f, member.ID, "current grant")
	proposal := policyDirectoryProposal(grant, routeproposal.WorkspaceWrite)
	proposal.SpeakerNames = []string{member.Name}
	request := f.routedMessage(t, domain.MessageInput{Content: "请修改文件 GRANT-101。"}, key("request"), proposal)
	choice := grantDecisionChoice(t, request.Decision, grant)
	d := request.Decision
	path := "/api/v1/me/decisions/" + string(d.ID) + "/answer"
	body := map[string]any{"version": d.Version, "option_index": choice, "text": "同意", "chat_source": map[string]any{
		"project_id": d.ProjectID, "channel_id": d.ChannelID, "message_id": d.SourceMessageID,
	}}
	libraryResponse[domain.Problem](t, libraryRequest(t, libraryAPI(t, f), http.MethodPost, path, "forged", "", body), http.StatusPreconditionFailed)
	assertOnlyGrantDecisionPending(t, f, d.ID)
}

func TestChatAnswersBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_CHAT_ANSWERS_E2E") != "1" {
		t.Skip("设置 AW_RUN_CHAT_ANSWERS_E2E=1 运行聊天作答浏览器验证")
	}
	f := newFixture(t)
	member := f.member(t, "导出成员", domain.Permanent)
	f.message(t, domain.MessageInput{Content: "导出一份样本", RecipientMemberIDs: []domain.ID{member.ID}}, key("choose-export"))
	var answers atomic.Int32
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		result := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return result, err
		}
		id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return result, err
		}
		run, err := f.s.AgentRun(ctx, id.TurnID)
		if err != nil || run.Trigger == nil || run.MemberID != member.ID {
			return result, fmt.Errorf("本轮收件人与原问题不匹配 %v", err)
		}
		ask := func(question string, items ...domain.QuestionItem) error {
			_, err := f.s.CallMemberTool(ctx, id, domain.MemberCall{Name: domain.ToolProposeTaskDecision, PayloadSHA256: key(question).PayloadSHA256,
				Input: domain.ToolProposeDecisionInput{ToolWrite: domain.ToolWrite{IdempotencyKey: question}, Question: question, Items: items}})
			return err
		}
		if run.Trigger.SourceKind == domain.SourcePolicy && run.Trigger.ReplyToMessageID != "" {
			if run.Trigger.QuoteExcerpt == "" || run.Trigger.QuotedSourceKind != domain.SourceMember {
				return result, fmt.Errorf("答复缺少原问题引文")
			}
			answers.Add(1)
		}
		switch run.Trigger.Content {
		case "导出一份样本":
			err = ask("选择导出格式", domain.QuestionItem{ID: "format", Text: "选择导出格式", Kind: domain.QuestionSingle,
				Options: []domain.QuestionOption{{ID: "csv", Label: "CSV"}, {ID: "json", Label: "JSON"}}})
		case "我选 CSV":
			if err = ask("是否另外备份？"); err == nil {
				err = ask("纳入周末样本吗？")
			}
		case "只看工作日":
			result.Text = "已按选择继续导出"
		default:
			return result, fmt.Errorf("出现意外聊天投递")
		}
		done := time.Now().UTC()
		result.FinishedAt = &done
		return result, err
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
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	evidence := os.Getenv("AW_CHAT_ANSWERS_EVIDENCE")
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
	cmd := exec.CommandContext(t.Context(), "bash", filepath.Join(root, "live-chat.sh"), "http://"+listener.Addr().String(), root, "chat-answers")
	cmd.Dir = evidence
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("聊天作答浏览器验证失败 %v\n%s", err, out)
	}
	pending, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(pending.Items) != 1 || pending.Items[0].Question.Text != "是否另外备份？" || answers.Load() != 2 {
		t.Fatalf("答复触发了其他工作，剩余待答 %d，续办 %d，错误 %v", len(pending.Items), answers.Load(), err)
	}
}
