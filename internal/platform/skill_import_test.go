package platform_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

func writeImportFixture(t *testing.T, root, name, resource string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Join(dir, "references"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(skillMarkdown(name, "逐项核查来源")), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "references", "sample.txt"), []byte(resource), 0600); err != nil {
		t.Fatal(err)
	}
}

const importsPath = "/api/v1/skill-imports"

func TestSkillImportPreviewIsReadOnly(t *testing.T) {
	f := newFixture(t)
	server := libraryAPI(t, f)
	root := t.TempDir()
	writeImportFixture(t, root, "source-review", "初始资料")
	response := libraryRequest(t, server, "POST", importsPath+"/preview", "preview", "", map[string]string{"kind": "local", "location": root})
	preview := libraryResponse[domain.SkillImportPreview](t, response, 200)
	if len(preview.Items) != 1 || preview.Location != filepath.Base(root) || strings.Contains(response.Body.String(), root) {
		t.Fatalf("预览没有隔离本机路径或遗漏技能，得到 %s", response.Body.String())
	}
	skill := preview.Items[0].Skill
	if skill.ID == "" || skill.Name != "source-review" || !strings.Contains(skill.Content, "逐项核查来源") || len(skill.Resources) != 1 || skill.Resources[0] != "references/sample.txt" {
		t.Fatalf("技能预览缺少正文或资源 %+v", skill)
	}
	page, err := f.s.Skills(f.ctx, domain.Scope{}, "", domain.PageQuery{})
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("预览期间技能库被改变 %+v %v", page, err)
	}
}

func previewImport(t *testing.T, f fixture, input domain.SkillPreviewInput) (domain.SkillImportPreview, domain.SkillImportInput) {
	t.Helper()
	response := libraryRequest(t, libraryAPI(t, f), "POST", importsPath+"/preview", "preview", "", input)
	preview := libraryResponse[domain.SkillImportPreview](t, response, 200)
	request := domain.SkillImportInput{SkillPreviewInput: input, Commit: preview.Commit}
	for _, item := range preview.Items {
		choice := domain.SkillImportSelection{
			SnapshotID: item.Skill.ID, Name: item.Skill.Name, ContentSHA256: item.Skill.ContentSHA256,
			CurrentID: item.CurrentID, CurrentCommit: item.CurrentCommit,
		}
		if item.DirectoryRevision != "" {
			choice.DirectoryRevision = &item.DirectoryRevision
		}
		request.Items = append(request.Items, choice)
	}
	return preview, request
}

func confirmImport(t *testing.T, f fixture, input domain.SkillImportInput, key string) []domain.SkillSnapshot {
	t.Helper()
	response := libraryRequest(t, libraryAPI(t, f), "POST", importsPath, key, "", input)
	result := libraryResponse[domain.Page[domain.SkillSnapshot]](t, response, 201)
	if len(result.Items) != len(input.Items) {
		t.Fatalf("确认导入后返回了 %d 个技能，期望 %d", len(result.Items), len(input.Items))
	}
	return result.Items
}

