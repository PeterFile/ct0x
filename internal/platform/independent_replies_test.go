package platform_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/coordination"
	"agentworkspace/internal/domain"
)

const pairRequest = "你们两个分别在项目根目录写下你们认为最值得优化的点"

func TestIndependentReplies(t *testing.T) {
	f := newFixture(t)
	a := f.member(t, "天然", domain.Permanent)
	b := f.member(t, "科技", domain.Permanent)
	setChatDefault(t, f, a.ID, "lead")
	budgetedDiscussionChannel(t, f, 1)
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	in := domain.MessageInput{Content: pairRequest}
	source := f.message(t, in, key("pair")).Message
	if f.message(t, in, key("pair")).Message.ID != source.ID {
		t.Fatal("重复发送生成了另一条原话")
	}
	routed := routeMessage(t, f, source.ID, domain.MessageRouteResolved)
	checkBudgetedDiscussionAudience(t, domain.MessageResult{Message: routed}, a.ID, b.ID)
	runs := takeBudgetedDiscussionRuns(t, ready, f.scope, a, b)
	for _, run := range runs {
		checkPromptTools(t, f, run.id, run.request)
		if !strings.Contains(run.request.Prompt, pairRequest) {
			t.Fatal("未收到用户原话")
		}
	}
	if _, err := budgetedDiscussionPost(f, runs[a.ID].id, "repeat", "请你也回答", b.ID); err == nil {
		t.Fatal("分别答复时又唤醒了对方")
	}
	runs[a.ID].finish <- "我选自动化验证。"
	runs[b.ID].finish <- "我选内存管理。"
	for id, text := range map[domain.ID]string{a.ID: "我选自动化验证。", b.ID: "我选内存管理。"} {
		run := waitForContextRun(t, f, f.scope, id, source.ID)
		if run.Reply == nil || run.Reply.Content != text || run.Reply.ReplyToMessageID != source.ID || run.Reply.SenderID != id {
			t.Fatalf("没有独立回复用户原话 %+v", run.Reply)
		}
	}
	history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil || len(history.Items) != 3 {
		t.Fatalf("频道应只有原话和两条答复 %+v %v", history, err)
	}
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 0 {
		t.Fatalf("分别答复不应新建任务 %+v %v", tasks, err)
	}
}

func independentProject(t *testing.T, root string) (fixture, domain.Member, domain.Member, <-chan budgetedDiscussionRun) {
	t.Helper()
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	a := f.member(t, "天然", domain.Permanent)
	b := f.member(t, "科技", domain.Permanent)
	setChatDefault(t, f, a.ID, "lead")
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	return f, a, b, ready
}

