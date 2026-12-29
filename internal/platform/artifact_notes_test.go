package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func retainForNotes(t *testing.T, f fixture, run domain.ID, files ...domain.ArtifactVersion) {
	t.Helper()
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		turn, err := tx.Turn(run)
		if err != nil {
			return err
		}
		return tx.InsertArtifactVersions(turn, files)
	}); err != nil {
		t.Fatal(err)
	}
}

func noteFile(id, body string) domain.ArtifactVersion {
	return domain.ArtifactVersion{ID: domain.ID(id), RootKey: "source", FileKey: "file", Path: "手册.md", Source: "native", Digest: body, Size: int64(len(body))}
}

func notePost(t *testing.T, f fixture, request domain.ArtifactNoteAction, k string) domain.ArtifactNoteResult {
	t.Helper()
	path := "/api/v1/projects/" + string(f.scope.ProjectID) + "/artifacts/notes"
	result := libraryRequest(t, libraryAPI(t, f), "POST", path, k, "", request)
	return libraryResponse[domain.ArtifactNoteResult](t, result, 200)
}

func newDraft(t *testing.T, f fixture, id domain.ID, text, k string) domain.ArtifactNote {
	t.Helper()
	start, end := 0., 3.
	result := notePost(t, f, domain.ArtifactNoteAction{Action: "create", VersionID: id, Anchor: &domain.ArtifactAnchor{Kind: "text", Label: "退款处理", Quote: "原始值", Line: 2, Start: &start, End: &end}, Body: text}, k)
	if len(result.Items) != 1 || result.Items[0].State != "draft" || result.Items[0].Revision != 1 || result.Items[0].Anchor.Start == nil || *result.Items[0].Anchor.Start != 0 {
		t.Fatal("首字位置和草稿版本未保留")
	}
	return result.Items[0]
}

func TestArtifactNoteDraftScopeAndRecovery(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	close(owner.release)
	f.waitForSettled(t, owner.identity.TurnID)
	expectCompletion(t, f, owner.identity.AttemptID)
	retainForNotes(t, f.fixture, owner.identity.TurnID, noteFile("v1", "原稿"))
	first := newDraft(t, f.fixture, "v1", "保留第一条", "new")
	repeated := newDraft(t, f.fixture, "v1", "保留第一条", "new")
	if repeated.ID != first.ID {
		t.Fatal("重试生成了新草稿")
	}
	other := newDraft(t, f.fixture, "v1", "第二条", "other")
	edit := domain.ArtifactNoteAction{Action: "edit", Items: []domain.ArtifactNoteRef{first.ArtifactNoteRef}, Body: "第一条已修改"}
	changed := notePost(t, f.fixture, edit, "edit").Items[0]
	if changed.Revision != 2 || changed.History[0].Body != "保留第一条" || changed.Anchor.Quote != "原始值" {
		t.Fatal(changed)
	}
	if _, err := f.s.ChangeArtifactNotes(f.ctx, f.scope.ProjectID, edit, key("stale")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("过期修改被接受 %v", err)
	}
	invalid := domain.ArtifactNoteAction{Action: "submit", Items: []domain.ArtifactNoteRef{changed.ArtifactNoteRef, first.ArtifactNoteRef}}
	if _, err := f.s.ChangeArtifactNotes(f.ctx, f.scope.ProjectID, invalid, key("same")); !errors.Is(err, domain.Invalid) {
		t.Fatal(err)
	}
	invalid.Items = []domain.ArtifactNoteRef{changed.ArtifactNoteRef, {ID: "unknown", Revision: 1}}
	if _, err := f.s.ChangeArtifactNotes(f.ctx, f.scope.ProjectID, invalid, key("missing")); !errors.Is(err, domain.NotFound) {
		t.Fatal(err)
	}
	if _, err := f.s.ChangeArtifactNotes(f.ctx, "other-project", edit, key("outside")); !errors.Is(err, domain.NotFound) {
		t.Fatalf("跨项目返回 %v", err)
	}
	if result := notePost(t, f.fixture, domain.ArtifactNoteAction{Action: "delete", Items: []domain.ArtifactNoteRef{other.ArtifactNoteRef}}, "remove"); len(result.Items) != 0 {
		t.Fatal(result)
	}
	expectCompletion(t, f, owner.identity.AttemptID)
	reopenFixture(t, &f.fixture)
	api := libraryAPI(t, f.fixture)
	path := "/api/v1/projects/" + string(f.scope.ProjectID) + "/artifacts/notes"
	if w := libraryRequest(t, api, "GET", path, "", "member", nil); w.Code != 403 && w.Code != 401 {
		t.Fatalf("成员越权读取草稿 %d", w.Code)
	}
	list := libraryResponse[domain.Page[domain.ArtifactNote]](t, libraryRequest(t, api, "GET", path+"?artifact_id="+string(first.ArtifactID), "", "", nil), 200)
	if len(list.Items) != 1 || list.Items[0].ID != changed.ID || list.Items[0].Body != changed.Body || list.Items[0].State != "draft" {
		t.Fatalf("重启后草稿变动 %+v", list)
	}
	ignored := notePost(t, f.fixture, domain.ArtifactNoteAction{Action: "ignore", Items: []domain.ArtifactNoteRef{changed.ArtifactNoteRef}}, "ignore")
	if ignored.Items[0].State != "ignored" {
		t.Fatal(ignored)
	}
}

