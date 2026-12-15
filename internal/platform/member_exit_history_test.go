package platform_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"agentworkspace/internal/domain"
)

func TestTemporaryMemberExitPreservesSpeechFileAndUnsettledAttempt(t *testing.T) {
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), t.TempDir())
	member := f.member(t, "临时调查员", domain.Temporary)
	project, err := f.s.Project(f.ctx, f.scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	authorizeReplayWriteTask(t, f, f.scope, member, "请修改报告文件")
	startConsoleProvider(t, f)
	id := nextConsoleRun(t, f)

	const progress = "已核对本期报告"
	_, err = f.s.CallMemberTool(f.ctx, id, domain.MemberCall{Name: domain.ToolSendMessage, PayloadSHA256: key("progress").PayloadSHA256,
		Input: domain.ToolSendMessageInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "progress"}, Content: progress}})
	if err != nil {
		t.Fatal(err)
	}
	body := "报告正文"
	if err := os.WriteFile(filepath.Join(project.RootPath, "report.txt"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CancelAttempt(f.ctx, id.ProjectID, id.AttemptID, key("cancel")); err != nil {
		t.Fatal(err)
	}
	left, err := f.s.LeaveMember(f.ctx, f.scope, member.ID, key("leave"))
	if err != nil || left.Status != domain.MemberLeft {
		t.Fatalf("member exit = %v, %v", left.Status, err)
	}

	history, err := f.s.History(f.ctx, id.Scope, domain.HistoryQuery{})
	if err != nil || !slices.ContainsFunc(history.Items, func(m domain.Message) bool {
		return m.SenderID == member.ID && m.Content == progress
	}) {
		t.Fatalf("member speech missing after exit: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(project.RootPath, "report.txt"))
	if err != nil || string(data) != body {
		t.Fatalf("成员退出后文件不一致 %v", err)
	}
	run, err := f.s.AgentRun(f.ctx, id.TurnID)
	if err != nil || run.MemberID != member.ID {
		t.Fatalf("成员退出后丢失运行记录 %v", err)
	}
	pending, err := f.s.UnknownAttempts(f.ctx, id.Scope, domain.PageQuery{})
	if err != nil || !slices.ContainsFunc(pending.Items, func(a domain.UnknownAttempt) bool {
		return a.ID == id.AttemptID && a.TurnID == id.TurnID && a.Process == process &&
			(a.State == domain.RunUnknown || a.State == domain.RunCancelRequested)
	}) {
		t.Fatalf("unsettled member attempt after exit = %+v, %v", pending.Items, err)
	}
}
