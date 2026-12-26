package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

func promotionDraft(memory domain.BotMemory, scope domain.Scope) domain.MemoryPromotionDraft {
	return domain.MemoryPromotionDraft{
		Scope: scope, ID: memory.Items[0].ID, BaseRevision: memory.Revision,
		Problem: "漏页", Decision: "逐页校对", Component: "周报", ApplicableVersion: "v2", Conditions: "导出前",
	}
}

func (f fixture) reviewPromotion(t *testing.T, memory domain.BotMemory) domain.MemoryPromotionConfirmation {
	t.Helper()
	preview, err := f.s.PreviewMemoryPromotion(f.ctx, memory.BotID, promotionDraft(memory, f.scope))
	if err != nil {
		t.Fatal(err)
	}
	return domain.MemoryPromotionConfirmation{MemoryPromotionPreview: preview, Confirm: true}
}

func (f fixture) promotionHistory(t *testing.T, count int) []domain.Message {
	t.Helper()
	page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil || len(page.Items) != count {
		t.Fatalf("频道消息应有 %d 条，实际 %d 条，错误 %v", count, len(page.Items), err)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		queue, err := r.WakeupQueue(20, domain.Wakeup{})
		if len(queue) != 0 {
			t.Fatal("预览或提升唤醒了成员")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return page.Items
}

type promotionFaultStore struct {
	domain.Store
	fail bool
}

type promotionFaultTx struct {
	domain.Transaction
}

func (s *promotionFaultStore) Update(ctx context.Context, fn func(domain.Transaction) error) error {
	return s.Store.Update(ctx, func(tx domain.Transaction) error {
		if s.fail {
			return fn(promotionFaultTx{tx})
		}
		return fn(tx)
	})
}

func (promotionFaultTx) InsertExperienceMemorySource(domain.ID, domain.ExperienceMemorySource) error {
	return domain.Unavailable
}

func TestBotMemoryPromotionRollbackAndConcurrentRetry(t *testing.T) {
	f := newFixture(t)
	bot := f.documentBot(t, "校对")
	memory := f.applyBotMemory(t, f.readBotMemory(t, bot), domain.MemoryAction{Action: "save", Content: "私密记忆"}, "save")
	memory = f.applyBotMemory(t, memory, domain.MemoryAction{Action: "save", Content: "另一条私密记忆"}, "append")
	fault := &promotionFaultStore{Store: f.db, fail: true}
	service, err := platform.New(f.serviceConfig, fault, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	f.s = service
	events, err := service.Events().Subscribe(t.Context(), f.scope, "")
	if err != nil {
		t.Fatal(err)
	}
	in := f.reviewPromotion(t, memory)
	if in.SourceRevision != memory.Items[0].SourceRevision || in.SourceRevision == in.BaseRevision || in.OriginalMessageID != "" || in.Notice == "" {
		t.Fatal("预览未区分来源版本和当前文档版本，或缺少系统记录说明")
	}
	f.promotionHistory(t, 0)
	if _, err := service.PromoteMemory(f.ctx, bot, in, key("promote")); !errors.Is(err, domain.Unavailable) {
		t.Fatalf("模拟来源写入失败未生效 %v", err)
	}
	f.promotionHistory(t, 0)
	page, err := service.Experiences(f.ctx, f.scope, "", domain.PageQuery{})
	if err != nil || len(page.Items) != 0 || len(events) != 0 {
		t.Fatalf("失败后留下了经验或通知 %v", err)
	}
	fault.fail = false
	type result struct {
		item domain.ProjectExperience
		err  error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			item, err := service.PromoteMemory(f.ctx, bot, in, key("promote"))
			results <- result{item, err}
		}()
	}
	a, b := <-results, <-results
	if a.err != nil || b.err != nil || !reflect.DeepEqual(a.item, b.item) {
		t.Fatalf("并发重试结果不一致 %v %v", a.err, b.err)
	}
	message := f.promotionHistory(t, 1)[0]
	if message.ID != a.item.OriginalMessageID || message.Content != "已确认一条来自 Bot 记忆的项目经验。" ||
		message.SenderID != domain.Platform || message.SourceKind != domain.SourcePlatform || len(message.RecipientMemberIDs) != 0 {
		t.Fatal("频道只应出现不含原文的系统记录")
	}
	if len(events) != 2 || (<-events).EntityID != message.ID || (<-events).EntityID != a.item.ID {
		t.Fatal("消息和经验应各通知一次")
	}
	f.applyBotMemory(t, memory, domain.MemoryAction{Action: "remove", ID: in.ID}, "revoke")
	page, err = service.Experiences(f.ctx, f.scope, "逐页", domain.PageQuery{})
	if err != nil || len(page.Items) != 1 || !reflect.DeepEqual(page.Items[0], a.item) {
		t.Fatalf("撤销记忆不应删除已收录的经验或来源 %v", err)
	}
	if _, err := service.RetireExperience(f.ctx, f.scope.ProjectID, a.item.ID, domain.RetireExperienceInput{RetirementMessageID: message.ID}, key("invalid")); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("系统记录不能代表人工停用 %v", err)
	}
	answer := storedSourceMessage(t, f, domain.MessageInput{Content: "停止使用"}, key("stop"))
	retired, err := service.RetireExperience(f.ctx, f.scope.ProjectID, a.item.ID, domain.RetireExperienceInput{RetirementMessageID: answer.ID}, key("retire"))
	if err != nil || retired.RetiredAt == nil || retired.MemorySource == nil || *retired.MemorySource != *a.item.MemorySource {
		t.Fatalf("停用后丢失来源 %v", err)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		items, err := r.PromptExperiences(f.scope, "")
		if len(items) != 0 {
			t.Fatal("已停用经验仍在聊天提示中")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.DeleteScope(f.ctx, f.scope, domain.ScopeDeleteInput{ConfirmName: "群"}, key("purge")); err != nil {
		t.Fatal(err)
	}
	if _, err := service.PromoteMemory(f.ctx, bot, in, key("promote")); !errors.Is(err, domain.NotFound) {
		t.Fatalf("频道永久删除后还能重放旧回执 %v", err)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		sources, err := r.ExperienceMemorySources([]domain.ID{a.item.ID})
		if len(sources) != 0 {
			t.Fatal("永久删除频道后仍残留来源绑定")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestBotMemoryPromotionApprovedSourceAndScope(t *testing.T) {
	f := newFixture(t)
	bot := f.documentBot(t, "校对")
	candidate := f.memoryProposal(t, bot)
	before := f.readBotMemory(t, bot)
	pending := domain.MemoryPromotionDraft{
		Scope: f.scope, ID: candidate.CandidateID, BaseRevision: before.Revision,
		Problem: "草案", Decision: "草案", Component: "导出", ApplicableVersion: "v2",
	}
	if _, err := f.s.PreviewMemoryPromotion(f.ctx, bot, pending); !errors.Is(err, domain.Conflict) {
		t.Fatalf("待审候选被当作生效记忆 %v", err)
	}
	memory := f.applyBotMemory(t, before, domain.MemoryAction{Action: "approve", CandidateID: candidate.CandidateID, Content: "私人批注"}, "approve")
	sibling := sliceChannel(t, f, false)
	other := sliceChannel(t, f, true)
	check := func(memory domain.BotMemory, scope domain.Scope, want error) {
		t.Helper()
		_, err := f.s.PreviewMemoryPromotion(f.ctx, bot, promotionDraft(memory, scope))
		if !errors.Is(err, want) {
			t.Fatalf("预览范围检查错误 %v，预期 %v", err, want)
		}
	}
	check(memory, sibling.scope, domain.Forbidden)
	check(memory, other.scope, domain.Forbidden)
	foreign := f.documentBot(t, "其他")
	if _, err := f.s.PreviewMemoryPromotion(f.ctx, foreign, promotionDraft(memory, f.scope)); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("其他 Bot 的版本不能用于预览 %v", err)
	}
	local := f.reviewPromotion(t, memory)
	if local.OriginalMessageID != candidate.MessageID || local.Notice != "" {
		t.Fatal("未复用已审批候选的触发消息")
	}
	item, err := f.s.PromoteMemory(f.ctx, bot, local, key("approve-local"))
	if err != nil || item.MemorySource == nil || item.MemorySource.SystemReceipt || item.OriginalMessageID != candidate.MessageID ||
		item.ConfirmationMessageID != "" || f.promotionHistory(t, 1)[0].ID != candidate.MessageID {
		t.Fatalf("频道来源丢失，或新增了不必要的确认记录 %v", err)
	}
	entry := memory.Items[0]
	edit := domain.MemoryAction{Action: "save", ID: entry.ID, Content: entry.Content, ProjectID: f.scope.ProjectID}
	project := f.applyBotMemory(t, memory, edit, "project")
	check(project, other.scope, domain.Forbidden)
	cross := sibling.reviewPromotion(t, project)
	if cross.OriginalMessageID != "" || cross.Notice == "" {
		t.Fatal("跨频道预览暴露了其他频道的来源消息")
	}
	copied, err := f.s.PromoteMemory(f.ctx, bot, cross, key("approve-sibling"))
	if err != nil || copied.MemorySource == nil || !copied.MemorySource.SystemReceipt || copied.OriginalMessageID == candidate.MessageID ||
		sibling.promotionHistory(t, 1)[0].ID != copied.OriginalMessageID {
		t.Fatalf("跨频道收录未使用本频道系统记录 %v", err)
	}
	for _, value := range []any{local, item, cross, copied} {
		raw, err := json.Marshal(value)
		if err != nil || strings.Contains(string(raw), candidate.Source) || strings.Contains(string(raw), candidate.Content) ||
			strings.Contains(string(raw), string(candidate.TurnID)) || strings.Contains(string(raw), entry.Content) {
			t.Fatal("外部出处、建议或未选记忆正文进入了项目经验")
		}
	}
	edit.ProjectID = ""
	global := f.applyBotMemory(t, project, edit, "global")
	target := other.reviewPromotion(t, global)
	if _, err := f.s.LeaveMember(f.ctx, f.scope, candidate.MemberID, key("leave")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.PromoteMemory(f.ctx, bot, target, key("revoked")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("未在确认时重新检查来源成员 %v", err)
	}
	other.promotionHistory(t, 0)
}

func TestBotMemoryPromotionRequiresCurrentReview(t *testing.T) {
	f := newFixture(t)
	bot := f.documentBot(t, "校对")
	memory := f.applyBotMemory(t, f.readBotMemory(t, bot), domain.MemoryAction{Action: "save", Content: "私有资料"}, "save")
	in := f.reviewPromotion(t, memory)
	reject := func(want error) {
		t.Helper()
		if _, err := f.s.PromoteMemory(f.ctx, bot, in, key("reject")); !errors.Is(err, want) {
			t.Fatalf("失效预览返回 %v，预期 %v", err, want)
		}
	}
	renamed := "正式发布"
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Name: &renamed}, key("rename")); err != nil {
		t.Fatal(err)
	}
	reject(domain.PreconditionFailed)
	in = f.reviewPromotion(t, memory)
	archived := true
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Archived: &archived}, key("archive")); err != nil {
		t.Fatal(err)
	}
	reject(domain.Conflict)
	archived = false
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Archived: &archived}, key("restore")); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Minute)
	expired := f.applyBotMemory(t, memory, domain.MemoryAction{Action: "save", ID: in.ID, Content: "私有资料", ExpiresAt: &past}, "expire")
	reject(domain.PreconditionFailed)
	if _, err := f.s.PreviewMemoryPromotion(f.ctx, bot, promotionDraft(expired, f.scope)); !errors.Is(err, domain.Conflict) {
		t.Fatalf("过期条目不能提升 %v", err)
	}
	doc := f.readDocument(t, bot, domain.MemoryDocument)
	conflict := f.writeMemoryFile(t, doc, strings.Replace(doc.Content, "私有资料", "外部修改", 1))
	if _, err := f.s.PreviewMemoryPromotion(f.ctx, bot, promotionDraft(conflict, f.scope)); !errors.Is(err, domain.Conflict) {
		t.Fatalf("冲突条目不能提升 %v", err)
	}
	removed := f.applyBotMemory(t, conflict, domain.MemoryAction{Action: "remove", ID: conflict.Items[0].ID}, "remove")
	draft := promotionDraft(conflict, f.scope)
	draft.BaseRevision = removed.Revision
	if _, err := f.s.PreviewMemoryPromotion(f.ctx, bot, draft); !errors.Is(err, domain.Conflict) {
		t.Fatalf("已删除条目不能提升 %v", err)
	}
	f.promotionHistory(t, 0)
}