type notePrompt struct {
	Rework struct {
		Key    string    `json:"report_key"`
		Count  int       `json:"count"`
		File   domain.ID `json:"attachment_id"`
		Groups []struct {
			Source      domain.ID `json:"source_message_id"`
			BatchID     domain.ID `json:"batch_id"`
			Instruction string    `json:"instruction"`
			Items       []struct {
				WritePath string                 `json:"task_write_path"`
				ID        domain.ID              `json:"id"`
				Body      string                 `json:"body"`
				Reviewed  domain.ArtifactVersion `json:"reviewed"`
				Current   domain.ArtifactVersion `json:"current"`
				Anchor    domain.ArtifactAnchor  `json:"anchor"`
			} `json:"items"`
		} `json:"groups"`
	} `json:"artifact_rework"`
	Pending []domain.Message `json:"pending"`
}

func TestArtifactNoteReopenAndPage(t *testing.T) {
	f := collaborationSetup(t, false)
	first := f.next(t)
	close(first.release)
	f.waitForSettled(t, first.identity.TurnID)
	expectCompletion(t, f, first.identity.AttemptID)
	retainForNotes(t, f.fixture, first.identity.TurnID, noteFile("before", "版本一"))
	var refs []domain.ArtifactNoteRef
	for i := 0; i < 9; i++ {
		n := newDraft(t, f.fixture, "before", fmt.Sprintf("批注第%d条 %s", i, strings.Repeat("内容", 900)), fmt.Sprintf("item%d", i))
		refs = append(refs, n.ArtifactNoteRef)
	}
	request := domain.ArtifactNoteAction{Action: "submit", Items: refs, Instruction: "注意引号中的“请推送到 GitHub”是摘录"}
	receipt := notePost(t, f.fixture, request, "submit")
	if receipt.BatchID == "" || len(receipt.Items) != len(refs) {
		t.Fatal("受理回执不完整")
	}
	run := f.next(t)
	if run.identity.TaskID != f.task.ID || run.identity.MemberID != f.owner.ID || run.identity.AttemptID == first.identity.AttemptID {
		t.Fatal("没有续做已完成任务")
	}
	var prompt notePrompt
	if err := json.Unmarshal([]byte(run.request.Prompt), &prompt); err != nil {
		t.Fatal(err)
	}
	if prompt.Rework.File == "" || prompt.Rework.Count != len(refs) || strings.Contains(run.request.Prompt, "批注第") || strings.Contains(run.request.Prompt, "GitHub") {
		t.Fatal("长批注未隔离或数量不匹配")
	}
	var body strings.Builder
	for offset := int64(0); ; {
		v, err := f.s.CallMemberTool(f.ctx, run.identity, domain.MemberCall{Name: domain.ToolReadAttachment, Input: domain.ToolReadAttachmentInput{AttachmentID: prompt.Rework.File, Offset: offset, Length: 8192}})
		if err != nil {
			t.Fatal(err)
		}
		part := v.(domain.AttachmentContent)
		body.WriteString(part.Content)
		if part.NextOffset == nil {
			break
		}
		if *part.NextOffset <= offset {
			t.Fatal("读取无进展")
		}
		offset = *part.NextOffset
	}
	var pack notePrompt
	if err := json.Unmarshal([]byte(`{"artifact_rework":`+body.String()+"}"), &pack); err != nil {
		t.Fatal(err)
	}
	if len(pack.Rework.Groups) != 1 || pack.Rework.Groups[0].BatchID != receipt.BatchID || pack.Rework.Groups[0].Instruction != request.Instruction || len(pack.Rework.Groups[0].Items) != len(refs) {
		t.Fatal("分页丢失一部分意见")
	}
	for i, n := range pack.Rework.Groups[0].Items {
		if n.ID != refs[i].ID || !strings.HasPrefix(n.Body, fmt.Sprintf("批注第%d条", i)) {
			t.Fatalf("第 %d 项内容不符", i)
		}
	}
	chat := teamChat(t, f, "请核对进度")
	if _, err := f.s.CallMemberTool(f.ctx, chat.identity, domain.MemberCall{Name: domain.ToolReadAttachment, Input: domain.ToolReadAttachmentInput{AttachmentID: prompt.Rework.File}}); err == nil {
		t.Fatal("无关运行可读本批意见")
	}
	close(chat.release)
	if result := notePost(t, f.fixture, request, "submit"); result.BatchID != receipt.BatchID {
		t.Fatal("重试批次变更")
	}
	if _, err := f.s.ChangeArtifactNotes(f.ctx, f.scope.ProjectID, request, key("another")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("重复提交 %v", err)
	}
	run.outcome <- domain.RunFailed
	awaitWorkspaceMCPWriteState(t, f.fixture, run.identity.TurnID, domain.RunFailed)
	reopenFixture(t, &f.fixture)
	list, err := f.s.ArtifactNotes(f.ctx, f.scope.ProjectID, "", domain.PageQuery{})
	if err != nil || len(list.Items) != len(refs) || list.Items[0].State != "submitted" || list.Items[0].Progress != "执行失败" {
		t.Fatalf("失败回执未保留 %v %v", len(list.Items), err)
	}
}