func writeProjectFile(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func projectFileText(t *testing.T, dir, name string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func awaitProjectReceipt(t *testing.T, f fixture, id domain.ID) (run domain.AgentRun) {
	t.Helper()
	waitFor(t, func() bool {
		var err error
		run, err = f.s.AgentRun(f.ctx, id)
		return err == nil && run.Receipt != nil
	})
	return run
}

func TestIndependentRepliesInSharedProject(t *testing.T) {
	root := directProjectRoot(t)
	writeProjectFile(t, root, "建议.md", "原有草稿")
	f, a, b, ready := independentProject(t, root)
	in := domain.MessageInput{Content: pairRequest, References: []domain.MessageReference{{Kind: "file", CopyID: f.scope.ProjectID, Path: "建议.md"}}}
	source := f.message(t, in, key("pair")).Message
	routed := routeMessage(t, f, source.ID, domain.MessageRouteResolved)
	checkBudgetedDiscussionAudience(t, domain.MessageResult{Message: routed}, a.ID, b.ID)
	runs := takeBudgetedDiscussionRuns(t, ready, f.scope, a, b)
	if runs[a.ID].request.CWD == runs[b.ID].request.CWD {
		t.Fatal("两名成员共用工作目录")
	}
	bus := f.s.Events().(*coordination.Events)
	notes := map[domain.ID]string{a.ID: "补充自动化验证。", b.ID: "优化内存管理。"}
	names := map[domain.ID]string{a.ID: "测试计划.txt", b.ID: "memory.toml"}
	authors := map[domain.ID]string{a.ID: a.Name, b.ID: b.Name}
	for member, run := range runs {
		req := run.request
		turn := readTurn(t, req)
		if turn.ReplyAs != authors[member] || !strings.Contains(turn.Instructions, "reply independently") || turn.ProposalHeading != "" {
			t.Error("独立答复缺少当前成员身份或混入主频道的方案卡")
		}
		if req.CWD == root || !req.SingleUse || req.NativeSessionID != "" || !strings.Contains(req.Prompt, pairRequest) ||
			strings.Contains(req.SystemPrompt+req.Prompt, root) || projectFileText(t, req.CWD, "建议.md") != "原有草稿" {
			t.Fatal("没有隔开工作目录，或丢失项目资料与原话")
		}
		writeProjectFile(t, req.CWD, names[member], notes[member])
		bus.PublishLiveActivity(f.scope, run.id.TurnID, member, domain.ProviderActivity{Phase: domain.LiveResponding, Text: "尚未核实"})
	}
	for _, frame := range bus.LiveActivityFrames(f.scope, nil) {
		if frame.Text != "" {
			t.Fatal("文件核实前发布了运行器正文")
		}
	}
	writeProjectFile(t, root, "用户.txt", "用户同时修改")
	for member, run := range runs {
		run.finish <- notes[member] + "已写入 " + names[member]
	}
	waitFor(t, func() bool {
		page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
		return err == nil && len(page.Items) == 3
	})
	changes, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{})
	if err != nil || len(changes.Items) != 2 {
		t.Fatalf("应有两条独立变更 %+v %v", changes, err)
	}
	for _, change := range changes.Items {
		if change.TriggerMessageID != source.ID || change.ReplyMessageID == "" || len(change.Files) != 1 ||
			change.TaskID != "" || change.RunID != runs[change.MemberID].id.TurnID || change.Attribution != "isolated" {
			t.Fatalf("变更没有独立关联用户原话、成员和答复 %+v", change)
		}
		path := change.Files[0].Path
		if path != names[change.MemberID] || projectFileText(t, root, path) != notes[change.MemberID] {
			t.Fatalf("文件或作者错误 %s", path)
		}
		run, err := f.s.AgentRun(f.ctx, change.RunID)
		if err != nil || run.Trigger == nil || run.Trigger.ID != source.ID || run.Reply == nil || run.Reply.ReplyToMessageID != source.ID ||
			run.Reply.SenderID != change.MemberID || run.Reply.Content != notes[change.MemberID]+"已写入 "+path || run.WorkspaceAccess != "独立项目副本" {
			t.Fatalf("答复来源或工作位置不符 %+v %v", run.Reply, err)
		}
		trace, err := f.s.AgentRunTrace(f.ctx, change.RunID)
		if err != nil || len(trace.Runs) != 2 {
			t.Fatalf("应只有两次运行 %v", err)
		}
		for _, entry := range trace.Runs {
			if entry.MessageID != source.ID || entry.RootMessageID != source.ID {
				t.Fatalf("追踪不能定位到用户原话 %+v", entry)
			}
		}
		delete(notes, change.MemberID)
	}
	if projectFileText(t, root, "建议.md") != "原有草稿" || projectFileText(t, root, "用户.txt") != "用户同时修改" || len(notes) != 0 {
		t.Fatal("改动已有文件或没有两位独立作者")
	}
	if f.message(t, in, key("pair")).Message.ID != source.ID || len(f.p.runs) != 2 {
		t.Fatal("重试重复执行")
	}
	waitFor(t, func() bool {
		dirs, err := os.ReadDir(filepath.Join(f.serviceConfig.DataDir, "parallel"))
		return err == nil && len(dirs) == 0
	})
}

func TestIndependentReplyRecipients(t *testing.T) {
	f := newFixture(t)
	a := f.member(t, "天然", domain.Permanent)
	b := f.member(t, "科技", domain.Permanent)
	setChatDefault(t, f, a.ID, "lead")
	check := func(in domain.MessageInput, want ...domain.ID) {
		t.Helper()
		result, err := f.completeFixtureRoute(f.ctx, f.message(t, in, key(in.Content)))
		if err != nil {
			t.Fatal(err)
		}
		if len(want) == 0 {
			route := result.Message.Route
			if route.Status != domain.MessageRouteUnavailable || len(route.RecipientMemberIDs) != 0 || !strings.Contains(route.Detail, "@") {
				t.Fatalf("应请用户指明两位成员 %+v", route)
			}
			return
		}
		checkBudgetedDiscussionAudience(t, result, want...)
	}
	for _, text := range []string{
		"请你们两位各自说说改进建议", "你俩每人写一份总结", "你们俩，分别给出优先级",
		"你们两位在项目根目录分别写下建议", "你们两个分别在根目录写下建议，不要覆盖现有文件",
	} {
		check(domain.MessageInput{Content: text}, a.ID, b.ID)
	}
	for _, text := range []string{
		"你们两个讨论一下技术栈", "你们两个分别讨论一下技术栈", "你们两个别分别写文档",
		"你们两个分别不要写入目录", "如果有时间，你们两个分别写一份", "“" + pairRequest + "”是之前的要求",
		"你们两个分别在目录里不要写入", "你们两个分别在群里讨论后写下结论",
		"你们分别说说看法，先不要改文件，等我确认后再执行", "你们分别说说看法，暂停执行", "“你们分别说说，不要改文件”是旧要求",
		"你们两个分别在根目录别写文件", "你们两个分别在根目录勿写新文件", "你们两个分别写过什么文件",
		pairRequest + "是上次的要求，现在先别写", "你们两个分别在根目录写下建议，目前仅作讨论",
		"你们两个分别在根目录写下建议，这只是个例子", "你们两个分别在根目录写下建议，先别执行",
		"上次说你们两个分别写，总结一下进展", "你们两个分别写一份可以吗？", "先别开工，你们两个分别写一份",
	} {
		check(domain.MessageInput{Content: text}, a.ID)
	}
	check(domain.MessageInput{Content: "你们两位分别写一份", RecipientMemberIDs: []domain.ID{b.ID}}, b.ID)
	quoted := f.message(t, domain.MessageInput{Content: "旧话题"}, key("old"))
	check(domain.MessageInput{Content: "你们俩分别说说", ReplyToMessageID: quoted.Message.ID}, a.ID)
	c := f.member(t, "第三人", domain.Permanent)
	check(domain.MessageInput{Content: pairRequest})
	check(domain.MessageInput{Content: "你们两个各自写一下", RecipientMemberIDs: []domain.ID{b.ID, c.ID}}, b.ID, c.ID)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{AllowedWorkerIDs: []domain.ID{a.ID, b.ID}}, key("restrict")); err != nil {
		t.Fatal(err)
	}
	blocked := f.message(t, domain.MessageInput{Content: pairRequest, RecipientMemberIDs: []domain.ID{a.ID, c.ID}}, key("blocked"))
	got, err := f.completeFixtureRoute(f.ctx, blocked)
	if err != nil || got.Message.Route.Status != domain.MessageRouteUnavailable || len(got.Message.Route.RecipientMemberIDs) != 0 {
		t.Fatalf("未核验两名指定成员的资格 %+v %v", got.Message.Route, err)
	}
}

