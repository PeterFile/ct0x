package platform_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/store"
)

type codeBranchFixture struct {
	fixture
	project domain.Project
	repo    answerWorkspace
	input   domain.BranchInput
}

func branchWrite(t *testing.T, path, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(path, name), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func branchFile(t *testing.T, path, name, want string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(path, name))
	if err != nil || string(got) != want {
		t.Fatalf("%s 的内容不符，实际为 %q，%v", name, got, err)
	}
}

func newCodeBranch(t *testing.T, extra bool) codeBranchFixture {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	f := newDirectFixture(t, true, nil)
	main := repositoryFixture(t, directProjectRoot(t), "")
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "资料库", RootPath: main.root, CreateDefaultChannel: true}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	repo, id := main, project.ID
	if extra {
		repo = repositoryFixture(t, directProjectRoot(t), "touch setup-ran\n")
		binding, err := f.s.AddProjectRepository(f.ctx, project.ID, domain.ProjectRepositoryInput{Name: "附加仓库", RootPath: repo.root}, key("extra"))
		if err != nil {
			t.Fatal(err)
		}
		id = binding.ID
	}
	branchWrite(t, repo.root, "report.txt", "committed")
	repo.git(t, "add", "report.txt")
	repo.git(t, "commit", "-qm", "report")
	base, err := f.s.BranchWorktreeBase(f.ctx, project.ID, id)
	if err != nil || base.BaseCommit != repo.git(t, "rev-parse", "HEAD") || base.RepositoryID != id {
		t.Fatal("预览没有选中仓库的当前提交", err)
	}
	src := domain.BranchSource{ProjectID: project.ID, ChannelID: project.DefaultChannelID, MessageID: "visible"}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		_, err := tx.InsertMessage(domain.Message{ID: src.MessageID, Scope: domain.Scope{ProjectID: project.ID, ChannelID: src.ChannelID},
			SourceKind: domain.SourceUser, SenderID: domain.LocalUser, Content: "核对报告", CreatedAt: time.Now().UTC()})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return codeBranchFixture{fixture: f, project: project, repo: repo, input: domain.BranchInput{Source: src, BotID: f.documentBot(t, "整理员"), Worktree: &base.BranchWorktreeInput}}
}

func (f codeBranchFixture) create(t *testing.T, idem string) domain.DirectChat {
	t.Helper()
	c, err := f.s.CreateBranch(f.ctx, f.input, key(idem))
	if err != nil || c.Branch == nil || c.Branch.Worktree == nil || c.Branch.Worktree.BranchWorktreeInput != *f.input.Worktree {
		t.Fatal("新分支没有固定代码基准", err)
	}
	return c
}

