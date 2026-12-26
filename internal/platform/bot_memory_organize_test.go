package platform_test

import (
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

func TestBotMemoryOrganizePartialBatchAndUndo(t *testing.T) {
	f := newFixture(t)
	bot := f.documentBot(t, "整理")
	doc := f.readDocument(t, bot, domain.MemoryDocument)
	const body = "周一发报告。  "
	const gap = "\r\n \r\n"
	const start = "摘要\r\n\r\n" + body + gap
	const end = gap + body + "\n\n尾行  \r\n"
	base := f.writeMemoryFile(t, doc, start+body+end)
	c := f.memoryProposal(t, bot)
	entry := domain.MemoryAction{Action: "save", Content: "核对页码", ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID}
	base = f.applyBotMemory(t, base, entry, "channel")
	base = f.applyBotMemory(t, base, domain.MemoryAction{Action: "approve", CandidateID: c.CandidateID, Content: entry.Content}, "approve")
	expired := time.Date(2000, 4, 3, 2, 1, 0, 1, time.UTC)
	entry.Content, entry.ExpiresAt = "旧排班表", &expired
	base = f.applyBotMemory(t, base, entry, "expired")
	base = f.applyBotMemory(t, base, entry, "expired-again")
	original := f.readDocument(t, bot, doc.Kind)
	items := base.Items
	want := []domain.MemorySuggestion{
		{ID: items[2].ID, Reason: "duplicate", KeepID: items[1].ID},
		{ID: items[3].ID, Reason: "duplicate", KeepID: items[1].ID},
		{ID: items[6].ID, Reason: "duplicate", KeepID: items[5].ID},
		{ID: items[7].ID, Reason: "expired"},
		{ID: items[8].ID, Reason: "expired"},
	}
	if !slices.Equal(base.Organization, want) || items[6].Source == nil || *items[6].Source != c.MemorySource {
		t.Fatalf("整理建议或审批来源不符 %+v", base)
	}
	in := domain.MemoryAction{BaseRevision: base.Revision, Action: "organize", Selections: []domain.MemorySuggestion{want[0], want[2], want[4]}}
	saved := f.applyBotMemory(t, base, in, "organize")
	survivors := []domain.MemoryItem{items[0], items[1], items[3], items[4], items[5], items[7]}
	if !saved.CanUndo || !reflect.DeepEqual(saved.Items, survivors) || !slices.Equal(saved.Organization, []domain.MemorySuggestion{want[1], want[3]}) {
		t.Fatalf("保留项、范围、来源或未选建议有变化 %+v", saved)
	}
	retained := strings.Replace(original.Content, start+body+end, start+end, 1)
	for _, i := range []int{6, 8} {
		id := string(items[i].ID)
		retained = strings.Replace(retained, "\r\n\r\n<!--aw:m "+id+"-->\r\n"+items[i].Content+"\r\n<!--aw:/m "+id+"-->", "", 1)
	}
	if raw, err := os.ReadFile(doc.Path); err != nil || string(raw) != retained {
		t.Fatalf("整理影响了其他字节 %q %v", raw, err)
	}
	f.checkProposal(t, c, domain.MemoryCandidateApproved, items[6].ID)
	if replay, err := f.s.ApplyMemoryAction(f.ctx, bot, in, key("organize")); err != nil || !reflect.DeepEqual(replay, saved) {
		t.Fatalf("同键重试结果不一致 %+v %v", replay, err)
	}
	changed := in
	changed.Selections = want
	if _, err := f.s.ApplyMemoryAction(f.ctx, bot, changed, key("organize")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("同键更换选择未被拒绝 %v", err)
	}
	after := f.readDocument(t, bot, doc.Kind)
	if after.ParentRevision != base.Revision || after.Revision != saved.Revision {
		t.Fatal("整理生成了多份版本")
	}
	undo := f.applyBotMemory(t, saved, domain.MemoryAction{Action: "undo"}, "undo")
	if raw, err := os.ReadFile(doc.Path); err != nil || string(raw) != original.Content || undo.CanUndo ||
		!reflect.DeepEqual(undo.Items, items) || !slices.Equal(undo.Organization, want) {
		t.Fatalf("撤销未还原原文、条目或审批来源 %+v %v", undo, err)
	}
	f.checkProposal(t, c, domain.MemoryCandidateApproved, items[6].ID)
	if _, err := f.s.ApplyMemoryAction(f.ctx, bot, in, key("organize")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("撤销后重试覆盖了新版本 %v", err)
	}
}

func TestBotMemoryOrganizeExactTextScopeAndInstant(t *testing.T) {
	f := newFixture(t)
	bot := f.documentBot(t, "精确比较")
	timeout, err := time.Parse(time.RFC3339Nano, "2125-01-02T03:04:05.123456789+08:00")
	if err != nil {
		t.Fatal(err)
	}
	same, later := timeout.UTC(), timeout.Add(time.Nanosecond)
	forms := []string{"记录 A1。", "记录 A1！", "记录 a1。", "记录 A2。", "记录 A1。 ", "记录A1。", "A\nB", "A\r\nB"}
	doc := f.readDocument(t, bot, domain.MemoryDocument)
	base := f.writeMemoryFile(t, doc, strings.Join(forms, "\n\n"))
	entry := domain.MemoryAction{Action: "save", Content: "每月值班", ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID, ExpiresAt: &timeout}
	base = f.applyBotMemory(t, base, entry, "first")
	entry.ExpiresAt = &same
	base = f.applyBotMemory(t, base, entry, "equal")
	entry.ExpiresAt = &later
	base = f.applyBotMemory(t, base, entry, "later")
	entry.ExpiresAt = nil
	base = f.applyBotMemory(t, base, entry, "indefinite")
	entry.ChannelID = ""
	base = f.applyBotMemory(t, base, entry, "project")
	for _, item := range base.Items {
		if item.Issue != "" {
			t.Fatalf("用于比较的记忆未生效 %+v", item)
		}
	}
	group := base.Items[len(forms):]
	want := []domain.MemorySuggestion{{ID: group[1].ID, Reason: "duplicate", KeepID: group[0].ID}}
	if !slices.Equal(base.Organization, want) {
		t.Fatalf("未精确比较文本、范围或到期时间 %+v", base.Organization)
	}
}

func TestBotMemoryOrganizeRejectsInvalidOrStaleSelections(t *testing.T) {
	f := newFixture(t)
	bot := f.documentBot(t, "原稿")
	doc := f.readDocument(t, bot, domain.MemoryDocument)
	const content = "相同\n\n相同\n\n相同\n\n独立"
	before := f.writeMemoryFile(t, doc, content)
	other := f.documentBot(t, "其他")
	foreign := f.writeMemoryFile(t, f.readDocument(t, other, doc.Kind), content)
	first, next := before.Organization[0], before.Organization[1]
	for _, choices := range [][]domain.MemorySuggestion{
		{first, first}, {next, first}, {first, foreign.Organization[0]},
		{{ID: first.KeepID, Reason: "duplicate", KeepID: first.ID}},
		{{ID: first.ID, Reason: "duplicate", KeepID: next.ID}},
		{{ID: first.ID, Reason: "expired"}},
		{{ID: first.ID, Reason: "similar", KeepID: first.KeepID}},
		{{ID: before.Items[3].ID, Reason: "duplicate", KeepID: first.KeepID}},
		{first, {ID: "missing", Reason: "expired"}},
	} {
		in := domain.MemoryAction{Action: "organize", BaseRevision: before.Revision, Selections: choices}
		if _, err := f.s.ApplyMemoryAction(f.ctx, bot, in, key("invalid")); !errors.Is(err, domain.Conflict) {
			t.Fatalf("无效选择未被拒绝 %+v %v", choices, err)
		}
	}
	if raw, err := os.ReadFile(doc.Path); err != nil || string(raw) != content || !reflect.DeepEqual(f.readBotMemory(t, bot), before) {
		t.Fatal("拒绝请求时改动了原文或版本")
	}
	if err := os.WriteFile(doc.Path, []byte("外部修订"), 0600); err != nil {
		t.Fatal(err)
	}
	in := domain.MemoryAction{Action: "organize", BaseRevision: before.Revision, Selections: before.Organization}
	if _, err := f.s.ApplyMemoryAction(f.ctx, bot, in, key("stale")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("外部编辑后仍可整理 %v", err)
	}
	if raw, err := os.ReadFile(doc.Path); err != nil || string(raw) != "外部修订" {
		t.Fatal("旧预览覆盖了外部编辑")
	}
}

func TestBotMemoryOrganizeExpiryDuringPreview(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		bot := f.documentBot(t, "到期边界")
		expiry := time.Now().UTC().Add(time.Hour)
		in := domain.MemoryAction{Action: "save", Content: "本小时有效", ExpiresAt: &expiry}
		base := f.readBotMemory(t, bot)
		for _, k := range []string{"first", "second", "third"} {
			base = f.applyBotMemory(t, base, in, k)
		}
		saved := f.applyBotMemory(t, base, domain.MemoryAction{Action: "organize", Selections: base.Organization[:1]}, "batch")
		if len(saved.Organization) != 1 || saved.Organization[0].Reason != "duplicate" {
			t.Fatalf("预览缺少重复项 %+v", saved)
		}
		time.Sleep(time.Hour)
		stale := domain.MemoryAction{Action: "organize", BaseRevision: saved.Revision, Selections: saved.Organization}
		if _, err := f.s.ApplyMemoryAction(f.ctx, bot, stale, key("stale")); !errors.Is(err, domain.Conflict) {
			t.Fatalf("到期后仍使用旧的重复理由 %v", err)
		}
		current := f.readBotMemory(t, bot)
		if current.Revision != saved.Revision || len(current.Organization) != 2 {
			t.Fatalf("拒绝过时预览时修改了版本或过期项 %+v", current)
		}
		undo := f.applyBotMemory(t, current, domain.MemoryAction{Action: "undo"}, "undo")
		if len(undo.Items) != len(base.Items) || len(undo.Organization) != len(base.Items) {
			t.Fatal("过期后无法完整撤销整理")
		}
		for i, original := range base.Items {
			original.Issue = "expired"
			if !reflect.DeepEqual(undo.Items[i], original) || undo.Organization[i] != (domain.MemorySuggestion{ID: original.ID, Reason: "expired"}) {
				t.Fatalf("撤销后过期条目被重新启用 %+v", undo)
			}
		}
	})
}