func TestSkillImportLocalBatchAndVersionReceipts(t *testing.T) {
	root := t.TempDir()
	f := newFixture(t)
	server := libraryAPI(t, f)
	input := domain.SkillPreviewInput{ProjectID: f.scope.ProjectID, SkillImportSource: domain.SkillImportSource{Kind: domain.LocalSkillImport, Location: root}}
	writeImportFixture(t, root, "check-link", "A")
	writeImportFixture(t, root, "index-csv", "A")
	preview, first := previewImport(t, f, input)
	if len(preview.Items) != 2 || preview.Items[0].Skill.Name != "check-link" || preview.Items[0].CurrentID != "" {
		t.Fatalf("预览结果不符 %+v", preview)
	}
	writeImportFixture(t, root, "index-csv", "B")
	if res := libraryRequest(t, server, "POST", importsPath, "changed", "", first); res.Code != 412 {
		t.Fatalf("预览后资源变化没有阻止批量导入 %d", res.Code)
	}
	if page, err := f.s.Skills(f.ctx, f.scope, "", domain.PageQuery{}); err != nil || len(page.Items) != 0 {
		t.Fatalf("批量导入失败后仍有部分写入 %+v %v", page, err)
	}
	_, first = previewImport(t, f, input)
	latest := confirmImport(t, f, first, "confirm")
	a := latest[0]
	reopenFixture(t, &f)
	server = libraryAPI(t, f)
	if a.ID != preview.Items[0].Skill.ID || a.ProjectID != f.scope.ProjectID || a.ChannelID != "" || a.Source != domain.ProjectDraftSkill ||
		!strings.HasPrefix(a.SourceURI, "import/local/") || strings.Contains(a.SourceURI, root) || len(a.Resources) != 1 {
		t.Fatalf("项目导入的来源或范围不正确 %+v", a)
	}
	update := domain.SkillPreviewInput{ProjectID: a.ProjectID, SnapshotID: a.ID}
	writeImportFixture(t, root, "check-link", "B")
	next, request := previewImport(t, f, update)
	if len(next.Items) != 1 || next.Items[0].CurrentID != a.ID || next.Items[0].Skill.ContentSHA256 == a.ContentSHA256 {
		t.Fatalf("仅变更资源后更新预览不正确 %+v", next)
	}
	b := confirmImport(t, f, request, "update")[0]
	if b.ID == a.ID || b.SourceURI != a.SourceURI {
		t.Fatalf("更新未保存为同一来源的新快照 %+v", b)
	}
	if res := libraryRequest(t, server, "POST", importsPath, "other-editor", "", request); res.Code != 412 {
		t.Fatalf("过期的当前版本仍能提交 %d", res.Code)
	}
	if res := libraryRequest(t, server, "POST", importsPath, "confirm", "", request); res.Code != 409 {
		t.Fatalf("重用幂等键覆盖了原始回执 %d", res.Code)
	}
	if err := os.Rename(root, root+"-unavailable"); err != nil {
		t.Fatal(err)
	}
	if replayed := confirmImport(t, f, first, "confirm"); replayed[0].ID != a.ID {
		t.Fatalf("原始来源移除后导入重试没有返回原回执 %+v", replayed)
	}
	page, err := f.s.Skills(f.ctx, f.scope, "check-link", domain.PageQuery{})
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != b.ID {
		t.Fatalf("导入列表没有选中当前版 %+v %v", page, err)
	}
	prefix := "/api/v1/skills/" + string(a.ID)
	query := "?project_id=" + string(a.ProjectID)
	history := libraryResponse[domain.SkillVersions](t, libraryRequest(t, server, "GET", prefix+"/versions"+query+"&limit=1", "", "", nil), 200)
	if history.CurrentID != b.ID || len(history.Items) != 1 || history.Items[0].ID != b.ID || history.NextCursor == "" || history.Location != filepath.Base(root) {
		t.Fatalf("历史版本或隐私化来源不正确 %+v", history)
	}
	older := libraryResponse[domain.SkillVersions](t, libraryRequest(t, server, "GET", prefix+"/versions"+query+"&before="+history.NextCursor, "", "", nil), 200)
	if len(older.Items) != 1 || older.Items[0].ID != a.ID || older.Items[0].Content == "" || len(older.Items[0].Resources) != 1 {
		t.Fatalf("旧版无法读取 %+v", older)
	}
	for _, path := range []string{prefix, prefix + "/versions"} {
		if response := libraryRequest(t, server, "GET", path, "", "", nil); response.Code != 404 {
			t.Fatalf("项目技能在工作区可读 %s %d", path, response.Code)
		}
	}
	rollback := domain.SkillRollbackInput{ProjectID: a.ProjectID, CurrentID: b.ID}
	snapshot := libraryResponse[domain.SkillSnapshot](t, libraryRequest(t, server, "POST", prefix+"/rollback", "rollback", "", rollback), 200)
	if snapshot.ID != a.ID || !snapshot.CreatedAt.Equal(a.CreatedAt) {
		t.Fatalf("回滚未选回原快照 %+v", snapshot)
	}
	if response := libraryRequest(t, server, "POST", prefix+"/rollback", "stale", "", rollback); response.Code != 412 {
		t.Fatalf("过期回滚请求仍被接受 %d", response.Code)
	}
	if page, err := f.s.Skills(f.ctx, f.scope, "check-link", domain.PageQuery{}); err != nil || len(page.Items) != 1 || page.Items[0].ID != a.ID {
		t.Fatalf("回滚后的激活版不正确 %+v %v", page, err)
	}
	if err := os.Rename(root+"-unavailable", root); err != nil {
		t.Fatal(err)
	}
}

