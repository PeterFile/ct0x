package platform_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

func TestProjectViewProtectsGitAndUserFiles(t *testing.T) {
	root := directProjectRoot(t)
	repo := answerWorkspace{root: root}
	repo.git(t, "init", "-q")
	for _, file := range []string{"draft", "staged", "tracked"} {
		writeProjectFile(t, root, file, "base")
	}
	writeProjectFile(t, root, ".gitignore", "ignored\n")
	repo.git(t, "add", ".")
	repo.git(t, "commit", "-qm", "base")
	writeProjectFile(t, root, "staged", "staged")
	repo.git(t, "add", "staged")
	for _, file := range []string{"draft", "unknown", "ignored"} {
		writeProjectFile(t, root, file, file)
	}
	index := projectFileText(t, root, ".git/index")
	head := repo.git(t, "rev-parse", "HEAD")
	f, a, b, ready := independentProject(t, root)
	f.message(t, domain.MessageInput{Content: "你们各自更新需要维护的配置"}, key("change"))
	runs := takeBudgetedDiscussionRuns(t, ready, f.scope, a, b)
	dir := runs[a.ID].request.CWD
	for _, file := range []string{"draft", "unknown", "staged"} {
		if projectFileText(t, dir, file) != file {
			t.Fatalf("未带入用户文件 %s", file)
		}
		writeProjectFile(t, dir, file, "overwrite")
	}
	for _, file := range []string{".git", "ignored"} {
		if _, err := os.Stat(filepath.Join(dir, file)); !os.IsNotExist(err) {
			t.Fatalf("不应复制 %s", file)
		}
	}
	writeProjectFile(t, dir, "ignored", "overwrite")
	writeProjectFile(t, dir, "useful", "new")
	if err := os.Remove(filepath.Join(dir, "tracked")); err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, runs[b.ID].request.CWD, "other", "second")
	runs[a.ID].finish <- "文件均已替换"
	runs[b.ID].finish <- "写入 other"
	first := awaitProjectReceipt(t, f, runs[a.ID].id.TurnID)
	second := awaitProjectReceipt(t, f, runs[b.ID].id.TurnID)
	if first.Reply == nil || strings.Contains(first.Reply.Content, "均已替换") || !strings.Contains(first.Reply.Content, "useful") ||
		!strings.Contains(first.Reply.Content, "冲突") || second.Reply == nil || second.Reply.Content != "写入 other" {
		t.Fatalf("冲突或正常结果有误 %+v %+v", first.Reply, second.Reply)
	}
	for file, want := range map[string]string{"draft": "draft", "unknown": "unknown", "ignored": "ignored", "staged": "staged", "tracked": "base", "useful": "new", "other": "second", ".git/index": index} {
		if projectFileText(t, root, file) != want {
			t.Fatalf("文件版本错误 %s", file)
		}
	}
	if repo.git(t, "rev-parse", "HEAD") != head {
		t.Fatal("项目提交发生变化")
	}
	page, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{RunID: first.ID})
	if err != nil || len(page.Items) != 1 || !page.Items[0].Partial || len(page.Items[0].Files) != 5 {
		t.Fatalf("未保留可核实的增改和被拦截的写入 %+v %v", page, err)
	}
	for _, file := range page.Items[0].Files {
		if file.Path == "ignored" || (file.Path == "useful") != (file.Attribution == "isolated") {
			t.Errorf("文件归属有误 %+v", file)
		}
	}
}

func TestProjectViewLostReceiptHoldsClaims(t *testing.T) {
	root := directProjectRoot(t)
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	fault := &runReceiptFaultStore{Store: f.db, state: domain.RunSucceeded, hit: make(chan domain.ID, 1)}
	s, err := platform.New(f.serviceConfig, fault, f.p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	f.s = s
	a := f.member(t, "甲", domain.Permanent)
	f.member(t, "乙", domain.Permanent)
	ready := budgetedDiscussionProvider(f)
	if err := s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	in := domain.MessageInput{Content: "新建配置", RecipientMemberIDs: []domain.ID{a.ID}}
	msg := f.message(t, in, key("create")).Message
	run := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
	writeProjectFile(t, run.request.CWD, "config", "before crash")
	run.finish <- "成功"
	waitFor(t, func() bool {
		r, err := f.s.AgentRun(f.ctx, run.id.TurnID)
		return err == nil && r.State == domain.RunUnknown && r.Reply == nil && !r.HasChanges
	})
	if !fault.fired.Load() || len(nodeBehaviorClaims(t, f, run.id.TurnID)) != 1 || projectFileText(t, root, "config") != "before crash" {
		t.Fatal("提交失败后没有保存原写入或占用")
	}
	if f.message(t, in, key("create")).Message.ID != msg.ID || len(f.p.runs) != 1 {
		t.Fatal("重复运行了未对账的请求")
	}
	f.p.inspect.Store(domain.ProcessAbsent)
	_, err = s.ReconcileAttempt(f.ctx, f.scope.ProjectID, run.id.TurnID, domain.ReconcileInput{Process: process, Mode: domain.ReconcileNoWriteOps}, key("inspect"))
	var problem domain.Problem
	if !errors.As(err, &problem) || problem.Code != domain.PreconditionRequired || problem.NativeReview == nil || problem.NativeReview.Count != 1 || problem.NativeReview.Paths[0] != "config" {
		t.Fatalf("没有核对写入记录 %v", err)
	}
	if _, err := os.Stat(run.request.CWD); err != nil {
		t.Fatal("回执未落盘就清理了副本")
	}
}

func TestProjectViewNestedInIgnoredDirectory(t *testing.T) {
	parent := directProjectRoot(t)
	repo := answerWorkspace{root: parent}
	repo.git(t, "init", "-q")
	writeProjectFile(t, parent, ".gitignore", ".local/\n")
	root := filepath.Join(parent, ".local", "demo")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, root, "existing", "draft")
	f, a, _, ready := independentProject(t, root)
	f.message(t, domain.MessageInput{Content: "阅读项目再新建报告"}, key("report"))
	run := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
	if projectFileText(t, run.request.CWD, "existing") != "draft" {
		t.Fatal("用户明确选中的子项目不可读")
	}
	writeProjectFile(t, run.request.CWD, "existing", "changed")
	writeProjectFile(t, run.request.CWD, "report", "new")
	run.finish <- "已写入"
	awaitProjectReceipt(t, f, run.id.TurnID)
	if projectFileText(t, root, "existing") != "draft" || projectFileText(t, root, "report") != "new" {
		t.Fatal("修改了已有草稿或没有新建文件")
	}
}

func TestIndependentOpinionsRespectFileHold(t *testing.T) {
	root := directProjectRoot(t)
	f, a, b, ready := independentProject(t, root)
	source := f.message(t, domain.MessageInput{Content: "你们分别说说各自看法，不要改文件"}, key("no-writes")).Message
	runs := takeBudgetedDiscussionRuns(t, ready, f.scope, a, b)
	for id, run := range runs {
		writeProjectFile(t, run.request.CWD, "notes", string(id))
		run.finish <- "我建议保留现状。"
	}
	for _, run := range runs {
		got := awaitProjectReceipt(t, f, run.id.TurnID)
		if got.Reply == nil || got.Reply.ReplyToMessageID != source.ID || got.HasChanges {
			t.Fatal("没有分别引用原话答复，或产生了文件变更")
		}
	}
	if _, err := os.Stat(filepath.Join(root, "notes")); !os.IsNotExist(err) {
		t.Fatal("口头意见轮次写入项目")
	}
}