func TestBotMemoryOrganizeChecksSourceAndScope(t *testing.T) {
	for _, change := range []string{"离开", "删除来源", "归档目标", "保留项离开", "撤销前归档", "撤销前离开"} {
		t.Run(change, func(t *testing.T) {
			f := newFixture(t)
			bot := f.documentBot(t, "来源")
			c := f.memoryProposal(t, bot)
			target := sliceChannel(t, f, false).scope
			base := f.writeMemoryFile(t, f.readDocument(t, bot, domain.MemoryDocument), "可用原稿\n\n可用原稿")
			first := domain.MemoryAction{Action: "save", Content: "每次报销需附发票", ProjectID: target.ProjectID, ChannelID: target.ChannelID}
			second := first
			second.Action, second.CandidateID = "approve", c.CandidateID
			if change == "保留项离开" {
				first, second = second, first
			}
			base = f.applyBotMemory(t, base, first, "one")
			base = f.applyBotMemory(t, base, second, "two")
			if len(base.Organization) != 2 {
				t.Fatalf("来源有效时预览不全 %+v", base)
			}
			changeAccess := func() {
				t.Helper()
				var err error
				switch change {
				case "删除来源":
					_, err = f.s.DeleteScope(f.ctx, f.scope, domain.ScopeDeleteInput{ConfirmName: "群"}, key("delete"))
				case "归档目标", "撤销前归档":
					archived := true
					_, err = f.s.UpdateChannel(f.ctx, target, domain.ScopeUpdate{Archived: &archived}, key("archive"))
				default:
					_, err = f.s.LeaveMember(f.ctx, f.scope, c.MemberID, key("leave"))
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			in := domain.MemoryAction{BaseRevision: base.Revision, Action: "organize", Selections: base.Organization}
			if strings.HasPrefix(change, "撤销前") {
				saved := f.applyBotMemory(t, base, in, "batch")
				before := f.readDocument(t, bot, domain.MemoryDocument)
				changeAccess()
				undo := domain.MemoryAction{Action: "undo", BaseRevision: saved.Revision}
				if _, err := f.s.ApplyMemoryAction(f.ctx, bot, undo, key("undo")); !errors.Is(err, domain.Conflict) {
					t.Fatalf("权限变化后仍能撤销整批 %v", err)
				}
				if got := f.readDocument(t, bot, domain.MemoryDocument); got.Revision != saved.Revision || got.Content != before.Content {
					t.Fatal("撤销失败后部分条目被恢复")
				}
				return
			}
			changeAccess()
			preview := f.readBotMemory(t, bot)
			if preview.Revision != base.Revision || !slices.Equal(preview.Organization, base.Organization[:1]) {
				t.Fatalf("不可核对来源影响了其余条目 %+v", preview)
			}
			if _, err := f.s.ApplyMemoryAction(f.ctx, bot, in, key("stale")); !errors.Is(err, domain.Conflict) {
				t.Fatalf("整理时未核对原来源或范围 %v", err)
			}
			saved := f.applyBotMemory(t, preview, domain.MemoryAction{Action: "organize", Selections: preview.Organization}, "allowed")
			if len(saved.Items) != 3 || !reflect.DeepEqual(saved.Items[1:], base.Items[2:]) {
				t.Fatal("只整理有效条目时原来源发生变化")
			}
		})
	}
}

func TestBotMemoryOrganizeRestartAndConflicts(t *testing.T) {
	for _, stage := range []string{"after", "before", "archived", "external"} {
		t.Run(stage, func(t *testing.T) {
			f := newFixture(t)
			bot := f.documentBot(t, "中断")
			c := f.memoryProposal(t, bot)
			doc := f.readDocument(t, bot, domain.MemoryDocument)
			before := f.writeMemoryFile(t, doc, "手写\r\n\r\n手写  \r\n")
			entry := domain.MemoryAction{Action: "save", Content: "保留记录", ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID}
			before = f.applyBotMemory(t, before, entry, "save")
			entry.Action, entry.CandidateID = "approve", c.CandidateID
			before = f.applyBotMemory(t, before, entry, "approve")
			original := f.readDocument(t, bot, doc.Kind)
			failure := &interruptedDocumentStore{Store: f.db, at: "after"}
			if stage == "before" {
				failure.at = "before"
			}
			if stage == "external" {
				failure.at = ""
				failure.inject = func() {
					if err := os.WriteFile(doc.Path, []byte("晚到的修改"), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			fault, err := platform.New(f.serviceConfig, failure, f.executor)
			if err != nil {
				t.Fatal(err)
			}
			in := domain.MemoryAction{BaseRevision: before.Revision, Action: "organize", Selections: before.Organization}
			_, err = fault.ApplyMemoryAction(f.ctx, bot, in, key("fault"))
			if stage == "external" {
				defer fault.Close()
				if !errors.Is(err, domain.Conflict) || f.readDocument(t, bot, doc.Kind).Content != "晚到的修改" {
					t.Fatalf("交换前的外部编辑被覆盖 %v", err)
				}
				return
			}
			if !errors.Is(err, domain.Unavailable) {
				t.Fatalf("未触发中断 %v", err)
			}
			if stage == "archived" {
				archived := true
				if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Archived: &archived}, key("archive")); err != nil {
					t.Fatal(err)
				}
			}
			if err := errors.Join(fault.Close(), f.s.Close(), f.db.Close()); err != nil {
				t.Fatal(err)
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
			current := f.readBotMemory(t, bot)
			replay, err := f.s.ApplyMemoryAction(f.ctx, bot, in, key("fault"))
			f.checkProposal(t, c, domain.MemoryCandidateApproved, before.Items[3].ID)
			if stage != "after" {
				if !errors.Is(err, domain.Conflict) || !current.Conflict || current.CanUndo || len(current.Organization) != 0 {
					t.Fatalf("未安装或授权失效时继续了整理 %+v %v", current, err)
				}
				return
			}
			if err != nil || !current.CanUndo || !reflect.DeepEqual(current, replay) || !reflect.DeepEqual(current.Items, before.Items[:3]) {
				t.Fatalf("重启后未恢复整批结果 %+v %v", current, err)
			}
			undone := f.applyBotMemory(t, current, domain.MemoryAction{Action: "undo"}, "undo")
			if !reflect.DeepEqual(undone.Items, before.Items) || f.readDocument(t, bot, doc.Kind).Content != original.Content {
				t.Fatal("重启后撤销未完整恢复审批和原文")
			}
		})
	}
}

func TestBotMemoryOrganizeKeepsFirstAvailableAfterSourceDeleted(t *testing.T) {
	f := newFixture(t)
	bot := f.documentBot(t, "来源变动")
	c := f.memoryProposal(t, bot)
	target := sliceChannel(t, f, false).scope
	in := domain.MemoryAction{
		Action: "approve", CandidateID: c.CandidateID, Content: "资料交接",
		ProjectID: target.ProjectID, ChannelID: target.ChannelID,
	}
	before := f.applyBotMemory(t, f.readBotMemory(t, bot), in, "first")
	in.Action, in.CandidateID = "save", ""
	before = f.applyBotMemory(t, before, in, "second")
	before = f.applyBotMemory(t, before, in, "third")
	if len(before.Organization) != 2 || before.Organization[1].KeepID != before.Items[0].ID {
		t.Fatalf("未保留首个可用项 %+v", before)
	}
	if _, err := f.s.DeleteScope(f.ctx, f.scope, domain.ScopeDeleteInput{ConfirmName: "群"}, key("delete")); err != nil {
		t.Fatal(err)
	}
	current := f.readBotMemory(t, bot)
	expected := []domain.MemorySuggestion{{ID: before.Items[2].ID, Reason: "duplicate", KeepID: before.Items[1].ID}}
	if !slices.Equal(current.Organization, expected) {
		t.Fatalf("来源删除后未重新选择首个可用项 %+v", current)
	}
	stale := domain.MemoryAction{BaseRevision: before.Revision, Action: "organize", Selections: before.Organization[1:]}
	if _, err := f.s.ApplyMemoryAction(f.ctx, bot, stale, key("stale")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("保留项变化后旧预览仍可提交 %v", err)
	}
	next := f.applyBotMemory(t, current, domain.MemoryAction{Action: "organize", Selections: current.Organization}, "new")
	if !reflect.DeepEqual(next.Items, before.Items[:2]) {
		t.Fatalf("改动了无法核对的来源或保留项 %+v", next)
	}
}

func TestBotMemoryOrganizePreservesRevokedCopies(t *testing.T) {
	f := newFixture(t)
	bot := f.documentBot(t, "已撤销")
	c := f.memoryProposal(t, bot)
	const plain = "手稿\n\n手稿"
	doc := f.readDocument(t, bot, domain.MemoryDocument)
	base := f.writeMemoryFile(t, doc, plain)
	approved := f.applyBotMemory(t, base, domain.MemoryAction{Action: "approve", CandidateID: c.CandidateID, Content: "已核实的批注"}, "approve")
	block := strings.TrimPrefix(f.readDocument(t, bot, doc.Kind).Content, plain)
	f.applyBotMemory(t, approved, domain.MemoryAction{Action: "remove", ID: approved.Items[2].ID}, "revoke")
	before := f.writeMemoryFile(t, doc, plain+block+block)
	if len(before.Organization) != 1 || len(before.Items) != 4 {
		t.Fatalf("已撤销副本参与整理 %+v", before)
	}
	for _, item := range before.Items[2:] {
		if !item.Revoked || item.Issue != "conflict" || item.Source == nil || *item.Source != c.MemorySource {
			t.Fatalf("副本没有保留撤销信息 %+v", item)
		}
	}
	in := domain.MemoryAction{Action: "organize", Selections: before.Organization, BaseRevision: before.Revision}
	in.Selections = append(in.Selections, domain.MemorySuggestion{ID: before.Items[3].ID, Reason: "duplicate", KeepID: before.Items[2].ID})
	if _, err := f.s.ApplyMemoryAction(f.ctx, bot, in, key("revoked")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("将撤销副本作为有效项整理 %v", err)
	}
	next := f.applyBotMemory(t, before, domain.MemoryAction{Action: "organize", Selections: before.Organization}, "valid")
	if !reflect.DeepEqual(next.Items[1:], before.Items[2:]) || f.readDocument(t, bot, doc.Kind).Content != "手稿"+block+block {
		t.Fatal("整理时改动了冲突副本")
	}
	undo := f.applyBotMemory(t, next, domain.MemoryAction{Action: "undo"}, "undo")
	if !reflect.DeepEqual(undo.Items, before.Items) || f.readDocument(t, bot, doc.Kind).Content != plain+block+block {
		t.Fatal("撤销整理时改变了原审批状态或副本")
	}
	f.checkProposal(t, c, domain.MemoryCandidateApproved, approved.Items[2].ID)
}

func TestBotMemoryOrganizeConcurrentApproval(t *testing.T) {
	f := newFixture(t)
	bot := f.documentBot(t, "并发审核")
	c := f.memoryProposal(t, bot)
	base := f.writeMemoryFile(t, f.readDocument(t, bot, domain.MemoryDocument), "手写\n\n手写")
	start := make(chan struct{})
	organized, approved := make(chan error, 1), make(chan error, 1)
	run := func(action domain.MemoryAction, result chan error) {
		<-start
		action.BaseRevision = base.Revision
		_, err := f.s.ApplyMemoryAction(f.ctx, bot, action, key(action.Action))
		result <- err
	}
	go run(domain.MemoryAction{Action: "organize", Selections: base.Organization}, organized)
	go run(domain.MemoryAction{Action: "approve", CandidateID: c.CandidateID, Content: "发票审核"}, approved)
	close(start)
	organizeErr, approveErr := <-organized, <-approved
	next := f.readBotMemory(t, bot)
	if doc := f.readDocument(t, bot, domain.MemoryDocument); doc.ParentRevision != base.Revision || doc.Revision != next.Revision {
		t.Fatal("并发确认生成了多份版本")
	}
	switch {
	case organizeErr == nil && errors.Is(approveErr, domain.PreconditionFailed):
		if !reflect.DeepEqual(next.Items, base.Items[:1]) {
			t.Fatal("整理后混入了过期审批")
		}
		f.checkProposal(t, c, domain.MemoryCandidatePending, "")
	case approveErr == nil && errors.Is(organizeErr, domain.PreconditionFailed):
		if len(next.Items) != 3 || !reflect.DeepEqual(next.Items[:2], base.Items) {
			t.Fatal("审批后混入了过期整理")
		}
		f.checkProposal(t, c, domain.MemoryCandidateApproved, next.Items[2].ID)
	default:
		t.Fatalf("并发整理和审批结果有误 %v %v", organizeErr, approveErr)
	}
}

func TestBotMemoryOrganizeIndependentApprovals(t *testing.T) {
	f := newFixture(t)
	bot := f.documentBot(t, "独立审核")
	a := f.memoryProposal(t, bot)
	b := sliceChannel(t, f, false).memoryProposal(t, bot)
	draft := domain.MemoryAction{Action: "approve", CandidateID: a.CandidateID, Content: "每周一复核排期", ConfirmGlobal: true}
	before := f.applyBotMemory(t, f.readBotMemory(t, bot), draft, "a")
	draft.CandidateID = b.CandidateID
	before = f.applyBotMemory(t, before, draft, "b")
	doc := f.readDocument(t, bot, domain.MemoryDocument)
	if len(before.Organization) != 1 || before.Organization[0].KeepID != before.Items[0].ID || before.Organization[0].ID != before.Items[1].ID {
		t.Fatalf("独立审核的同文项无法整理 %+v", before)
	}
	organize := domain.MemoryAction{Action: "organize", Selections: before.Organization}
	saved := f.applyBotMemory(t, before, organize, "batch")
	if !reflect.DeepEqual(saved.Items, before.Items[:1]) || saved.Items[0].Source == nil || *saved.Items[0].Source != a.MemorySource {
		t.Fatal("保留项的独立来源发生变化")
	}
	f.checkProposal(t, a, domain.MemoryCandidateApproved, before.Items[0].ID)
	f.checkProposal(t, b, domain.MemoryCandidateApproved, before.Items[1].ID)
	undo := f.applyBotMemory(t, saved, domain.MemoryAction{Action: "undo"}, "undo")
	if !reflect.DeepEqual(undo.Items, before.Items) || undo.Items[1].Source == nil || *undo.Items[1].Source != b.MemorySource {
		t.Fatal("撤销后未恢复独立审批")
	}
	f.applyBotMemory(t, undo, organize, "again")
	copied := f.writeMemoryFile(t, doc, doc.Content)
	if len(copied.Items) != 2 || !copied.Items[1].Revoked || copied.Items[1].Issue != "conflict" || len(copied.Organization) != 0 {
		t.Fatal("从磁盘恢复原文重新启用了被移出的批准")
	}
}