func TestSkillImportLocalGitResourceAndIsolation(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "user.name=fixture", "-c", "user.email=fixture@example.com"}, args...)...)
		cmd.Dir = root
		cmd.Env = []string{"HOME=" + root, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
		data, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s %v %s", args[0], err, data)
		}
		return strings.TrimSpace(string(data))
	}
	git("init", "--template=", "--quiet")
	dir := filepath.Join(root, "skills")
	writeImportFixture(t, dir, "git-review", "已提交资料")
	if err := os.WriteFile(filepath.Join(root, ".gitattributes"), []byte("skills/git-review/references/sample.txt export-ignore\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-qm", "first")
	firstCommit := git("rev-parse", "HEAD")
	input := domain.SkillPreviewInput{SkillImportSource: domain.SkillImportSource{Kind: domain.GitSkillImport, Location: root, Subdir: "skills"}}
	preview, first := previewImport(t, f, input)
	if preview.Commit != firstCommit || len(preview.Items) != 1 || len(preview.Items[0].Skill.Resources) != 1 {
		t.Fatalf("Git 预览遗漏已提交资源 %+v", preview)
	}
	writeImportFixture(t, dir, "git-review", "尚未提交")
	a := confirmImport(t, f, first, "install")[0]
	changeWatch(t, f, a, true, "git-watch", 400)
	if a.ID != preview.Items[0].Skill.ID || a.Commit != firstCommit || a.ProjectID != "" || a.Source != domain.UserSkill {
		t.Fatalf("Git 导入受未提交内容干扰 %+v", a)
	}
	git("add", ".")
	git("commit", "-qm", "second")
	git("gc", "--quiet")
	_, second := previewImport(t, f, domain.SkillPreviewInput{SnapshotID: a.ID})
	if second.Commit == firstCommit || second.Items[0].ContentSHA256 == a.ContentSHA256 || second.Items[0].CurrentID != a.ID {
		t.Fatalf("Git 更新没有识别资源变化 %+v", second)
	}
	git("commit", "--allow-empty", "-qm", "change commit only")
	if res := libraryRequest(t, libraryAPI(t, f), "POST", importsPath, "outdated", "", second); res.Code != 412 {
		t.Fatalf("提交号变化后导入没有拒绝 %d", res.Code)
	}
	_, third := previewImport(t, f, domain.SkillPreviewInput{SnapshotID: a.ID})
	b := confirmImport(t, f, third, "update")[0]
	if b.ID == a.ID || b.Commit != third.Commit {
		t.Fatalf("Git 更新后快照不正确 %+v", b)
	}
	if _, err := f.s.SkillVersions(f.ctx, f.scope.ProjectID, b.ID, domain.PageQuery{}); !errors.Is(err, domain.NotFound) {
		t.Fatalf("项目可以直接管理工作区来源 %v", err)
	}
	if response := libraryRequest(t, libraryAPI(t, f), "POST", importsPath+"/preview", "test", "member", input); response.Code != 403 {
		t.Fatalf("成员凭据不应能够预览本机的任意目录 %d", response.Code)
	}
}