func TestBotMemoryPromotionReadOnlyDiskChecks(t *testing.T) {
	for _, change := range []string{"external", "late", "invalid", "pending"} {
		t.Run(change, func(t *testing.T) {
			f := newFixture(t)
			bot := f.documentBot(t, "校对")
			doc := f.readDocument(t, bot, domain.MemoryDocument)
			held, err := os.OpenFile(doc.Path, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer held.Close()
			doc = f.saveDocument(t, bot, doc, "初版", "save")
			if change == "late" {
				for i := range 18 {
					text := fmt.Sprint("版本", i)
					doc = f.saveDocument(t, bot, doc, text, text)
				}
			}
			memory := f.readBotMemory(t, bot)
			in := f.reviewPromotion(t, memory)
			want := domain.Conflict
			switch change {
			case "external":
				want = domain.PreconditionFailed
				err = os.WriteFile(doc.Path, []byte("外部更新"), 0600)
			case "late":
				_, err = held.WriteString("旧文件句柄迟写")
			case "invalid":
				_, err = held.WriteString("\x00")
			case "pending":
				fault, e := platform.New(f.serviceConfig, &interruptedDocumentStore{Store: f.db, at: "before"}, f.executor)
				if e != nil {
					t.Fatal(e)
				}
				defer fault.Close()
				action := domain.MemoryAction{Action: "save", Content: "中断写入", BaseRevision: memory.Revision}
				if _, e := fault.ApplyMemoryAction(f.ctx, bot, action, key("pending")); !errors.Is(e, domain.Unavailable) {
					t.Fatalf("未触发中断写入 %v", e)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.PreviewMemoryPromotion(f.ctx, bot, in.MemoryPromotionDraft); !errors.Is(err, want) {
				t.Fatalf("预览没有拒绝磁盘变化 %v", err)
			}
			if _, err := f.s.PromoteMemory(f.ctx, bot, in, key("promote")); !errors.Is(err, want) {
				t.Fatalf("确认没有拒绝磁盘变化 %v", err)
			}
			if err := f.db.View(f.ctx, func(r domain.Reader) error {
				current, err := r.BotDocumentVersion(doc.BotDocumentKey, "")
				if err != nil || current.Revision != memory.Revision {
					t.Fatalf("提升过程不应写入文档版本 %v", err)
				}
				pending, err := r.PendingDocumentWrite(doc.BotDocumentKey)
				if (pending != nil) != (change == "pending") {
					t.Fatal("提升过程改变了待完成的文档写入")
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
			f.promotionHistory(t, 0)
		})
	}
}

func TestBotMemoryPromotionChannelAccess(t *testing.T) {
	for _, mode := range []string{"chat", "share", "sibling"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			bot := f.documentBot(t, "校对")
			doc := f.readDocument(t, bot, domain.MemoryDocument)
			memory := f.writeMemoryFile(t, doc, "私有原文\n\n其他私有条目")
			in := f.reviewPromotion(t, memory)
			item, err := f.s.PromoteMemory(f.ctx, bot, in, key("promote"))
			if err != nil {
				t.Fatal(err)
			}
			if mode == "sibling" {
				f = sliceChannel(t, f, false)
			}
			member := f.member(t, "接手成员", domain.Permanent)
			if mode == "share" {
				if _, err := f.s.ShareExperience(f.ctx, f.scope.ProjectID, item.ID, domain.ShareExperienceInput{RecipientMemberID: member.ID}, key("share")); err != nil {
					t.Fatal(err)
				}
			} else {
				setChatDefault(t, f, member.ID, "default")
				f.message(t, domain.MessageInput{Content: "今天进度如何？"}, key("chat"))
			}
			startConsoleProvider(t, f)
			req := nextRun(t, f.p)
			waitFor(t, func() bool {
				runs, err := f.s.AgentRuns(f.ctx, f.scope, member.ID, domain.PageQuery{})
				return err == nil && len(runs.Items) != 0 && runs.Items[0].State == domain.RunRunning
			})
			sourceID := "experience:" + string(item.ID)
			if strings.Contains(req.Prompt, sourceID) != (mode != "sibling") || strings.Contains(req.Prompt, in.Decision) != (mode == "share") {
				t.Fatal("聊天、定向分享或跨频道的提示内容不符合既有项目经验规则")
			}
			page, err := policyMCP[domain.Page[json.RawMessage]](t, libraryAPI(t, f), req.MCPToken, domain.ToolReadHistory, domain.ToolReadHistoryInput{SourceID: sourceID})
			if mode == "sibling" {
				if len(page.Items) != 0 || err != nil && !errors.Is(err, domain.NotFound) && !errors.Is(err, domain.Forbidden) {
					t.Fatalf("其他频道可读取项目经验或返回了意外错误 %v", err)
				}
				return
			}
			if err != nil || len(page.Items) != 1 {
				t.Fatalf("无法按编号回读本频道经验 %v", err)
			}
			record := string(page.Items[0])
			for _, field := range []string{in.Problem, in.Decision, in.Component, in.ApplicableVersion, in.Conditions} {
				if !strings.Contains(record, field) {
					t.Fatal("回读经验缺少已确认的公开内容")
				}
			}
			for _, private := range []string{string(bot), string(in.ID), in.SourceRevision, "memory_source", "私有原文", "其他私有条目", doc.Path} {
				if strings.Contains(req.Prompt, private) || strings.Contains(record, private) {
					t.Fatal("成员通过提示或工具读到了私有来源")
				}
			}
		})
	}
}