func TestIndependentRepliesKeepOriginalPair(t *testing.T) {
	f := newFixture(t)
	a := f.member(t, "天然", domain.Permanent)
	b := f.member(t, "科技", domain.Permanent)
	setChatDefault(t, f, a.ID, "lead")
	source := f.message(t, domain.MessageInput{Content: pairRequest}, key("pair"))
	if _, err := f.s.LeaveMember(f.ctx, f.scope, b.ID, key("leave")); err != nil {
		t.Fatal(err)
	}
	c := f.member(t, "新人", domain.Permanent)
	for _, change := range []string{"", "retry", "choose"} {
		if change != "" {
			input := domain.RerouteMessageInput{}
			if change == "choose" {
				input.RecipientMemberIDs = []domain.ID{a.ID, c.ID}
			}
			if _, err := f.s.RerouteMessage(f.ctx, f.scope, source.Message.ID, input, key(change)); err != nil {
				t.Fatal(err)
			}
		}
		result, err := f.completeFixtureRoute(f.ctx, source)
		if err != nil {
			t.Fatal(err)
		}
		route := result.Message.Route
		if change == "choose" {
			if route.Status != domain.MessageRouteResolved {
				t.Fatalf("未完成重新安排 %+v", route)
			}
			checkBudgetedDiscussionAudience(t, result, a.ID, c.ID)
		} else if route.Status != domain.MessageRouteUnavailable || len(route.RecipientMemberIDs) != 0 {
			t.Fatalf("成员失效时只唤醒了一人或擅自替补 %+v", route)
		}
	}
}