func TestSkillImportRollbackKeepsRunningAndRestoredResources(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	const name = "pinned-review"
	writeImportFixture(t, root, name, "初版原文")
	binary := []byte{0xfe, 0x0, 0xff}
	large := strings.Repeat("资料🙂", 110000)
	files := map[string][]byte{"long": []byte(large), "big-image": bytes.Repeat(binary, 300000), "image": binary}
	for file, content := range files {
		if err := os.WriteFile(filepath.Join(root, name, "references", file), content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	_, initial := previewImport(t, f, domain.SkillPreviewInput{ProjectID: f.scope.ProjectID, SkillImportSource: domain.SkillImportSource{Kind: domain.LocalSkillImport, Location: root}})
	a := confirmImport(t, f, initial, "initial")[0]
	changeWatch(t, f, a, true, "watch-pinned", 200)
	writeImportFixture(t, root, name, "新版原文")
	_, update := previewImport(t, f, domain.SkillPreviewInput{ProjectID: a.ProjectID, SnapshotID: a.ID})
	b := confirmImport(t, f, update, "update")[0]
	if b.LocalWatch != domain.SkillWatching {
		t.Fatalf("手动更新后没有保留监听 %q", b.LocalWatch)
	}
	if err := os.RemoveAll(filepath.Join(root, name)); err != nil {
		t.Fatal(err)
	}

	release := make(chan struct{}, 1)
	ready := make(chan struct{}, 1)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "native"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		ready <- struct{}{}
		select {
		case <-ctx.Done():
		case <-release:
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Text: "已核对", Process: process}, nil
	}
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "审校", Role: "查阅资料", ProviderID: "test", Skills: []string{name}, Tools: []domain.ToolName{domain.ToolLoadSkill}}, key("member"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	server := libraryAPI(t, f)
	start := func(label string, want domain.ID) domain.RunRequest {
		t.Helper()
		f.message(t, domain.MessageInput{Content: label, RecipientMemberIDs: []domain.ID{member.ID}}, key(label))
		req := nextRun(t, f.p)
		var packet struct {
			IDs []domain.ID `json:"skill_snapshot_ids"`
		}
		if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil || len(packet.IDs) != 1 || packet.IDs[0] != want {
			t.Fatalf("本轮应选择 %s，实际 %v %v", want, packet.IDs, err)
		}
		select {
		case <-ready:
		case <-time.After(4 * time.Second):
			t.Fatal("运行未就绪")
		}
		return req
	}
	load := func(req domain.RunRequest, snapshot domain.ID, resource string, offset int) domain.ToolLoadSkillResult {
		t.Helper()
		args := map[string]any{"snapshot_id": snapshot, "resource": "references/" + resource}
		if offset != 0 {
			args["offset"] = offset
		}
		rpc := libraryRequest(t, server, "POST", domain.MemberMCPPath, "", req.MCPToken, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "load_skill",
				"arguments": args}})
		return libraryToolPayload[domain.ToolLoadSkillResult](t, libraryResponse[libraryRPCResult](t, rpc, 200), false)
	}
	running := start("请先核对当前资料", b.ID)
	if _, err := f.s.RollbackSkill(f.ctx, a.ID, domain.SkillRollbackInput{ProjectID: a.ProjectID, CurrentID: b.ID}, key("rollback")); err != nil {
		t.Fatal(err)
	}
	if got := load(running, b.ID, "sample.txt", 0); got.Content != "新版原文" || got.Skill.ID != b.ID || got.NextOffset != 0 {
		t.Fatalf("正在运行的快照遭回滚替换 %+v", got)
	}
	release <- struct{}{}
	waitFor(t, func() bool {
		page, err := f.s.AgentRuns(f.ctx, f.scope, member.ID, domain.PageQuery{})
		return err == nil && len(page.Items) == 1 && page.Items[0].State == domain.RunSucceeded
	})
	restored := start("请按回滚后的资料核对", a.ID)
	if got := load(restored, a.ID, "sample.txt", 0); got.Content != "初版原文" || got.Skill.ID != a.ID || got.NextOffset != 0 {
		t.Fatalf("新一轮没有加载原始资源 %+v", got)
	}
	if got := load(restored, a.ID, "image", 0); got.Encoding != "base64" || got.Content != base64.StdEncoding.EncodeToString(binary) {
		t.Fatalf("非文本资源字节不一致 %+v", got)
	}
	for _, file := range []string{"long", "big-image"} {
		var all []byte
		for {
			part := load(restored, a.ID, file, len(all))
			if part.Content == "" || part.Skill.ID != a.ID || part.Skill.Content != "" || (len(all) == 0 && part.NextOffset == 0) {
				t.Fatalf("大资源没有分段或重复发送正文 %q 偏移 %d", file, len(all))
			}
			if file == "big-image" {
				raw, err := base64.StdEncoding.DecodeString(part.Content)
				if err != nil || part.Encoding != "base64" {
					t.Fatalf("二进制资源未按段编码 %v", err)
				}
				all = append(all, raw...)
			} else {
				if !utf8.ValidString(part.Content) || part.Encoding != "" {
					t.Fatal("文本分段不是 UTF-8")
				}
				all = append(all, part.Content...)
			}
			if part.NextOffset == 0 {
				break
			}
			if part.NextOffset != len(all) || len(all) >= len(files[file]) {
				t.Fatalf("资源下一字节偏移不正确 %d", part.NextOffset)
			}
		}
		if !bytes.Equal(files[file], all) {
			t.Fatalf("回滚后分段读取的资源内容不符 %q", file)
		}
	}
	release <- struct{}{}
}