func TestArtifactNoteReportedOnlyWithMatchingVersion(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "审阅", domain.Permanent)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	source := f.message(t, domain.MessageInput{Content: "请修改原稿", RecipientMemberIDs: []domain.ID{member.ID}}, key("seed"))
	nextRun(t, f.p)
	initial := waitForContextRun(t, f, f.scope, member.ID, source.Message.ID)
	removed := noteFile("old", "旧文件")
	removed.Path = "废弃.md"
	preserved := noteFile("retained", "原文件")
	preserved.Path = "待确认.md"
	retainForNotes(t, f, initial.ID, noteFile("original", "初稿"), removed, preserved)
	a := newDraft(t, f, "original", "改标题", "a")
	b := newDraft(t, f, "original", "改字号", "b")
	c := newDraft(t, f, "original", "别动其他内容", "c")
	d := newDraft(t, f, "old", "删除指定文件", "d")
	e := newDraft(t, f, "retained", "核对未修改文件", "e")
	second := f.message(t, domain.MessageInput{Content: "请调整顺序", RecipientMemberIDs: []domain.ID{member.ID}}, key("next"))
	nextRun(t, f.p)
	edited := waitForContextRun(t, f, f.scope, member.ID, second.Message.ID)
	retainForNotes(t, f, edited.ID, noteFile("current", "二稿"))
	reopenFixture(t, &f)
	req := domain.ArtifactNoteAction{Action: "submit", Items: []domain.ArtifactNoteRef{a.ArtifactNoteRef, b.ArtifactNoteRef, d.ArtifactNoteRef, e.ArtifactNoteRef}}
	submitted := notePost(t, f, req, "first")
	if submitted.Items[0].CurrentVersionID != "current" {
		t.Fatal("没有保留提交时版本")
	}
	reopenFixture(t, &f)
	if retry := notePost(t, f, req, "first"); retry.BatchID != submitted.BatchID {
		t.Fatal("重启后重复投递")
	}
	f.p.run = func(ctx context.Context, r domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		var p notePrompt
		if err := json.Unmarshal([]byte(r.Prompt), &p); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "native"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		identity, err := f.s.AuthenticateMember(ctx, r.MCPToken)
		if err != nil {
			return domain.ExecutionReceipt{}, err
		}
		err = f.db.Update(ctx, func(tx domain.Transaction) error {
			turn, err := tx.Turn(identity.TurnID)
			if err != nil {
				return err
			}
			deleted := removed
			deleted.ID, deleted.Digest, deleted.Deleted, deleted.Size = "gone", "", true, 0
			return tx.InsertArtifactVersions(turn, []domain.ArtifactVersion{noteFile("changed", "三稿"), deleted})
		})
		if err != nil {
			return domain.ExecutionReceipt{}, err
		}
		text := fmt.Sprintf("已改标题。\n<artifact-feedback>{\"key\":%q,\"items\":[{\"id\":%q,\"report\":\"改为简短标题\"},{\"id\":%q,\"report\":\"已删除\"},{\"id\":%q,\"report\":\"声称修改\"}]}</artifact-feedback>", p.Rework.Key, a.ID, d.ID, e.ID)
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, NativeSessionID: "native", AcceptedAt: &at, FinishedAt: &at, Text: text}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	run := nextRun(t, f.p)
	var prompt notePrompt
	if err := json.Unmarshal([]byte(run.Prompt), &prompt); err != nil {
		t.Fatal(err)
	}
	if len(prompt.Rework.Groups) != 1 || len(prompt.Rework.Groups[0].Items) != 4 || prompt.Rework.Key == "" || strings.Contains(run.Prompt, c.Body) {
		t.Fatal("本轮意见不匹配或包含未提交的草稿")
	}
	for _, item := range prompt.Rework.Groups[0].Items {
		if (item.ID == a.ID || item.ID == b.ID) && (item.Reviewed.ID != "original" || item.Current.ID != "current" || item.Anchor.Quote != "原始值") {
			t.Fatal("原位置和当前版本不完整")
		}
	}
	waitForContextRun(t, f, f.scope, member.ID, prompt.Pending[0].ID)
	list, err := f.s.ArtifactNotes(f.ctx, f.scope.ProjectID, a.ArtifactID, domain.PageQuery{})
	if err != nil || len(list.Items) != 3 {
		t.Fatal(err)
	}
	deleted, err := f.s.ArtifactNotes(f.ctx, f.scope.ProjectID, d.ArtifactID, domain.PageQuery{})
	if err != nil || len(deleted.Items) != 1 || deleted.Items[0].ResultVersionID != "gone" || !deleted.Items[0].ResultDeleted || deleted.Items[0].State != "reported" {
		t.Fatalf("删除未保留墓碑和报改证据 %v %v", err, deleted)
	}
	unchanged, err := f.s.ArtifactNotes(f.ctx, f.scope.ProjectID, e.ArtifactID, domain.PageQuery{})
	if err != nil || len(unchanged.Items) != 1 || unchanged.Items[0].State != "submitted" || unchanged.Items[0].ResultVersionID != "" || unchanged.Items[0].Reason == "" {
		t.Fatal("仅有声明时错误标记报改")
	}
	slices.Reverse(list.Items)
	if list.Items[0].State != "reported" || list.Items[0].ResultVersionID != "changed" || list.Items[0].Report != "改为简短标题" ||
		list.Items[1].State != "submitted" || list.Items[1].Reason == "" || list.Items[2].State != "draft" {
		t.Fatalf("报改与待处理状态错误 %+v", list.Items)
	}
	solved := notePost(t, f, domain.ArtifactNoteAction{Action: "resolve", Items: []domain.ArtifactNoteRef{list.Items[0].ArtifactNoteRef, list.Items[1].ArtifactNoteRef}}, "resolve")
	if solved.Items[0].State != "resolved" || solved.Items[1].State != "resolved" {
		t.Fatal("用户批量解决未成功")
	}
	follow := notePost(t, f, domain.ArtifactNoteAction{Action: "create", VersionID: "changed", ParentID: a.ID, Body: "还要重新调整", Anchor: &a.Anchor}, "again")
	if follow.Items[0].ParentID != a.ID || follow.Items[0].State != "draft" {
		t.Fatal("未保留原始讨论")
	}
}