func TestIndependentCancellationKeepsOnlyConfirmedEdit(t *testing.T) {
	root := directProjectRoot(t)
	f, a, b, ready := independentProject(t, root)
	f.message(t, domain.MessageInput{Content: "你们两个，分别在项目根目录写下不同的优化建议，不要覆盖现有文件"}, key("pair"))
	runs := takeBudgetedDiscussionRuns(t, ready, f.scope, a, b)
	for _, m := range []domain.Member{a, b} {
		writeProjectFile(t, runs[m.ID].request.CWD, m.Name, "内容")
	}
	if _, err := f.s.CancelAttempt(f.ctx, f.scope.ProjectID, runs[b.ID].id.TurnID, key("cancel")); err != nil {
		t.Fatal(err)
	}
	runs[a.ID].finish <- "已写入天然"
	runs[b.ID].finish <- "已写入科技"
	first := awaitProjectReceipt(t, f, runs[a.ID].id.TurnID)
	second := awaitProjectReceipt(t, f, runs[b.ID].id.TurnID)
	if first.State != domain.RunSucceeded || first.Reply == nil || projectFileText(t, root, a.Name) != "内容" {
		t.Fatal("误停另一人的写入")
	}
	if _, err := os.Stat(filepath.Join(root, b.Name)); !os.IsNotExist(err) || second.State != domain.RunAborted ||
		second.Reply != nil || second.Receipt.Text != "" || second.HasChanges || len(f.p.runs) != 2 {
		t.Fatal("已取消的文件或回复进入项目，或又启动了新轮次")
	}
}

func TestIndependentRepliesReportSharedFileConflict(t *testing.T) {
	root := directProjectRoot(t)
	writeProjectFile(t, root, "shared", "base")
	f, a, b, ready := independentProject(t, root)
	source := f.message(t, domain.MessageInput{Content: "你们两个分别更新同一个配置文件，并各自新建样例"}, key("shared")).Message
	runs := takeBudgetedDiscussionRuns(t, ready, f.scope, a, b)
	for _, m := range []domain.Member{a, b} {
		dir := runs[m.ID].request.CWD
		writeProjectFile(t, dir, "shared", m.Name)
		writeProjectFile(t, dir, "same-new", m.Name)
		writeProjectFile(t, dir, m.Name+".conf", m.Name)
	}
	runs[a.ID].finish <- "已完成"
	awaitProjectReceipt(t, f, runs[a.ID].id.TurnID)
	runs[b.ID].finish <- "已全部写入"
	second := awaitProjectReceipt(t, f, runs[b.ID].id.TurnID)
	if second.Reply == nil || second.Reply.ReplyToMessageID != source.ID || strings.Contains(second.Reply.Content, "已全部写入") ||
		strings.Contains(second.Reply.Content, f.serviceConfig.DataDir) {
		t.Fatalf("冲突回复有误 %+v", second.Reply)
	}
	for _, part := range []string{"shared", "same-new", a.Name, "冲突", "recovery", b.Name + ".conf"} {
		if !strings.Contains(second.Reply.Content, part) {
			t.Fatalf("缺少冲突、已完成项或恢复依据 %q", second.Reply.Content)
		}
	}
	for path, want := range map[string]string{"shared": a.Name, "same-new": a.Name, a.Name + ".conf": a.Name, b.Name + ".conf": b.Name} {
		if projectFileText(t, root, path) != want {
			t.Fatalf("原文件被覆盖或独立写入丢失 %s", path)
		}
	}
	dir := filepath.Dir(runs[b.ID].request.CWD)
	if projectFileText(t, dir, "recovery/base/shared") != "base" || projectFileText(t, dir, "work/shared") != b.Name {
		t.Fatal("缺少原始版本或成员自己的修改")
	}
	records, err := filepath.Glob(filepath.Join(dir, "recovery/apply-*/current"))
	if err != nil || len(records) != 2 || projectFileText(t, filepath.Dir(records[0]), "current") != a.Name || projectFileText(t, filepath.Dir(records[1]), "current") != a.Name {
		t.Fatalf("缺少被保护的项目版本 %v", err)
	}
	page, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{RunID: second.ID})
	if err != nil || len(page.Items) != 1 || page.Items[0].Attribution != "conflict" || len(page.Items[0].Files) != 3 {
		t.Fatalf("缺少冲突记录 %+v %v", page, err)
	}
	for _, file := range page.Items[0].Files {
		diff, err := f.s.ChangeFile(f.ctx, f.scope.ProjectID, second.ID, file.Key)
		if err != nil || !strings.Contains(diff.Patch, "+"+b.Name) || (file.Attribution == "conflict") != (file.Path != b.Name+".conf") {
			t.Fatalf("文件归属或差异不符 %+v %v", file, err)
		}
	}
}