func TestSkillImportConfirmationChecksConflictsAtCommit(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	writeImportFixture(t, root, "case-one", "资料")
	writeImportFixture(t, root, "case-two", "资料")
	source := domain.SkillPreviewInput{SkillImportSource: domain.SkillImportSource{Kind: domain.LocalSkillImport, Location: root}}
	_, request := previewImport(t, f, source)
	if _, err := f.s.SaveSkill(f.ctx, domain.SkillInput{Name: "case-two", Content: skillMarkdown("case-two", "已有技能")}, key("manual")); err != nil {
		t.Fatal(err)
	}
	if response := libraryRequest(t, libraryAPI(t, f), "POST", importsPath, "conflict", "", request); response.Code != 409 {
		t.Fatalf("其他来源已存在同名技能仍然导入 %d", response.Code)
	}
	if page, err := f.s.Skills(f.ctx, domain.Scope{}, "", domain.PageQuery{}); err != nil || len(page.Items) != 1 || page.Items[0].Name != "case-two" {
		t.Fatalf("冲突之后仍有部分写入 %+v %v", page, err)
	}
	preview, request := previewImport(t, f, source)
	if len(preview.Items) != 2 || preview.Items[0].Skill.Conflict || !preview.Items[1].Skill.Conflict {
		t.Fatalf("预览没有正确标记重名冲突 %+v", preview)
	}
	request.Items = request.Items[:1]
	if got := confirmImport(t, f, request, "selected"); got[0].Name != "case-one" {
		t.Fatalf("导入遗漏用户选择 %+v", got)
	}
}