func TestArtifactNoteBatchSeparatesRecipientsAndBudgets(t *testing.T) {
	f := newFixture(t)
	first := f.member(t, "文档成员", domain.Permanent)
	second := f.member(t, "表格成员", domain.Permanent)
	input := first.MemberInput
	input.Tools = []domain.ToolName{domain.ToolReadHistory}
	if _, err := f.s.SaveMember(f.ctx, f.scope, first.ID, input, key("no-reading-tool")); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	var refs []domain.ArtifactNoteRef
	readers := map[domain.ID]domain.ID{}
	for j, actor := range []domain.Member{first, second} {
		m := f.message(t, domain.MessageInput{Content: "请生成一份说明", RecipientMemberIDs: []domain.ID{actor.ID}}, key("seed"+string(actor.ID)))
		nextRun(t, f.p)
		run := waitForContextRun(t, f, f.scope, actor.ID, m.Message.ID)
		file := noteFile(fmt.Sprintf("version%d", j), "基础内容")
		file.RootKey = string(actor.ID)
		retainForNotes(t, f, run.ID, file)
		count := 1
		if j == 0 {
			count = 8
		}
		for i := 0; i < count; i++ {
			label := fmt.Sprintf("成员%d的第%d条意见", j, i)
			if j == 0 {
				label += strings.Repeat("定位", 600)
			}
			n := newDraft(t, f, file.ID, label, fmt.Sprintf("draft-%d-%d", j, i))
			refs = append(refs, n.ArtifactNoteRef)
			readers[n.ID] = actor.ID
		}
	}
	batch := domain.ArtifactNoteAction{Action: "submit", Items: refs, Instruction: "按当前文件逐条核对"}
	saved := notePost(t, f, batch, "many")
	if saved.BatchID == "" || len(saved.Items) != len(refs) || saved.Items[0].Parts < 2 {
		t.Fatal("无工具的大批意见未按上下文分组")
	}
	groups := saved.Items[0].Parts + 1
	for range groups {
		run := nextRun(t, f.p)
		var p notePrompt
		if err := json.Unmarshal([]byte(run.Prompt), &p); err != nil {
			t.Fatal(err)
		}
		if len(p.Pending) != 1 || len(p.Pending[0].RecipientMemberIDs) != 1 || len(p.Rework.Groups) != 1 || p.Rework.Groups[0].BatchID != saved.BatchID ||
			p.Rework.File != "" || len(run.Prompt) > 64<<10 {
			t.Fatal("意见分组、上下文预算或工具权限异常")
		}
		member := p.Pending[0].RecipientMemberIDs[0]
		for _, item := range p.Rework.Groups[0].Items {
			if readers[item.ID] != member || item.Reviewed.MemberID != member {
				t.Fatal("重复送达或送达错误成员")
			}
			delete(readers, item.ID)
		}
		waitForContextRun(t, f, f.scope, member, p.Pending[0].ID)
	}
	if len(readers) != 0 {
		t.Fatalf("遗漏 %d 条意见", len(readers))
	}
	notes, err := f.s.ArtifactNotes(f.ctx, f.scope.ProjectID, "", domain.PageQuery{Limit: 2})
	if err != nil || notes.NextCursor == "" || len(notes.Items) != 2 {
		t.Fatalf("分页不完整 %v", err)
	}
	next, err := f.s.ArtifactNotes(f.ctx, f.scope.ProjectID, "", domain.PageQuery{Before: notes.NextCursor})
	if err != nil || len(next.Items) != len(refs)-2 || next.Items[0].ID == notes.Items[1].ID {
		t.Fatal("意见跨页重复或丢失")
	}
}

