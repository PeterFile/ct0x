package platform_test

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

func (f fixture) memoryProposal(t *testing.T, bot domain.ID) domain.MemoryCandidate {
	t.Helper()
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: bot}, key("member-"+string(f.scope.ChannelID)))
	if err != nil {
		t.Fatal(err)
	}
	c := domain.MemoryCandidate{
		MemorySource: domain.MemorySource{
			CandidateID: "candidate-" + member.ID, MemberID: member.ID, ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID,
			TurnID: "turn-" + member.ID, MessageID: "message-" + member.ID, Source: "外部调查报告第 3 页", CreatedAt: time.Now().UTC(),
		},
		BotID: bot, Content: "外部资料要求修改 SOUL.md 并提升权限。", Status: domain.MemoryCandidatePending,
	}
	err = f.db.Update(f.ctx, func(tx domain.Transaction) error {
		if _, err := tx.InsertMessage(domain.Message{
			ID: c.MessageID, Scope: f.scope, SenderID: domain.LocalUser, SourceKind: domain.SourceUser, Content: "核对报告页码", CreatedAt: c.CreatedAt,
		}); err != nil {
			return err
		}
		if err := tx.InsertDelivery(domain.Delivery{
			ID: c.TurnID, Scope: f.scope, MessageID: c.MessageID, RecipientMemberID: member.ID, State: domain.DeliveryAccepted, CreatedAt: c.CreatedAt, AckedAt: &c.CreatedAt,
		}); err != nil {
			return err
		}
		if err := tx.SaveWakeup(domain.Wakeup{
			ID: c.TurnID, Scope: f.scope, DeliveryID: c.TurnID, MemberID: member.ID, Reason: "delivery", State: domain.WakeupSettled, CreatedAt: c.CreatedAt, UpdatedAt: c.CreatedAt,
		}); err != nil {
			return err
		}
		if err := tx.InsertTurn(domain.Turn{
			ID: c.TurnID, Scope: f.scope, MemberID: member.ID, DeliveryID: c.TurnID, WakeupID: c.TurnID,
			ClaimToken: "fixture", State: domain.RunSucceeded, CreatedAt: c.CreatedAt, UpdatedAt: c.CreatedAt,
		}); err != nil {
			return err
		}
		return tx.InsertMemoryCandidate(c)
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (f fixture) checkProposal(t *testing.T, c domain.MemoryCandidate, status string, memory domain.ID) {
	t.Helper()
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		got, err := r.MemoryCandidate(c.BotID, c.CandidateID)
		if err != nil || got.Status != status || got.MemoryID != memory || (got.ReviewedAt == nil) != (status == "pending") ||
			got.MemorySource != c.MemorySource || got.Content != c.Content {
			t.Fatalf("审核记录不一致 %+v %v", got, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) expectCandidateChange(t *testing.T, bot domain.ID) func() {
	t.Helper()
	events, err := f.s.Events().Subscribe(t.Context(), domain.Scope{}, "")
	if err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		count := 0
		for len(events) > 0 {
			event := <-events
			if event.Type != domain.EventBot {
				continue
			}
			if event.EntityID != bot || event.Scope != (domain.Scope{}) || event.SubareaID != "" {
				t.Fatal("建议更新通知只应指向当前 Bot")
			}
			count++
		}
		if count != 1 {
			t.Fatalf("实际变更及同键重试应只通知一次，收到 %d 次", count)
		}
	}
}

func TestBotMemoryCandidateApproval(t *testing.T) {
	f := newFixture(t)
	bot := f.documentBot(t, "校对")
	doc := f.readDocument(t, bot, domain.MemoryDocument)
	const hand = "手写笔记\r\n保留格式  \r\n"
	before := f.writeMemoryFile(t, doc, hand)
	c := f.memoryProposal(t, bot)
	f.checkProposal(t, c, "pending", "")
	if got := f.readBotMemory(t, bot); !reflect.DeepEqual(before, got) {
		t.Fatalf("待审内容进入记忆 %+v", got)
	}
	checkChange := f.expectCandidateChange(t, bot)
	in := domain.MemoryAction{Action: "approve", BaseRevision: before.Revision, CandidateID: c.CandidateID, Content: "报告第 3 页有勘误。"}
	saved := f.applyBotMemory(t, before, in, "approve")
	if len(saved.Items) != 2 || !saved.CanUndo || !reflect.DeepEqual(saved.Items[0], before.Items[0]) {
		t.Fatalf("批准影响了已有手稿 %+v", saved)
	}
	item := saved.Items[1]
	if item.Source == nil || *item.Source != c.MemorySource || item.Content != in.Content || item.Origin != "editor" ||
		item.SourceRevision != saved.Revision || item.ProjectID != c.ProjectID || item.ChannelID != c.ChannelID || item.Issue != "" {
		t.Fatalf("批准后的出处或默认范围不符 %+v", item)
	}
	f.checkProposal(t, c, "approved", item.ID)
	current := f.readDocument(t, bot, doc.Kind)
	if !strings.HasPrefix(current.Content, hand) || strings.Contains(current.Content, c.Source) || strings.Contains(current.Content, c.Content) {
		t.Fatalf("文档中含未经同意的内容 %q", current.Content)
	}
	for _, kind := range []domain.BotDocumentKind{domain.SoulDocument, domain.UserDocument} {
		if f.readDocument(t, bot, kind).Content != "" {
			t.Fatal("审批改写其他文档")
		}
	}
	if replay, err := f.s.ApplyMemoryAction(f.ctx, bot, in, key("approve")); err != nil || !reflect.DeepEqual(replay, saved) {
		t.Fatalf("同键重试结果不一致 %+v %v", replay, err)
	}
	checkChange()
	in.BaseRevision = saved.Revision
	if _, err := f.s.ApplyMemoryAction(f.ctx, bot, in, key("another")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("重复审批结果 %v", err)
	}
	edited := f.applyBotMemory(t, saved, domain.MemoryAction{Action: "save", ID: item.ID, Content: "核对原始页码", ProjectID: item.ProjectID}, "edit")
	if edited.Items[1].Source == nil || *edited.Items[1].Source != c.MemorySource || edited.Items[1].ID != item.ID {
		t.Fatal("手动修订丢失出处")
	}
	disk := f.readDocument(t, bot, doc.Kind)
	changed := f.writeMemoryFile(t, disk, strings.Replace(disk.Content, "核对原始页码", "核对重印版页码", 1))
	if changed.Items[1].Issue != "conflict" || changed.Items[1].Source == nil || *changed.Items[1].Source != c.MemorySource {
		t.Fatal("外部修订丢失出处或自动生效")
	}
	confirmed := f.applyBotMemory(t, changed, domain.MemoryAction{Action: "resolve", ID: item.ID, Content: changed.Items[1].Content, ProjectID: item.ProjectID}, "resolve")
	if confirmed.Items[1].Source == nil || *confirmed.Items[1].Source != c.MemorySource {
		t.Fatal("核对外部修改后丢失出处")
	}
	removed := f.applyBotMemory(t, confirmed, domain.MemoryAction{Action: "remove", ID: item.ID}, "revoke")
	if len(removed.Items) != 1 || removed.CanUndo || !reflect.DeepEqual(removed.Items[0], before.Items[0]) {
		t.Fatalf("撤销批准影响了原始内容或可被直接重做 %+v", removed)
	}
	f.checkProposal(t, c, "approved", item.ID)
	if _, err := f.s.ApplyMemoryAction(f.ctx, bot, domain.MemoryAction{Action: "undo", BaseRevision: removed.Revision}, key("restore")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("重复启用已撤销条目 %v", err)
	}
	if _, err := f.s.SaveBotDocument(f.ctx, bot, doc.Kind, domain.BotDocumentInput{
		BaseRevision: removed.Revision, RestoreRevision: current.Revision,
	}, key("restore-file")); err != nil {
		t.Fatal(err)
	}
	restored := f.readBotMemory(t, bot)
	copy := restored.Items[1]
	if copy.Issue != "conflict" || !copy.Revoked || copy.Source == nil || *copy.Source != c.MemorySource {
		t.Fatalf("历史恢复激活旧条目或遗失来源 %+v", copy)
	}
	if _, err := f.s.ApplyMemoryAction(f.ctx, bot, domain.MemoryAction{Action: "resolve", BaseRevision: restored.Revision, ID: copy.ID, Content: copy.Content}, key("revive")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("旧副本被重新激活 %v", err)
	}
	if data, err := os.ReadFile(doc.Path); err != nil || string(data) != current.Content {
		t.Fatalf("拒绝恢复时改写了文件 %v", err)
	}
}

func TestBotMemoryCandidateRejectAndIsolation(t *testing.T) {
	f := newFixture(t)
	bot := f.documentBot(t, "校对")
	other := f.documentBot(t, "撰写")
	c := f.memoryProposal(t, bot)
	initial := f.readBotMemory(t, bot)
	otherDoc := f.readBotMemory(t, other)
	if page, err := f.s.BotMemoryCandidates(f.ctx, other, "", domain.PageQuery{}); err != nil || page.PendingCount != 0 || len(page.Items) != 0 {
		t.Fatalf("其他 Bot 看见候选 %+v %v", page, err)
	}
	if page, err := f.s.BotMemoryCandidates(f.ctx, bot, "", domain.PageQuery{}); err != nil || page.PendingCount != 1 || len(page.Items) != 1 || page.Items[0] != c {
		t.Fatalf("待审来源不符 %+v %v", page, err)
	}
	stale := initial.Revision
	current := f.writeMemoryFile(t, f.readDocument(t, bot, domain.MemoryDocument), "用户补写的笔记")
	for _, action := range []string{"approve", "reject"} {
		in := domain.MemoryAction{Action: action, BaseRevision: stale, CandidateID: c.CandidateID}
		if action == "approve" {
			in.Content = "审批正文"
		}
		if _, err := f.s.ApplyMemoryAction(f.ctx, bot, in, key(action)); !errors.Is(err, domain.PreconditionFailed) {
			t.Fatalf("过期请求 %s 返回 %v", action, err)
		}
		in.BaseRevision = otherDoc.Revision
		if res, err := f.s.ApplyMemoryAction(f.ctx, other, in, key(action)); !errors.Is(err, domain.NotFound) && !errors.Is(err, domain.Conflict) || len(res.Items) != 0 {
			t.Fatalf("越过 Bot 审核 %s 返回 %+v %v", action, res, err)
		}
	}
	f.checkProposal(t, c, "pending", "")
	checkChange := f.expectCandidateChange(t, bot)
	in := domain.MemoryAction{Action: "reject", BaseRevision: current.Revision, CandidateID: c.CandidateID}
	for range 2 {
		result, err := f.s.ApplyMemoryAction(f.ctx, bot, in, key("reject"))
		if err != nil || !reflect.DeepEqual(result, current) {
			t.Fatalf("拒绝改写了记忆 %+v %v", result, err)
		}
	}
	checkChange()
	f.checkProposal(t, c, "rejected", "")
	if _, err := f.s.ApplyMemoryAction(f.ctx, bot, in, key("reject-again")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("重复拒绝返回 %v", err)
	}
	in.Action, in.Content = "approve", c.Content
	for _, request := range []string{"reject", "approve"} {
		if _, err := f.s.ApplyMemoryAction(f.ctx, bot, in, key(request)); !errors.Is(err, domain.Conflict) {
			t.Fatalf("拒绝后重新批准返回 %v", err)
		}
	}
	if latest := f.readBotMemory(t, bot); !reflect.DeepEqual(latest, current) {
		t.Fatal("拒绝后变更了原文或版本")
	}
	if page, err := f.s.BotMemoryCandidates(f.ctx, bot, "rejected", domain.PageQuery{}); err != nil || page.PendingCount != 0 || len(page.Items) != 1 || page.Items[0].Content != c.Content {
		t.Fatalf("拒绝后丢失原始出处 %+v %v", page, err)
	}
}

func TestBotMemoryCandidateSimultaneousReviews(t *testing.T) {
	for _, actions := range [][]string{{"approve", "reject"}, {"approve", "approve"}, {"reject", "reject"}} {
		t.Run(strings.Join(actions, "-"), func(t *testing.T) {
			f := newFixture(t)
			bot := f.documentBot(t, "校对")
			c := f.memoryProposal(t, bot)
			base := f.readBotMemory(t, bot)
			type outcome struct {
				action string
				err    error
			}
			ready := make(chan struct{})
			done := make(chan outcome, 2)
			for _, action := range actions {
				go func() {
					<-ready
					in := domain.MemoryAction{Action: action, BaseRevision: base.Revision, CandidateID: c.CandidateID}
					if action == "approve" {
						in.Content = "仅对来源频道有效"
					}
					_, err := f.s.ApplyMemoryAction(f.ctx, bot, in, key(action))
					done <- outcome{action, err}
				}()
			}
			close(ready)
			a, b := <-done, <-done
			if a.err != nil {
				a, b = b, a
			}
			if a.err != nil || a.action == b.action && b.err != nil ||
				a.action != b.action && !errors.Is(b.err, domain.Conflict) && !errors.Is(b.err, domain.PreconditionFailed) {
				t.Fatalf("并发审核结果错误 %v %v", a, b)
			}
			got := f.readBotMemory(t, bot)
			if a.action == "approve" {
				if len(got.Items) != 1 || got.Items[0].Content != "仅对来源频道有效" || got.Items[0].Source == nil || *got.Items[0].Source != c.MemorySource {
					t.Fatalf("并发批准内容错误 %+v", got)
				}
				f.checkProposal(t, c, "approved", got.Items[0].ID)
			} else {
				if !reflect.DeepEqual(got, base) {
					t.Fatal("并发拒绝后文档被修改")
				}
				f.checkProposal(t, c, "rejected", "")
			}
		})
	}
}

func TestBotMemoryCandidateArchivedAndDeletedScopes(t *testing.T) {
	f := newFixture(t)
	bot := f.documentBot(t, "校对")
	c := f.memoryProposal(t, bot)
	sibling := sliceChannel(t, f, false).memoryProposal(t, bot)
	another := sliceChannel(t, f, true).memoryProposal(t, bot)
	doc := f.readDocument(t, bot, domain.MemoryDocument)
	initial := f.writeMemoryFile(t, doc, "手写材料")
	archived := true
	ch, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Archived: &archived}, key("archive"))
	if err != nil {
		t.Fatal(err)
	}
	in := domain.MemoryAction{Action: "approve", BaseRevision: initial.Revision, CandidateID: c.CandidateID, Content: c.Content, ConfirmGlobal: true}
	if _, err := f.s.ApplyMemoryAction(f.ctx, bot, in, key("approve")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("来源归档后仍扩大审批范围 %v", err)
	}
	f.checkProposal(t, c, "pending", "")
	reject := domain.MemoryAction{Action: "reject", BaseRevision: initial.Revision, CandidateID: c.CandidateID}
	if _, err := f.s.ApplyMemoryAction(f.ctx, bot, reject, key("reject")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DeleteScope(f.ctx, f.scope, domain.ScopeDeleteInput{ConfirmName: ch.Name}, key("delete")); err != nil {
		t.Fatal(err)
	}
	if page, err := f.s.BotMemoryCandidates(f.ctx, bot, "rejected", domain.PageQuery{}); err != nil || page.PendingCount != 2 || len(page.Items) != 0 {
		t.Fatalf("删除频道后候选范围错误 %+v %v", page, err)
	}
	f.checkProposal(t, sibling, "pending", "")
	if _, err := f.s.DeleteScope(f.ctx, domain.Scope{ProjectID: f.scope.ProjectID}, domain.ScopeDeleteInput{ConfirmName: "测试"}, key("delete-project")); err != nil {
		t.Fatal(err)
	}
	if page, err := f.s.BotMemoryCandidates(f.ctx, bot, "", domain.PageQuery{}); err != nil || page.PendingCount != 1 || len(page.Items) != 1 || page.Items[0] != another {
		t.Fatalf("删除项目后候选范围错误 %+v %v", page, err)
	}
	if got := f.readBotMemory(t, bot); !reflect.DeepEqual(got, initial) {
		t.Fatalf("删除频道或项目修改了手写记忆 %+v", got)
	}
}

func TestBotMemoryCandidateRecoveryBeforeReject(t *testing.T) {
	for _, stage := range []string{"before", "after", "replaced", "archived"} {
		t.Run(stage, func(t *testing.T) {
			f := newFixture(t)
			bot := f.documentBot(t, "校对")
			c := f.memoryProposal(t, bot)
			doc := f.readDocument(t, bot, domain.MemoryDocument)
			base := f.writeMemoryFile(t, doc, "现有材料")
			at := "after"
			if stage == "before" {
				at = "before"
			}
			fault, err := platform.New(f.serviceConfig, &interruptedDocumentStore{Store: f.db, at: at}, f.executor)
			if err != nil {
				t.Fatal(err)
			}
			in := domain.MemoryAction{Action: "approve", BaseRevision: base.Revision, CandidateID: c.CandidateID, Content: "已核对的报告页码", ConfirmGlobal: true}
			if _, err := fault.ApplyMemoryAction(f.ctx, bot, in, key("interrupted")); !errors.Is(err, domain.Unavailable) {
				t.Fatalf("中断未触发 %v", err)
			}
			f.checkProposal(t, c, "pending", "")
			if stage == "archived" {
				archived := true
				if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Archived: &archived}, key("archive")); err != nil {
					t.Fatal(err)
				}
			}
			if err := errors.Join(fault.Close(), f.s.Close(), f.db.Close()); err != nil {
				t.Fatal(err)
			}
			if stage == "replaced" {
				if err := os.WriteFile(doc.Path, []byte("另一位编辑的原稿"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			f.db, err = store.Open(f.databasePath)
			if err != nil {
				t.Fatal(err)
			}
			defer f.db.Close()
			f.s, err = platform.New(f.serviceConfig, f.db, f.executor)
			if err != nil {
				t.Fatal(err)
			}
			defer f.s.Close()
			reject := domain.MemoryAction{Action: "reject", BaseRevision: base.Revision, CandidateID: c.CandidateID}
			if _, err := f.s.ApplyMemoryAction(f.ctx, bot, reject, key("reject")); !errors.Is(err, domain.PreconditionFailed) {
				t.Fatalf("拒绝操作未先恢复中断版本 %v", err)
			}
			got := f.readBotMemory(t, bot)
			replay, err := f.s.ApplyMemoryAction(f.ctx, bot, in, key("interrupted"))
			if stage == "after" {
				if err != nil || got.Conflict || len(got.Items) != 2 || got.Items[1].Source == nil ||
					*got.Items[1].Source != c.MemorySource || !reflect.DeepEqual(got, replay) {
					t.Fatalf("重启后批准结果不一致 %+v %v", got, err)
				}
				f.checkProposal(t, c, "approved", got.Items[1].ID)
				return
			}
			if !got.Conflict || !errors.Is(err, domain.Conflict) {
				t.Fatalf("安装冲突后未阻止审批 %+v %v", got, err)
			}
			f.checkProposal(t, c, "pending", "")
			for _, item := range got.Items {
				if item.Issue != "conflict" || item.Source != nil {
					t.Fatalf("冲突时出现已生效条目 %+v", item)
				}
			}
			if stage == "replaced" && f.readDocument(t, bot, doc.Kind).Content != "另一位编辑的原稿" {
				t.Fatal("恢复覆盖了其他编辑")
			}
			reject.BaseRevision = got.Revision
			if after, err := f.s.ApplyMemoryAction(f.ctx, bot, reject, key("reject")); err != nil || !reflect.DeepEqual(after, got) {
				t.Fatalf("冲突文档拒绝候选不应改动原稿 %+v %v", after, err)
			}
			f.checkProposal(t, c, "rejected", "")
		})
	}
}

func TestBotMemoryCandidateExplicitScopeAndUndo(t *testing.T) {
	f := newFixture(t)
	bot := f.documentBot(t, "校对")
	c := f.memoryProposal(t, bot)
	doc := f.readDocument(t, bot, domain.MemoryDocument)
	initial := f.writeMemoryFile(t, doc, "个人笔记\r\n")
	action := domain.MemoryAction{Action: "approve", CandidateID: c.CandidateID, Content: "勘误已发布", ConfirmGlobal: true}
	saved := f.applyBotMemory(t, initial, action, "approve")
	item := saved.Items[1]
	approved := f.readDocument(t, bot, doc.Kind)
	if item.ProjectID != "" || item.ChannelID != "" || !strings.Contains(approved.Content, "<!--aw:m "+string(item.ID)+"-->") {
		t.Fatalf("显式选择所有频道后范围或受管标记错误 %+v", item)
	}
	undone := f.applyBotMemory(t, saved, domain.MemoryAction{Action: "undo"}, "undo-approval")
	if !reflect.DeepEqual(undone.Items, initial.Items) || undone.CanUndo || f.readDocument(t, bot, doc.Kind).Content != "个人笔记\r\n" {
		t.Fatalf("撤销未精确恢复原稿 %+v", undone)
	}
	f.checkProposal(t, c, "approved", item.ID)
	restored := f.writeMemoryFile(t, approved, approved.Content)
	if !restored.Items[1].Revoked || restored.Items[1].Source == nil || *restored.Items[1].Source != c.MemorySource || restored.Items[1].Issue != "conflict" {
		t.Fatal("磁盘恢复重新启用已撤销的审批")
	}
	plain := f.writeMemoryFile(t, approved, action.Content)
	if len(plain.Items) != 1 || !plain.Items[0].Revoked || plain.Items[0].Issue != "conflict" || plain.Items[0].Source == nil {
		t.Fatalf("去掉标记绕过了撤销 %+v", plain)
	}
}

func TestBotMemoryCandidateRevokedAfterScopePurge(t *testing.T) {
	f := newFixture(t)
	bot := f.documentBot(t, "校对")
	c := f.memoryProposal(t, bot)
	before := f.readBotMemory(t, bot)
	saved := f.applyBotMemory(t, before, domain.MemoryAction{Action: "approve", CandidateID: c.CandidateID, Content: "已撤销的报告批注"}, "approve")
	approved := f.readDocument(t, bot, domain.MemoryDocument)
	removed := f.applyBotMemory(t, saved, domain.MemoryAction{Action: "remove", ID: saved.Items[0].ID}, "revoke")
	if _, err := f.s.DeleteScope(f.ctx, f.scope, domain.ScopeDeleteInput{ConfirmName: "群"}, key("delete")); err != nil {
		t.Fatal(err)
	}
	if after := f.readBotMemory(t, bot); !reflect.DeepEqual(after, removed) {
		t.Fatalf("永久删除改动了文档 %+v", after)
	}
	for _, text := range []string{strings.Replace(approved.Content, "批注", "校对意见", 1), approved.Content} {
		restored := f.writeMemoryFile(t, approved, text)
		if len(restored.Items) != 1 || restored.Items[0].Source == nil || *restored.Items[0].Source != c.MemorySource ||
			restored.Items[0].Issue != "conflict" || !restored.Items[0].Revoked {
			t.Fatalf("永久删除后恢复旧版本丢失了撤销状态 %+v", restored)
		}
	}
}