func TestSkillImportProjectDeletionIsolatesWorkspaceSource(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	writeImportFixture(t, root, "handover", "初始资料")
	input := domain.SkillPreviewInput{SkillImportSource: domain.SkillImportSource{Kind: domain.LocalSkillImport, Location: root}}
	_, install := previewImport(t, f, input)
	global := confirmImport(t, f, install, "global")[0]
	input.ProjectID = f.scope.ProjectID
	_, projectInstall := previewImport(t, f, input)
	project := confirmImport(t, f, projectInstall, "project")[0]
	if project.ID == global.ID || project.SourceURI == global.SourceURI {
		t.Fatal("不同归属共享同一技能来源")
	}
	if _, err := f.s.DeleteScope(f.ctx, domain.Scope{ProjectID: f.scope.ProjectID}, domain.ScopeDeleteInput{ConfirmName: "测试"}, key("delete project")); err != nil {
		t.Fatal(err)
	}
	if response := libraryRequest(t, libraryAPI(t, f), "POST", importsPath, "project", "", projectInstall); response.Code != 404 {
		t.Fatalf("能恢复已删除项目的技能内容 %d", response.Code)
	}
	if _, err := f.s.SkillVersions(f.ctx, f.scope.ProjectID, project.ID, domain.PageQuery{}); !errors.Is(err, domain.NotFound) {
		t.Fatalf("仍能读取已删除项目的历史 %v", err)
	}
	preview, _ := previewImport(t, f, domain.SkillPreviewInput{SnapshotID: global.ID})
	if len(preview.Items) != 1 || preview.Items[0].CurrentID != global.ID {
		t.Fatal("删除项目导致工作区技能不可更新")
	}
	if data, err := os.ReadFile(filepath.Join(root, "handover", "references", "sample.txt")); err != nil || string(data) != "初始资料" {
		t.Fatalf("来源文件受到影响 %v", err)
	}
}