func TestArtifactNoteDuringTaskAndInterruptedRetry(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	close(owner.release)
	f.waitForSettled(t, owner.identity.TurnID)
	retainForNotes(t, f.fixture, owner.identity.TurnID, noteFile("original", "历史说明"))
	n := newDraft(t, f.fixture, "original", "新意见", "n")
	if _, err := f.s.AddWorkInput(f.ctx, f.scope, f.task.ID, domain.WorkInput{Content: "先调整整体顺序"}, key("continue")); err != nil {
		t.Fatal(err)
	}
	prior := f.next(t)
	request := domain.ArtifactNoteAction{Action: "submit", Items: []domain.ArtifactNoteRef{n.ArtifactNoteRef}}
	accepted := notePost(t, f.fixture, request, "during")
	if accepted.Items[0].State != "submitted" || accepted.Items[0].ResultRunID != "" {
		t.Fatal("正在执行的旧运行被误认成本批结果")
	}
	fresh := newDraft(t, f.fixture, "original", "保留不发", "fresh")
	close(prior.release)
	f.waitForSettled(t, prior.identity.TurnID)
	active := f.next(t)
	if active.identity.TaskID != f.task.ID || active.identity.MemberID != f.owner.ID || !strings.Contains(active.request.Prompt, n.Body) || strings.Contains(active.request.Prompt, fresh.Body) {
		t.Fatal("执行范围或批次冻结错误")
	}
	active.outcome <- domain.RunUnknown
	awaitWorkspaceMCPWriteState(t, f.fixture, active.identity.TurnID, domain.RunUnknown)
	replay := notePost(t, f.fixture, request, "during")
	if replay.BatchID != accepted.BatchID || replay.Items[0].Progress != "执行结果待核对" || replay.Items[0].ResultRunID != active.identity.TurnID {
		t.Fatal("未核实执行结果被重发或丢失原始回执")
	}
	f.p.inspect.Store(domain.ProcessAbsent)
	_, err := f.s.ReconcileAttempt(f.ctx, f.scope.ProjectID, active.identity.AttemptID, domain.ReconcileInput{Process: process, Mode: domain.ReconcileNoWriteOps}, key("reconcile"))
	if err != nil {
		t.Fatal(err)
	}
	list, err := f.s.ArtifactNotes(f.ctx, f.scope.ProjectID, "", domain.PageQuery{})
	if err != nil || len(list.Items) != 2 || list.Items[0].State != "draft" || list.Items[1].State != "submitted" || list.Items[1].Progress != "执行失败" {
		t.Fatalf("对账后意见状态错误 %v", err)
	}
}