func (f codeBranchFixture) checkBoundary(t *testing.T, c domain.DirectChat, req domain.RunRequest) {
	t.Helper()
	data, err := filepath.EvalSymlinks(f.serviceConfig.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	code := filepath.Join(data, "direct", string(c.ID), "work", "code")
	b := req.Boundary
	if b == nil || req.CWD != filepath.Join(code, "checkout") || b.ProjectWorkDir != req.CWD ||
		!slices.Equal(b.ReadOnlyRoots, []string{filepath.Join(code, "repository.git")}) ||
		!slices.Equal(b.WorktreeMarkers, []string{filepath.Join(req.CWD, ".git")}) || len(b.WritableRoots) != 0 ||
		req.MCPURL != "" || req.MCPToken != "" {
		t.Fatal("分支未限制到独立检出、只读私有仓库及受保护的 Git 标记")
	}
	for _, path := range []string{f.project.RootPath, f.repo.root, filepath.Join(f.repo.root, ".git")} {
		if !slices.Contains(b.ProtectedHomes, path) || strings.Contains(req.Prompt, path) {
			t.Fatal("未保护源仓库或向模型泄露路径")
		}
	}
}

func TestBranchWorktreeHTTPPinsNewRequestsAndReplaysCreatedChat(t *testing.T) {
	f := newCodeBranch(t, false)
	api := libraryAPI(t, f.fixture)
	path := "/api/v1/projects/" + string(f.project.ID) + "/repositories/" + string(f.project.ID) + "/branch-base"
	if got := libraryRequest(t, api, "GET", path, "", "member", nil).Code; got != 403 {
		t.Fatalf("成员读取代码基准返回 %d", got)
	}
	preview := func() domain.BranchWorktree {
		t.Helper()
		response := libraryRequest(t, api, "GET", path, "", "", nil)
		base := libraryResponse[domain.BranchWorktree](t, response, 200)
		if response.Header().Get("Cache-Control") != "no-store" || strings.Contains(response.Body.String(), f.repo.root) ||
			base.RepositoryName != filepath.Base(f.repo.root) || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(base.SourceRevision) {
			t.Fatal("预览应只返回仓库名、标识、提交和不透明校验值")
		}
		return base
	}
	old := preview()
	if old.BranchWorktreeInput != *f.input.Worktree {
		t.Fatal("相同仓库的代码预览不稳定")
	}
	const branches = "/api/v1/direct-chats/branches"
	injected := map[string]any{"source": f.input.Source, "bot_id": f.input.BotID, "worktree": map[string]any{
		"repository_id": old.RepositoryID, "base_commit": old.BaseCommit, "source_revision": old.SourceRevision, "path": f.repo.root}}
	if got := libraryRequest(t, api, "POST", branches, "inject", "", injected).Code; got != 400 {
		t.Fatalf("客户端指定路径返回 %d", got)
	}
	advance := func(text string) {
		t.Helper()
		branchWrite(t, f.repo.root, "report.txt", text)
		f.repo.git(t, "commit", "-qam", text)
	}
	advance("preview expired")
	if got := libraryRequest(t, api, "POST", branches, "expired", "", f.input).Code; got != 412 {
		t.Fatalf("首次创建接受了过期 HEAD，返回 %d", got)
	}
	base := preview()
	if base.BaseCommit == old.BaseCommit || base.SourceRevision != old.SourceRevision {
		t.Fatal("源仓库身份与提交混为一谈")
	}
	f.input.Worktree = &base.BranchWorktreeInput
	create := func() domain.DirectChat {
		t.Helper()
		return libraryResponse[domain.DirectChat](t, libraryRequest(t, api, "POST", branches, "fixed", "", f.input), 201)
	}
	c := create()
	advance("after creation")
	branchWrite(t, f.repo.root, "draft.txt", "private")
	if replay := create(); replay.ID != c.ID || replay.Branch == nil || replay.Branch.Worktree == nil || *replay.Branch.Worktree != base {
		t.Fatal("同键重放更换了分支或固定提交")
	}
	if page, err := f.s.DirectChats(f.ctx, domain.PageQuery{}); err != nil || len(page.Items) != 1 {
		t.Fatal("拒绝过期基准或重试时产生了多余分支", err)
	}
	req, _ := branchRun(t, f.fixture, c, "读取固定报告")
	f.checkBoundary(t, c, req)
	branchFile(t, req.CWD, "report.txt", "preview expired")
	branchFile(t, f.repo.root, "report.txt", "after creation")
	if _, err := os.Lstat(filepath.Join(req.CWD, "draft.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("带入了源目录的未提交文件", err)
	}
	if got := (answerWorkspace{root: req.CWD}).git(t, "rev-parse", "HEAD"); got != base.BaseCommit {
		t.Fatal("准备时改用源仓库的新提交")
	}
}

func (f *codeBranchFixture) reopen(t *testing.T) {
	t.Helper()
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(f.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	f.db = db
	f.fixture = restartDirectFixture(t, f.fixture)
}

func TestBranchWorktreeConcurrentEditsResumeAndRetire(t *testing.T) {
	f := newCodeBranch(t, true)
	parent := f.create(t, "parent")
	if parent.Branch.Worktree.RepositoryName != "附加仓库" {
		t.Fatal("没有采用已绑定的附加仓库名称")
	}
	release := make(chan struct{})
	driver := f.executor.(*directTestDriver)
	driver.reply = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) string {
		select {
		case <-ctx.Done():
			return ""
		case <-release:
			return "各自保存"
		}
	}
	file, err := f.s.UploadDirectAttachment(f.ctx, parent.ID, "parent.txt", strings.NewReader("parent only"), "parent-file")
	if err != nil {
		t.Fatal(err)
	}
	in := domain.DirectMessageInput{Content: "[父附件](/api/v1/direct-chats/" + string(parent.ID) + "/attachments/" + string(file.ID) + "/content)", AttachmentIDs: []domain.ID{file.ID}}
	sent, err := f.s.SendDirectMessage(f.ctx, parent.ID, in, key("send-parent"))
	if err != nil {
		t.Fatal(err)
	}
	first := nextRun(t, f.p)
	f.checkBoundary(t, parent, first)
	branchFile(t, first.CWD, "attachment-"+string(file.ID), "parent only")
	branchWrite(t, first.CWD, "report.txt", "parent report")
	branchWrite(t, first.CWD, "draft.txt", "parent draft")
	f.input.Source = domain.BranchSource{DirectChatID: parent.ID, MessageID: sent.Message.ID}
	child := f.create(t, "child")
	if _, err := f.s.SendDirectMessage(f.ctx, child.ID, in, key("wrong-file")); err == nil {
		t.Fatal("子分支可以使用父附件")
	}
	f.directSend(t, child.ID, "子分支首轮")
	second := nextRun(t, f.p)
	f.checkBoundary(t, child, second)
	if first.SessionID == second.SessionID || first.CWD == second.CWD || first.NativeSessionID != "" || second.NativeSessionID != "" ||
		first.Boundary.ReadOnlyRoots[0] == second.Boundary.ReadOnlyRoots[0] || strings.Contains(second.Prompt, string(file.ID)) {
		t.Fatal("父子共用目录、原生会话或附件")
	}
	branchFile(t, second.CWD, "report.txt", "committed")
	for _, name := range []string{"draft.txt", "attachment-" + string(file.ID), "setup-ran"} {
		if _, err := os.Lstat(filepath.Join(second.CWD, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("子分支带入父文件或执行了初始化", name, err)
		}
	}
	branchWrite(t, second.CWD, "report.txt", "child report")
	branchWrite(t, second.CWD, "draft.txt", "child draft")
	close(release)
	f.directState(t, parent.ID, domain.RunSucceeded)
	f.directState(t, child.ID, domain.RunSucceeded)
	f.reopen(t)
	for _, row := range []struct {
		chat   domain.DirectChat
		before domain.RunRequest
		name   string
	}{{parent, first, "parent"}, {child, second, "child"}} {
		continued, _ := branchRun(t, f.fixture, row.chat, "重开 "+row.name)
		f.checkBoundary(t, row.chat, continued)
		if continued.CWD != row.before.CWD || continued.SessionID != row.before.SessionID ||
			continued.NativeSessionID != "native-"+string(row.before.SessionID) {
			t.Fatal("重开后没有续用各自的工作树和原生会话")
		}
		branchFile(t, continued.CWD, "report.txt", row.name+" report")
		branchFile(t, continued.CWD, "draft.txt", row.name+" draft")
	}
	branchFile(t, f.repo.root, "report.txt", "committed")
	if _, err := os.Lstat(filepath.Join(f.repo.root, "draft.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("改写了源仓库", err)
	}
	ordinary := createChatBranch(t, f.fixture, f.input.BotID, domain.BranchSource{DirectChatID: child.ID, MessageID: child.Branch.AnchorMessageID}, "普通后代")
	req, _ := branchRun(t, f.fixture, ordinary, "不继承代码")
	if ordinary.Branch.Worktree != nil || len(req.Boundary.ReadOnlyRoots) != 0 || len(req.Boundary.WorktreeMarkers) != 0 || req.CWD == second.CWD {
		t.Fatal("未选择工作树的后代继承了代码")
	}
	if _, err := f.s.DeleteScope(f.ctx, domain.Scope{ProjectID: f.project.ID}, domain.ScopeDeleteInput{ConfirmName: f.project.Name}, key("delete")); err != nil {
		t.Fatal(err)
	}
	chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{})
	if err != nil || len(chats.Items) != 3 {
		t.Fatal("永删后历史数量不符", err)
	}
	for _, c := range chats.Items {
		if !c.ReadOnly || c.ProjectID != "" || c.Branch == nil || c.ID != ordinary.ID && (c.Branch.Worktree == nil || *c.Branch.Worktree != *parent.Branch.Worktree) {
			t.Fatal("已删除项目的后代未保留只读来源和代码基准")
		}
		if history, err := f.s.DirectHistory(f.ctx, c.ID, domain.HistoryQuery{}); err != nil || len(history.Items) == 0 {
			t.Fatal("已删除项目的分支历史丢失", err)
		}
		if _, err := f.s.SendDirectMessage(f.ctx, c.ID, domain.DirectMessageInput{Content: "重发"}, key("after-delete")); !errors.Is(err, domain.Forbidden) {
			t.Fatal("允许向只读后代发送", err)
		}
		f.input.Source = domain.BranchSource{DirectChatID: c.ID, MessageID: c.LastMessageID}
		if _, err := f.s.CreateBranch(f.ctx, f.input, key("after-delete")); !errors.Is(err, domain.Forbidden) {
			t.Fatal("从已删除项目再次分支", err)
		}
	}
	if _, err := f.s.DirectAttachmentContent(f.ctx, parent.ID, file.ID); !errors.Is(err, domain.Forbidden) {
		t.Fatal("删除后仍能读取附件", err)
	}
	if _, err := f.s.BranchWorktreeBase(f.ctx, f.project.ID, f.input.Worktree.RepositoryID); !errors.Is(err, domain.NotFound) {
		t.Fatal("删除后仍能打开仓库", err)
	}
	branchFile(t, first.CWD, "draft.txt", "parent draft")
	branchFile(t, second.CWD, "draft.txt", "child draft")
}

func (f codeBranchFixture) rejectSend(t *testing.T, c domain.DirectChat, content string) {
	t.Helper()
	before, err := f.s.DirectHistory(f.ctx, c.ID, domain.HistoryQuery{})
	if err != nil {
		t.Fatal(err)
	}
	for _, idem := range []string{content, "new-send"} {
		if _, err := f.s.SendDirectMessage(f.ctx, c.ID, domain.DirectMessageInput{Content: content}, key(idem)); err == nil {
			t.Fatal("旧回执或新发送绕过了分支工作树校验")
		}
	}
	after, err := f.s.DirectHistory(f.ctx, c.ID, domain.HistoryQuery{})
	if err != nil || len(before.Items) != len(after.Items) {
		t.Fatal("拒绝发送后仍写入消息", err)
	}
	select {
	case <-f.p.runs:
		t.Fatal("校验失败后仍交给驱动")
	default:
	}
}

func TestBranchWorktreeRevalidatesDynamicPrimaryAndCapabilities(t *testing.T) {
	f := newCodeBranch(t, false)
	c := f.create(t, "primary")
	other := repositoryFixture(t, directProjectRoot(t), "")
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "无关项目", RootPath: other.root}, key("other"))
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := f.s.BranchWorktreeBase(f.ctx, project.ID, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	in := f.input
	in.Worktree = &foreign.BranchWorktreeInput
	if _, err := f.s.CreateBranch(f.ctx, in, key("foreign")); !errors.Is(err, domain.NotFound) {
		t.Fatal("允许跨项目选择仓库", err)
	}
	if _, err := f.s.BranchWorktreeBase(f.ctx, f.project.ID, project.ID); !errors.Is(err, domain.NotFound) {
		t.Fatal("允许跨项目预览仓库", err)
	}
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	driver := f.executor.(*directTestDriver)
	driver.status.Capabilities.Workspace = false
	f.fixture = restartDirectFixture(t, f.fixture)
	if _, err := f.s.CreateBranch(f.ctx, f.input, key("primary")); !errors.Is(err, domain.Conflict) {
		t.Fatal("工作目录能力失效仍取得创建回执", err)
	}
	f.rejectSend(t, c, "能力已失效")
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	driver.status.Capabilities.Workspace = true
	driver.status.Capabilities.Direct = false
	driver.status.Capabilities.OrdinaryKernel = true
	f.fixture = restartDirectFixture(t, f.fixture)
	req, _ := branchRun(t, f.fixture, c, "沙箱执行")
	if !req.OrdinaryKernel {
		t.Fatal("未沿用普通内核的沙箱")
	}
	f.checkBoundary(t, c, req)
	branchWrite(t, req.CWD, "draft.txt", "preserve")
	git := filepath.Join(f.repo.root, ".git")
	if err := os.Rename(git, git+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(other.root, ".git"), git); err != nil {
		t.Fatal(err)
	}
	f.rejectSend(t, c, "沙箱执行")
	if _, err := f.s.CreateBranch(f.ctx, f.input, key("primary")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatal("重试时未检查原仓库的 Git 共享目录", err)
	}
	branchFile(t, req.CWD, "draft.txt", "preserve")
}

func TestBranchWorktreeRefusesReplacedCheckoutWithoutRebuilding(t *testing.T) {
	f := newCodeBranch(t, false)
	c := f.create(t, "edits")
	req, _ := branchRun(t, f.fixture, c, "首次执行")
	f.checkBoundary(t, c, req)
	branchWrite(t, req.CWD, "report.txt", "edited")
	branchWrite(t, req.CWD, "draft.txt", "draft")
	tree := answerWorkspace{root: req.CWD}
	tree.git(t, "update-index", "--skip-worktree", "report.txt")
	f.rejectSend(t, c, "首次执行")
	tree.git(t, "update-index", "--no-skip-worktree", "report.txt")
	if got := f.create(t, "edits"); got.ID != c.ID {
		t.Fatal("修复索引后创建了新分支")
	}
	before := req.CWD + ".old"
	if err := os.Rename(req.CWD, before); err != nil {
		t.Fatal(err)
	}
	f.reopen(t)
	f.rejectSend(t, c, "首次执行")
	if _, err := os.Lstat(req.CWD); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("重新创建了缺失的检出", err)
	}
	if err := os.Mkdir(req.CWD, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(before, ".git"), filepath.Join(req.CWD, ".git")); err != nil {
		t.Fatal(err)
	}
	f.rejectSend(t, c, "首次执行")
	if _, err := f.s.CreateBranch(f.ctx, f.input, key("edits")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatal("创建回执接受了被替换的工作目录", err)
	}
	branchFile(t, before, "report.txt", "edited")
	branchFile(t, before, "draft.txt", "draft")
}

func TestBranchWorktreeLaunchRejectsChangedMarker(t *testing.T) {
	f := newCodeBranch(t, true)
	c := f.create(t, "marker")
	req, _ := branchRun(t, f.fixture, c, "首次执行")
	f.checkBoundary(t, c, req)
	branchWrite(t, req.CWD, "draft.txt", "draft")
	driver := f.executor.(*directTestDriver)
	driver.before = func() {
		if err := os.WriteFile(filepath.Join(req.CWD, ".git"), []byte("gitdir: invalid\n"), 0600); err != nil {
			t.Error(err)
		}
	}
	f.directSend(t, c.ID, "启动前改动标记")
	f.directState(t, c.ID, domain.RunFailed)
	f.rejectSend(t, c, "首次执行")
	branchFile(t, req.CWD, "draft.txt", "draft")
	branchFile(t, req.CWD, ".git", "gitdir: invalid\n")
}

func TestBranchWorktreeHoldsReceiptAfterRepositoryRevoked(t *testing.T) {
	f := newCodeBranch(t, true)
	c := f.create(t, "revoke")
	driver := f.executor.(*directTestDriver)
	driver.finish = func(req domain.RunRequest, receipt *domain.ExecutionReceipt) error {
		_, err := f.s.RemoveProjectRepository(f.ctx, f.project.ID, f.input.Worktree.RepositoryID, key("remove"))
		if err != nil {
			t.Error(err)
		}
		return nil
	}
	f.directSend(t, c.ID, "撤权前的消息")
	req := nextRun(t, f.p)
	f.checkBoundary(t, c, req)
	f.directState(t, c.ID, domain.RunUnknown)
	f.reopen(t)
	f.rejectSend(t, c, "撤权前的消息")
	if _, err := f.s.CreateBranch(f.ctx, f.input, key("revoke")); !errors.Is(err, domain.NotFound) {
		t.Fatal("撤权后重放创建回执", err)
	}
	if page, err := f.s.DirectHistory(f.ctx, c.ID, domain.HistoryQuery{}); err != nil || page.Items[0].SourceKind != domain.SourceUser {
		t.Fatal("撤权后发布了晚回执", err)
	}
	branchFile(t, req.CWD, "report.txt", "committed")
}

func TestBranchWorktreeQueuedRevocationStopsBeforeExport(t *testing.T) {
	f := newCodeBranch(t, true)
	c := f.create(t, "queued")
	release := make(chan struct{})
	driver := f.executor.(*directTestDriver)
	driver.reply = func(ctx context.Context, _ domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		select {
		case <-ctx.Done():
			return ""
		case <-release:
			return "已核对"
		}
	}
	for _, title := range []string{"甲", "乙"} {
		busy := f.directChat(t, f.input.BotID, "", title)
		f.directSend(t, busy.ID, title)
		nextRun(t, f.p)
	}
	f.directSend(t, c.ID, "等待授权复核")
	f.directState(t, c.ID, domain.DirectQueued)
	if _, err := f.s.RemoveProjectRepository(f.ctx, f.project.ID, f.input.Worktree.RepositoryID, key("remove")); err != nil {
		t.Fatal(err)
	}
	close(release)
	f.directState(t, c.ID, domain.RunFailed)
	f.rejectSend(t, c, "等待授权复核")
	if _, err := os.Lstat(filepath.Join(f.serviceConfig.DataDir, "direct", string(c.ID), "work")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("队列认领之前已撤权，仍准备了工作树", err)
	}
}

func TestBranchWorktreePreservesUnregisteredFiles(t *testing.T) {
	f := newCodeBranch(t, false)
	c := f.create(t, "interrupted")
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		msg, err := tx.InsertDirectMessage(domain.Message{ID: "pending", DirectChatID: c.ID, SenderID: domain.LocalUser,
			SourceKind: domain.SourceUser, Content: "准备期间中断", CreatedAt: time.Now().UTC()})
		if err != nil {
			return err
		}
		if err := tx.EnqueueDirectTurn("pending-turn", msg); err != nil {
			return err
		}
		turn, err := tx.DirectTurn("pending-turn")
		if err != nil {
			return err
		}
		turn.State, turn.Process.BootID, turn.ClaimToken = domain.RunStarting, "launch-gated:direct-test-boot", "current"
		if err := tx.UpdateDirectTurn(turn, ""); err != nil {
			return err
		}
		turn.ClaimToken = "expired"
		if err := tx.BindBranchCheckout(turn, strings.Repeat("a", 64)); !errors.Is(err, domain.PreconditionFailed) {
			t.Fatal("过期认领仍可绑定工作树", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	checkout := filepath.Join(f.serviceConfig.DataDir, "direct", string(c.ID), "work", "code", "checkout")
	if err := os.MkdirAll(checkout, 0700); err != nil {
		t.Fatal(err)
	}
	branchWrite(t, checkout, "draft.txt", "unconfirmed")
	f.reopen(t)
	f.directState(t, c.ID, domain.RunFailed)
	f.directSend(t, c.ID, "恢复中断的准备")
	status := f.directState(t, c.ID, domain.RunFailed)
	if !strings.Contains(status.Reason, "工作树") || !strings.Contains(status.Reason, "保留") || strings.Contains(status.Reason, checkout) {
		t.Fatalf("未说明检出失败并保留文件，或泄露了本机路径 %q", status.Reason)
	}
	select {
	case <-f.p.runs:
		t.Fatal("未确认归属的工作树仍交给驱动")
	default:
	}
	branchFile(t, checkout, "draft.txt", "unconfirmed")
	if _, err := os.Lstat(filepath.Join(checkout, ".git")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("覆盖了未登记的工作树", err)
	}
}

func TestBranchWorktreeRechecksAccountQuotaAndBudgetOnRetry(t *testing.T) {
	f := newCodeBranch(t, true)
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	f.executor.(*directTestDriver).status.Models = []domain.ProviderModel{{ID: "analysis", ThinkingLevels: []string{"high"}}}
	f.fixture = restartDirectFixture(t, f.fixture)
	f.input.Model = &domain.BotModel{ProviderID: "test", Model: "analysis", ThinkingLevel: "high"}
	c := f.create(t, "code-account")
	original, _ := branchRun(t, f.fixture, c, "起草")
	f.checkBoundary(t, c, original)
	branchWrite(t, original.CWD, "draft.txt", "保留草稿")
	account, err := f.s.CreateProviderAccount(f.ctx, domain.ProviderAccountInput{ProviderID: "test", Label: "复核账号"}, key("account"))
	if err != nil {
		t.Fatal(err)
	}
	yes := true
	if _, err := f.s.UpdateProviderAccount(f.ctx, account.ID, domain.ProviderAccountUpdate{Revision: 1, Default: &yes}, key("assign")); err != nil {
		t.Fatal(err)
	}
	current, _ := branchRun(t, f.fixture, c, "复核")
	b := current.Boundary
	if current.AccountID != account.ID || current.AccountRevision != 1 || current.SessionID == original.SessionID || current.NativeSessionID != "" ||
		current.CWD != original.CWD || current.Model != "analysis" || current.ThinkingLevel != "high" || current.AccountHome == "" ||
		b == nil || !slices.Equal(b.WritableRoots, []string{current.AccountHome}) || !slices.Equal(b.ReadOnlyRoots, original.Boundary.ReadOnlyRoots) ||
		!slices.Equal(b.WorktreeMarkers, original.Boundary.WorktreeMarkers) {
		t.Fatal("切换默认账号未更换执行身份，或改变了已选择的基准和写入边界")
	}
	quota := func(used float64) {
		t.Helper()
		if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
			return tx.SaveAccountQuota(domain.AccountQuota{QuotaTarget: domain.QuotaTarget{ProviderID: "test", AccountID: account.ID},
				AuthRevision: 1, Status: "ok", UpdatedAt: time.Now().UTC(), Windows: []domain.QuotaWindow{{Key: "primary", UsedPercent: used}}})
		}); err != nil {
			t.Fatal(err)
		}
	}
	quota(100)
	f.rejectSend(t, c, "复核")
	quota(0)
	if _, err := f.s.SaveBudgets(f.ctx, budgetConfig(), key("no-analysis-price")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CreateBranch(f.ctx, f.input, key("code-account")); !errors.Is(err, domain.Conflict) {
		t.Fatal("旧回执绕过当前模型预算", err)
	}
	f.rejectSend(t, c, "复核")
	branchFile(t, original.CWD, "draft.txt", "保留草稿")
}