func TestSkillImportRejectsMovedLocalSkillAndMissingIdentity(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	writeImportFixture(t, root, "review", "相同内容")
	input := domain.SkillPreviewInput{SkillImportSource: domain.SkillImportSource{Kind: domain.LocalSkillImport, Location: root}}
	first, confirm := previewImport(t, f, input)
	server := libraryAPI(t, f)
	submit := func(key string) {
		t.Helper()
		response := libraryRequest(t, server, "POST", importsPath, key, "", confirm)
		if response.Code != 412 {
			t.Fatalf("未核对预览身份，收到 %d", response.Code)
		}
	}
	confirm.Items[0].SnapshotID = ""
	submit("missing")
	confirm.Items[0].SnapshotID = first.Items[0].Skill.ID
	for _, name := range []string{"SKILL.md", "references"} {
		if err := os.Rename(filepath.Join(root, "review", name), filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	second, _ := previewImport(t, f, input)
	if second.Items[0].Skill.ContentSHA256 != first.Items[0].Skill.ContentSHA256 || second.Items[0].Skill.SourceURI == first.Items[0].Skill.SourceURI {
		t.Fatal("变更目录必须只改变来源，不改变内容")
	}
	submit("moved")
	if page, err := f.s.Skills(f.ctx, domain.Scope{}, "", domain.PageQuery{}); err != nil || len(page.Items) != 0 {
		t.Fatalf("失效预览写入技能库 %+v %v", page, err)
	}
}

func TestSkillImportGitRevertedContentRetainsSelectedAndPinnedCommits(t *testing.T) {
	f := newFixture(t)
	repo := answerWorkspace{root: t.TempDir()}
	repo.git(t, "init", "-q", "-b", "main")
	input := domain.SkillPreviewInput{SkillImportSource: domain.SkillImportSource{Kind: domain.GitSkillImport, Location: repo.root}}
	install := func(label, text string) (domain.SkillSnapshot, domain.SkillImportInput) {
		t.Helper()
		writeImportFixture(t, repo.root, "review", text)
		repo.git(t, "add", ".")
		repo.git(t, "commit", "--allow-empty", "-qm", label)
		head := repo.git(t, "rev-parse", "HEAD")
		preview, request := previewImport(t, f, input)
		saved := confirmImport(t, f, request, label)[0]
		if preview.Commit != head || saved.Commit != head || saved.ID != preview.Items[0].Skill.ID {
			t.Fatalf("确认 %s 时 Git 提交或身份不符，预览 %s，回执 %s", head, preview.Commit, saved.Commit)
		}
		input = domain.SkillPreviewInput{SnapshotID: saved.ID}
		return saved, request
	}
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "校对", Role: "复核", ProviderID: "test", Skills: []string{"review"}}, key("review"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	run := func(label string) domain.ID {
		t.Helper()
		sent := f.message(t, domain.MessageInput{Content: label, RecipientMemberIDs: []domain.ID{member.ID}}, key(label))
		nextRun(t, f.p)
		return waitForContextRun(t, f, f.scope, member.ID, sent.Message.ID).ID
	}
	a, _ := install("first", "原版")
	firstRun := run("查阅初版")
	b, _ := install("second", "改版")
	c, cRequest := install("restore", "原版")
	if a.ID != c.ID || b.ID == a.ID || c.Commit == a.Commit {
		t.Fatalf("应当按原始内容去重，不应复制快照")
	}
	currentRun := run("查阅恢复版")
	d, dRequest := install("same-content", "原版")
	if d.ID != a.ID || d.Commit == c.Commit || dRequest.Items[0].CurrentCommit != c.Commit {
		t.Fatal("同一内容的新提交没有独立更新所选版本")
	}
	reopenFixture(t, &f)
	server := libraryAPI(t, f)
	path := "/api/v1/skills/" + string(a.ID)
	checkCurrent := func(want domain.SkillSnapshot) {
		t.Helper()
		current := libraryResponse[domain.SkillSnapshot](t, libraryRequest(t, server, "GET", path, "", "", nil), 200)
		list := libraryResponse[domain.Page[domain.SkillSnapshot]](t, libraryRequest(t, server, "GET", "/api/v1/skills", "", "", nil), 200)
		versions := libraryResponse[domain.SkillVersions](t, libraryRequest(t, server, "GET", path+"/versions", "", "", nil), 200)
		if len(list.Items) != 3 || list.NextCursor != "" {
			t.Fatalf("重启后应列出两个内置技能和一个当前导入版本，得到 %d 个", len(list.Items))
		}
		list.Items = slices.DeleteFunc(list.Items, func(skill domain.SkillSnapshot) bool { return skill.Source == domain.BuiltinSkill })
		if current.Commit != want.Commit || len(list.Items) != 1 || list.Items[0].ID != want.ID || list.Items[0].Commit != want.Commit ||
			versions.CurrentCommit != want.Commit || versions.CurrentID != want.ID || len(versions.Items) != 2 ||
			versions.Items[0].Commit != b.Commit || versions.Items[1].Commit != a.Commit {
			t.Fatalf("所选提交和历史首次归档混淆，期望 %s，列表 %+v，历史 %+v", want.Commit, list, versions)
		}
	}
	checkCurrent(d)
	if replay := confirmImport(t, f, cRequest, "restore")[0]; replay.Commit != c.Commit {
		t.Fatal("重放改变了原始的 Git 确认回执")
	}
	if response := libraryRequest(t, server, "POST", importsPath, "stale", "", dRequest); response.Code != 412 {
		t.Fatalf("过时的所选提交未被拒绝 %d", response.Code)
	}
	stale := domain.SkillRollbackInput{CurrentID: c.ID, CurrentCommit: c.Commit}
	if response := libraryRequest(t, server, "POST", path+"/rollback", "stale-rollback", "", stale); response.Code != 412 {
		t.Fatalf("过时提交仍能回滚 %d", response.Code)
	}
	checkCurrent(d)
	rollback := domain.SkillRollbackInput{CurrentID: d.ID, CurrentCommit: d.Commit}
	restored := libraryResponse[domain.SkillSnapshot](t, libraryRequest(t, server, "POST", path+"/rollback", "rollback", "", rollback), 200)
	if restored.ID != a.ID || restored.Commit != a.Commit {
		t.Fatal("同一快照应允许恢复首次归档的提交")
	}
	checkCurrent(a)
	for id, want := range map[domain.ID]domain.SkillSnapshot{firstRun: a, currentRun: c} {
		got, err := f.s.AgentRun(f.ctx, id)
		if err != nil || len(got.Skills) != 1 || got.Skills[0].ID != want.ID || got.Skills[0].Commit != want.Commit {
			t.Fatalf("历史执行的技能来源被覆盖，应为 %s，实际 %+v，错误 %v", want.Commit, got.Skills, err)
		}
	}
}