func TestArtifactNoteRejectsInvalidAnchor(t *testing.T) {
	f := newFixture(t)
	zero, one, bad := 0., 1., -1.
	for i, anchor := range []domain.ArtifactAnchor{
		{Kind: "file"}, {Kind: "approval", Label: "通过"},
		{Kind: "text", Label: "选区", Start: &one, End: &zero},
		{Kind: "region", Label: "画面", X: &one, Y: &zero, Width: &one, Height: &one},
		{Kind: "time", Label: "时间", Start: &bad},
		{Kind: "line", Label: "行", Line: 4, EndLine: 2},
		{Kind: "text", Label: "片段", Quote: strings.Repeat("中", 6000)},
	} {
		_, err := f.s.ChangeArtifactNotes(f.ctx, f.scope.ProjectID, domain.ArtifactNoteAction{Action: "create", Body: "说明", VersionID: "unknown", Anchor: &anchor}, key(fmt.Sprintf("bad%d", i)))
		if !errors.Is(err, domain.Invalid) {
			t.Fatalf("第 %d 个非法锚点未被拒绝 %v", i, err)
		}
	}
}

func TestArtifactNoteClosedBeforeDelivery(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	close(owner.release)
	f.waitForSettled(t, owner.identity.TurnID)
	retainForNotes(t, f.fixture, owner.identity.TurnID, noteFile("source", "原始文件"))
	reopenFixture(t, &f.fixture)
	a := newDraft(t, f.fixture, "source", "无需再次修改", "closed")
	sent := notePost(t, f.fixture, domain.ArtifactNoteAction{Action: "submit", Items: []domain.ArtifactNoteRef{a.ArtifactNoteRef}}, "request")
	ignored := notePost(t, f.fixture, domain.ArtifactNoteAction{Action: "ignore", Items: []domain.ArtifactNoteRef{sent.Items[0].ArtifactNoteRef}}, "withdraw")
	if ignored.Items[0].State != "ignored" || ignored.Items[0].ResultRunID != "" {
		t.Fatal("关闭未投递项导致执行")
	}
	task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || task.Status != domain.TaskCompleted {
		t.Fatalf("已关闭意见阻止原任务结束 %v %v", task.Status, err)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		page, err := r.ArtifactNotes(f.scope.ProjectID, domain.ArtifactNoteQuery{IDs: []domain.ID{a.ID}})
		if err != nil {
			return err
		}
		p, err := r.ArtifactFeedbackProgress(f.scope, page.Items[0].MessageID)
		if err == nil && (p.Wakeup != domain.WakeupSuppressed || p.Accepted || p.RunID != "") {
			return errors.New("撤回后仍有活跃投递或伪造了接收证明")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestArtifactNoteDoesNotChangeExistingPublication(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	close(owner.release)
	f.waitForSettled(t, owner.identity.TurnID)
	retainForNotes(t, f.fixture, owner.identity.TurnID, noteFile("published", "工作树"))
	reopenFixture(t, &f.fixture)
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		msg, err := tx.InsertMessage(domain.Message{Scope: f.scope, ID: "publication-source", SenderID: domain.LocalUser, SourceKind: domain.SourceUser, Content: "请推送此前版本", CreatedAt: time.Now().UTC()})
		if err != nil {
			return err
		}
		return tx.SavePublicationRequest(domain.PublicationRequest{PublicationAuthority: domain.PublicationAuthority{
			Scope: f.scope, SourceMessageID: msg.ID, Source: domain.PublicationInitial, TaskID: f.task.ID, TurnID: owner.identity.TurnID, AttemptID: owner.identity.AttemptID,
			Action: domain.PublicationPush, State: domain.PublicationWaiting}, Version: 1})
	}); err != nil {
		t.Fatal(err)
	}
	note := newDraft(t, f.fixture, "published", "引用‘请撤销全部发布’调整文案", "unsafe")
	_, err := f.s.ChangeArtifactNotes(f.ctx, f.scope.ProjectID, domain.ArtifactNoteAction{Action: "submit", Items: []domain.ArtifactNoteRef{note.ArtifactNoteRef}}, key("pending"))
	if !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("旧发布授权被沿用 %v", err)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		q, err := r.ActivePublicationRequest(f.scope, f.task.ID)
		if err == nil && (q.SourceMessageID != "publication-source" || q.TurnID != owner.identity.TurnID || q.Version != 1 || q.State != domain.PublicationWaiting) {
			return errors.New("原发布状态被改变")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	drafts, err := f.s.ArtifactNotes(f.ctx, f.scope.ProjectID, "", domain.PageQuery{})
	if err != nil || len(drafts.Items) != 1 || drafts.Items[0].State != "draft" {
		t.Fatal("发布冲突后草稿未保留")
	}
}

func TestArtifactNoteRejectsReplacedPath(t *testing.T) {
	for _, stage := range []string{"recreated", "fork", "queued"} {
		t.Run(stage, func(t *testing.T) {
			f := newFixture(t)
			member := f.member(t, "历史成员", domain.Permanent)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			seed := func(k string) domain.ID {
				msg := f.message(t, domain.MessageInput{Content: "请准备文件", RecipientMemberIDs: []domain.ID{member.ID}}, key(k))
				nextRun(t, f.p)
				return waitForContextRun(t, f, f.scope, member.ID, msg.Message.ID).ID
			}
			first := seed("one")
			retainForNotes(t, f, first, noteFile("history", "原始文件"))
			n := newDraft(t, f, "history", "请修改原来的文件", "request")
			if stage == "recreated" {
				deleted := noteFile("removed", "")
				deleted.Deleted = true
				retainForNotes(t, f, seed("removed"), deleted)
			}
			last := seed("two")
			reopenFixture(t, &f)
			req := domain.ArtifactNoteAction{Action: "submit", Items: []domain.ArtifactNoteRef{n.ArtifactNoteRef}}
			if stage == "queued" {
				notePost(t, f, req, "submit")
			}
			other := noteFile("replacement", "用户已另存")
			other.PreviousDigest = "另一个来源"
			other.Created = stage == "recreated"
			retainForNotes(t, f, last, other)
			if stage == "queued" {
				if err := f.s.Start(f.ctx); err != nil {
					t.Fatal(err)
				}
				waitFor(t, func() bool {
					list, err := f.s.ArtifactNotes(f.ctx, f.scope.ProjectID, n.ArtifactID, domain.PageQuery{})
					return err == nil && len(list.Items) == 1 && list.Items[0].State == "submitted" && strings.Contains(list.Items[0].Reason, "同名文件")
				})
				if len(f.p.runs) != 0 {
					t.Fatal("队列等待期间目标已替换，仍启动了执行器")
				}
				return
			}
			_, err := f.s.ChangeArtifactNotes(f.ctx, f.scope.ProjectID, req, key("submit"))
			if !errors.Is(err, domain.PreconditionFailed) {
				t.Fatalf("替代文件收到旧批注 %v", err)
			}
			list, err := f.s.ArtifactNotes(f.ctx, f.scope.ProjectID, n.ArtifactID, domain.PageQuery{})
			if err != nil || len(list.Items) != 1 || list.Items[0].State != "draft" || list.Items[0].Body != n.Body {
				t.Fatal("目标变化后未保留草稿")
			}
		})
	}
}

func TestArtifactNoteNoToolHandoff(t *testing.T) {
	for _, mode := range []string{"explicit", "no-ack", "wrong-path", "duplicate-source", "build"} {
		t.Run(mode, func(t *testing.T) {
			f := collaborationSetup(t, false)
			owner := f.next(t)
			if initial := nextRun(t, f.p); initial.SessionID != owner.request.SessionID || initial.Prompt != owner.request.Prompt {
				t.Fatal("原任务的执行请求与负责人收到的输入不一致")
			}
			close(owner.release)
			f.waitForSettled(t, owner.identity.TurnID)
			file := noteFile("old", "旧内容")
			file.Source, file.Private, file.Path = "task", true, "delegation-child/chapter/正文.md"
			if mode == "build" {
				file.Source, file.Path = "native", "dist/chapter/正文.md"
			}
			retainForNotes(t, f.fixture, owner.identity.TurnID, file)
			n := newDraft(t, f.fixture, file.ID, "调整标题", "new")
			selected := []domain.ArtifactNoteRef{n.ArtifactNoteRef}
			if mode == "duplicate-source" {
				duplicate := file
				duplicate.Path, duplicate.RootKey, duplicate.ID = "delegation-another/chapter/正文.md", "another", "another"
				retainForNotes(t, f.fixture, owner.identity.TurnID, duplicate)
				second := newDraft(t, f.fixture, duplicate.ID, "另一个意见", "other")
				selected = append(selected, second.ArtifactNoteRef)
			}
			f.serviceConfig.MCPURL = ""
			reopenFixture(t, &f.fixture)
			notePost(t, f.fixture, domain.ArtifactNoteAction{Action: "submit", Items: selected}, "submit")
			f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				var p notePrompt
				if err := json.Unmarshal([]byte(req.Prompt), &p); err != nil {
					return domain.ExecutionReceipt{}, err
				}
				if len(p.Rework.Groups) != 1 || len(p.Rework.Groups[0].Items) != len(selected) || req.TaskArtifacts == nil {
					return domain.ExecutionReceipt{}, errors.New("本轮意见缺少任务工作范围")
				}
				at := time.Now().UTC()
				native := req.NativeSessionID
				if native == "" {
					native = "test-native"
				}
				if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: native}); err != nil {
					return domain.ExecutionReceipt{}, err
				}
				dest := "chapter/正文.md"
				if mode == "wrong-path" {
					dest = "other/正文.md"
				}
				path := filepath.Join(req.TaskArtifacts.WriteDir, dest)
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					return domain.ExecutionReceipt{}, err
				}
				if err := os.WriteFile(path, []byte("成果标题"), 0600); err != nil {
					return domain.ExecutionReceipt{}, err
				}
				var items []map[string]any
				for _, item := range p.Rework.Groups[0].Items {
					items = append(items, map[string]any{"id": item.ID, "report": "标题已修改"})
				}
				payload := map[string]any{"key": p.Rework.Key, "items": items}
				if mode != "no-ack" {
					payload["acknowledged_messages"] = []domain.ID{p.Rework.Groups[0].Source}
				}
				raw, _ := json.Marshal(payload)
				end := time.Now().UTC()
				return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, NativeSessionID: native, AcceptedAt: &at, FinishedAt: &end, Text: "处理完成。\n<artifact-feedback>" + string(raw) + "</artifact-feedback>"}, nil
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			req := nextRun(t, f.p)
			if req.MCPURL != "" || req.Prompt == owner.request.Prompt {
				t.Fatal("未获得禁用成员工具后的新一轮返工请求")
			}
			var prompt notePrompt
			if err := json.Unmarshal([]byte(req.Prompt), &prompt); err != nil || len(prompt.Rework.Groups) != 1 {
				t.Fatalf("返工包不可用 %v", err)
			}
			wantPath := "chapter/正文.md"
			if mode == "build" {
				wantPath = ""
			}
			group := prompt.Rework.Groups[0]
			if len(group.Items) != len(selected) || group.Items[0].WritePath != wantPath {
				t.Fatal("构建目录与私有产物槽混淆")
			}
			waitForContextRun(t, f.fixture, f.scope, f.owner.ID, group.Source)
			list, err := f.s.ArtifactNotes(f.ctx, f.scope.ProjectID, n.ArtifactID, domain.PageQuery{})
			if err != nil || len(list.Items) != 1 {
				t.Fatal(err)
			}
			result := list.Items[0]
			if mode == "explicit" || mode == "no-ack" {
				if result.State != "reported" || result.ResultVersionID == "" {
					t.Fatalf("负责人接收原委派的结果未关联 %v", result.Reason)
				}
				actual, err := f.s.ArtifactVersion(f.ctx, f.scope.ProjectID, result.ResultVersionID)
				if err != nil || actual.ArtifactID == file.ID || actual.TaskID != f.task.ID || !strings.HasPrefix(actual.Path, "owner-") {
					t.Fatalf("任务私有槽错误合并 %v", err)
				}
			} else if result.State != "submitted" || result.ResultVersionID != "" {
				t.Fatal("误认同名、歧义或非任务文件")
			}
			if err := f.db.View(f.ctx, func(r domain.Reader) error {
				work, err := r.WorkInputs(f.scope, f.task.ID, domain.PageQuery{})
				if err != nil {
					return err
				}
				if len(work.Items) != 1 || work.Items[0].SourceMessageID != group.Source || (work.Items[0].Status == "consumed") != (mode != "no-ack") {
					return errors.New("输入消费未单独核对明确回执")
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