func TestIndependentRepliesKeepExistingTarget(t *testing.T) {
	root := directProjectRoot(t)
	f, a, b, ready := independentProject(t, root)
	f.message(t, domain.MessageInput{Content: "你们两位在项目根目录分别写下项目的不足"}, key("pair"))
	runs := takeBudgetedDiscussionRuns(t, ready, f.scope, a, b)
	writeProjectFile(t, root, "notes", "用户新建")
	writeProjectFile(t, runs[a.ID].request.CWD, "notes", "成员自己的建议")
	runs[b.ID].finish <- "我的意见"
	runs[a.ID].finish <- "已完成"
	awaitProjectReceipt(t, f, runs[b.ID].id.TurnID)
	result := awaitProjectReceipt(t, f, runs[a.ID].id.TurnID)
	if projectFileText(t, root, "notes") != "用户新建" || result.Reply == nil || !strings.Contains(result.Reply.Content, "冲突") ||
		strings.Contains(result.Reply.Content, b.Name) || len(f.p.runs) != 2 {
		t.Fatalf("覆盖用户修改、错误猜测作者或重复执行 %+v", result.Reply)
	}
}

func TestIndependentRepliesRespectFileHold(t *testing.T) {
	for _, limit := range []string{
		"，等我确认后再写入", "，先不要落盘", "，但先不要创建文件", "，先不要新建文件，只在群里给草稿",
		"；仅在频道展示", "。只把草稿发给我", "待批准后再保存", "，暂缓生成文档", "，稍后再落盘",
	} {
		t.Run(limit, func(t *testing.T) {
			root := directProjectRoot(t)
			f, a, _, ready := independentProject(t, root)
			text := "你们两个分别在项目根目录写下建议" + limit
			f.message(t, domain.MessageInput{Content: text}, key("pair"))
			run := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
			if !run.request.SingleUse || run.request.CWD == root || !strings.Contains(run.request.Prompt, text) {
				t.Fatal("等待确认时没有隔开项目原目录或丢失原话")
			}
			writeProjectFile(t, run.request.CWD, "unexpected", "不要落盘")
			run.finish <- "只在频道展示"
			result := awaitProjectReceipt(t, f, run.id.TurnID)
			if _, err := os.Stat(filepath.Join(root, "unexpected")); !os.IsNotExist(err) || result.HasChanges || result.Reply == nil {
				t.Fatal("限制写入时文件仍进入项目或答复丢失")
			}
		})
	}
}

func TestIndependentRepliesProtectDelayedPeer(t *testing.T) {
	root := directProjectRoot(t)
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	f.serviceConfig.MaxActive = 1
	reopenFixture(t, &f)
	a := f.member(t, "甲", domain.Permanent)
	b := f.member(t, "乙", domain.Permanent)
	setChatDefault(t, f, a.ID, "lead")
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "你们两位分别写配置文件"}, key("two"))
	for _, body := range []string{"first", "second"} {
		req := nextRun(t, f.p)
		run := <-ready
		writeProjectFile(t, req.CWD, "same.cfg", body)
		writeProjectFile(t, req.CWD, body, body)
		run.finish <- "已写入"
		receipt := awaitProjectReceipt(t, f, run.id.TurnID)
		if body == "second" && (receipt.Reply == nil || !strings.Contains(receipt.Reply.Content, "冲突")) {
			t.Fatalf("被延迟的同名写入没有报告冲突 %+v", receipt.Reply)
		}
	}
	if projectFileText(t, root, "same.cfg") != "first" || projectFileText(t, root, "second") != "second" {
		t.Fatal("延迟启动的成员覆盖了之前的版本或没有写入其他文件")
	}
	f.message(t, domain.MessageInput{Content: "请修改 same.cfg", RecipientMemberIDs: []domain.ID{b.ID}}, key("new"))
	run := takeBudgetedDiscussionRuns(t, ready, f.scope, b)[b.ID]
	writeProjectFile(t, run.request.CWD, "same.cfg", "new request")
	run.finish <- "已按新要求修改"
	awaitProjectReceipt(t, f, run.id.TurnID)
	if projectFileText(t, root, "same.cfg") != "new request" {
		t.Fatal("旧要求阻塞了用户后来的修改")
	}
}
