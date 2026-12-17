package platform_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func referenceFixture(t *testing.T) (fixture, domain.Task) {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"docs/导出.md", ".env.local", "README.md"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("正文不进入提示词"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(root, ".env.local"), filepath.Join(root, "导出链接")); err != nil {
		t.Fatal(err)
	}
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	owner := f.member(t, "测试成员", domain.Permanent)
	setChatDefault(t, f, owner.ID, "set default")
	task, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "旧版 CSV", Description: "订单历史背景"}, key("old"))
	if err != nil {
		t.Fatal(err)
	}
	return f, task
}

func TestReferencePickerBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_REFERENCES_E2E") != "1" {
		t.Skip("set AW_RUN_REFERENCES_E2E=1")
	}
	f, _ := referenceFixture(t)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_REFERENCES_EVIDENCE"), "references")
	run := nextRun(t, f.p)
	if !strings.Contains(run.Prompt, "docs/导出.md") || !strings.Contains(run.Prompt, "订单历史背景") || strings.Contains(run.Prompt, "正文不进入提示词") {
		t.Fatal("未传递明确引用的来源，或复制了文件正文")
	}
}

func TestMessageReferences(t *testing.T) {
	f, task := referenceFixture(t)
	files, err := f.s.ReferenceFiles(f.ctx, f.scope, "", "导出")
	if err != nil || len(files.Items) != 1 || files.Items[0].Path != "docs/导出.md" || files.Items[0].CopyID != f.scope.ProjectID || files.Items[0].CopyName != "项目原目录" {
		t.Fatalf("文件选择错误 %+v %v", files, err)
	}
	for i, ref := range []domain.MessageReference{
		{Kind: "file", Path: "../private", CopyID: f.scope.ProjectID},
		{Kind: "file", Path: ".env.local", CopyID: f.scope.ProjectID},
		{Kind: "file", Path: "导出链接", CopyID: f.scope.ProjectID},
		{Kind: "file", Path: "README.md", CopyID: "other"},
		{Kind: "task", TaskID: task.ID, Revision: task.Revision + 1},
		{Kind: "task", TaskID: "unknown"},
	} {
		if _, err := f.s.SendMessage(f.ctx, f.scope, domain.MessageInput{Content: "只讨论", References: []domain.MessageReference{ref}}, key("invalid"+string(rune('a'+i)))); err == nil {
			t.Errorf("未拒绝无效引用 %+v", ref)
		}
	}
	input := domain.MessageInput{Content: "只讨论背景", References: []domain.MessageReference{files.Items[0], {Kind: "task", TaskID: task.ID, Title: "伪造来源", Excerpt: "伪造正文"}}}
	sent := f.message(t, input, key("references"))
	page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: sent.Message.ID})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("查找原消息失败 %v", err)
	}
	got := page.Items[0]
	if got.Content != input.Content || got.TaskID != "" || len(got.References) != 2 || got.References[1].Title != task.Title || got.References[1].Revision != task.Revision || !strings.Contains(got.References[1].Excerpt, task.Description) {
		t.Fatalf("背景丢失或污染路由 %+v", got)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	run := nextRun(t, f.p)
	if !strings.Contains(run.Prompt, "docs/导出.md") || !strings.Contains(run.Prompt, "订单历史背景") || strings.Contains(run.Prompt, "伪造") || strings.Contains(run.Prompt, "正文不进入提示词") {
		t.Fatal("未送入正确的背景信息")
	}
}

func TestReferenceCopiesVerifyIdentity(t *testing.T) {
	f := sealedWorktree(t, false, false)
	api := libraryAPI(t, f.fixture)
	channel := channelAPI(f.scope)
	picker := channel + "/references?task_id=" + string(f.task.ID) + "&q=note.txt"
	files := libraryResponse[domain.ReferenceFiles](t, libraryRequest(t, api, "GET", picker, "", "", nil), 200)
	if len(files.Items) != 2 || files.Items[0].CopyID != f.scope.ProjectID || files.Items[1].CopyID != f.attempt.ID {
		t.Fatalf("重启后未找到原目录和工作树的同名文件 %+v", files)
	}
	for i, root := range []string{filepath.Dir(f.note), f.attempt.Worktree.Path} {
		if err := os.Rename(root, root+".original"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(root, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("同名替换文件"), 0600); err != nil {
			t.Fatal(err)
		}
		if got := libraryRequest(t, api, "GET", picker, "", "", nil); got.Code != 412 {
			t.Errorf("替换第 %d 个目录后选择文件得到 HTTP %d", i, got.Code)
		}
		in := domain.MessageInput{Content: "对比文件", References: files.Items[i : i+1]}
		if got := libraryRequest(t, api, "POST", channel+"/messages", "stale-"+string(files.Items[i].CopyID), "", in); got.Code != 412 {
			t.Errorf("替换第 %d 个目录后发送引用得到 HTTP %d", i, got.Code)
		}
		if err := os.Rename(root, root+".replacement"); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(root+".original", root); err != nil {
			t.Fatal(err)
		}
	}
	input := domain.MessageInput{Content: "仅对比两份文件", RecipientMemberIDs: []domain.ID{f.task.AssigneeMemberID}, References: files.Items}
	response := libraryRequest(t, api, "POST", channel+"/messages", "compare", "", input)
	compared := libraryResponse[domain.MessageResult](t, response, 201)
	if strings.Contains(response.Body.String(), f.attempt.Worktree.Path) {
		t.Fatal("消息持久化了本机绝对路径")
	}
	nextRun(t, f.p)
	f.p.run = nil
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	run := nextRun(t, f.p)
	packet := readTurn(t, run)
	if len(packet.ReferenceRoots) != 1 || packet.ReferenceRoots[f.attempt.ID] != f.attempt.Worktree.Path || run.CWD == f.attempt.Worktree.Path {
		t.Fatal("未向运行器提供其他副本的已核实位置，或切换了当前工作目录")
	}
	if !strings.Contains(packet.Instructions, "copy_id") || !strings.Contains(packet.Instructions, "source is unavailable") || !strings.Contains(packet.Instructions, "same name") {
		t.Error("跨副本引用缺少来源不可用时不得替换同名文件的指引")
	}
	waitForContextRun(t, f.fixture, f.scope, f.task.AssigneeMemberID, compared.Message.ID)
	f.message(t, domain.MessageInput{Content: "再看看当前目录", RecipientMemberIDs: input.RecipientMemberIDs}, key("current"))
	next := nextRun(t, f.p)
	current := readTurn(t, next)
	if run.SystemPrompt != next.SystemPrompt || run.SessionID != next.SessionID || next.NativeSessionID == "" || len(current.ReferenceRoots) != 0 ||
		strings.Contains(current.Instructions, "reference_roots") {
		t.Fatal("再次只看当前目录时未沿用原会话或仍带有上轮的跨副本指引")
	}
}
