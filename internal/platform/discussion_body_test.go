package platform_test

import (
	"errors"
	"strings"
	"testing"

	"agentworkspace/internal/coordination"
	"agentworkspace/internal/domain"
)

func TestPeerDiscussionCoordinationCannotInvite(t *testing.T) {
	f := newFixture(t)
	lead := f.member(t, "发起人", domain.Permanent)
	peer := f.member(t, "评审", domain.Permanent)
	setChatDefault(t, f, lead.ID, "choose")
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	source := f.message(t, domain.MessageInput{Content: "一起讨论一下写入策略"}, key("topic")).Message
	first := takeBudgetedDiscussionRuns(t, ready, f.scope, lead)[lead.ID]
	const status = "我先梳理一版，你看看有没有遗漏。"
	if _, err := budgetedDiscussionPost(f, first.id, "status", status, peer.ID); !errors.Is(err, domain.Invalid) {
		t.Fatalf("纯协调内容发出了邀请，错误为 %v", err)
	}
	if _, err := budgetedDiscussionPost(f, first.id, "unfinished", "发送前的说明。<opinion>"+status, peer.ID); !errors.Is(err, domain.Invalid) {
		t.Fatalf("标签未闭合时纯协调内容发出了邀请，错误为 %v", err)
	}
	const point = "提交后断网可能重复写入。你看看有没有遗漏去重键？"
	opening := mustBudgetedDiscussionPost(t, f, first, "point", "我先检查文件，"+point, peer.ID)
	if opening.Message.Content != point || opening.Message.ReplyToMessageID != source.ID {
		t.Fatalf("观点、具体问题或原话引用有误 %+v", opening.Message)
	}
	first.finish <- status
	next := takeBudgetedDiscussionRuns(t, ready, f.scope, peer)[peer.ID]
	if !strings.Contains(next.request.Prompt, point) || strings.Contains(next.request.Prompt, "梳理一版") {
		t.Fatal("受邀者应只收到公开观点和问题")
	}
	bus := f.s.Events().(*coordination.Events)
	bus.PublishLiveActivity(f.scope, next.id.TurnID, peer.ID, domain.ProviderActivity{Phase: domain.LiveResponding, Text: status})
	for _, frame := range bus.LiveActivityFrames(f.scope, nil) {
		if frame.TurnID == next.id.TurnID && frame.Text != "" {
			t.Fatalf("协调内容进入正文流 %q", frame.Text)
		}
	}
	if _, err := budgetedDiscussionPost(f, next.id, "return", "我先查阅资料，请大家再看看是否有疏漏。", lead.ID); !errors.Is(err, domain.Invalid) {
		t.Fatalf("纯协调内容触发了接力，错误为 %v", err)
	}
	next.finish <- status
	awaitBudgetedDiscussionLedger(t, f, opening.Message, 1)
	run, err := f.s.AgentRun(f.ctx, next.id.TurnID)
	if err != nil || run.Reply != nil || run.ReplyMessageID != "" || len(run.Messages) != 0 || run.Receipt == nil || run.Receipt.Text != "" {
		t.Fatalf("纯协调内容出现在讨论答复中 %+v %v", run.Reply, err)
	}
	history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil || len(history.Items) != 2 || history.Items[0].ID != opening.Message.ID {
		t.Fatalf("应仅有原话和一条观点 %+v %v", history, err)
	}
	matches, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{Text: "梳理一版"})
	if err != nil || len(matches.Items) != 0 {
		t.Fatalf("搜索命中协调内容 %+v %v", matches, err)
	}
	inbox, err := f.s.InboxMessages(f.ctx, f.scope, "", false, domain.PageQuery{})
	if err != nil || len(inbox.Items) != 1 {
		t.Fatalf("应仅有一条未读观点 %+v %v", inbox, err)
	}
}

func TestPeerDiscussionSeparatesCoordinationFromOpinions(t *testing.T) {
	f := newFixture(t)
	a := f.member(t, "开发", domain.Permanent)
	setChatDefault(t, f, a.ID, "choose")
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, body, want string }{
		{"no point", "我先查看仓库，麻烦你帮忙看看还有没有遗漏。等队友回复后再说。", ""},
		{"no question", "我先检查一下。麻烦各位再补充一下！！", ""},
		{"linked followup", "等同事补充后，我再汇总。", ""},
		{"conditional", "我先梳理一下，大家如果有遗漏请补充。", ""},
		{"empty tag", "请补充。<opinion></opinion>已邀请队友。", ""},
		{"unclosed tag", "发送前的说明。<opinion>我先查看代码，建议保留原文件，等评审补充后再说。", "建议保留原文件。"},
		{"unclosed coordination", "发送前的说明。<opinion>我先查看文件，请大家再补充一下。", ""},
		{"repeated open", "<opinion>发送前的说明。<opinion>建议保留原文件。", "建议保留原文件。"},
		{"repeated empty", "<opinion>发送前的说明。<opinion></opinion>", ""},
		{"unclosed quote", "<opinion>请保留引用。\n> <opinion>样例</opinion>\n实际是文本。", "请保留引用。\n> <opinion>样例</opinion>\n实际是文本。"},
		{"unclosed code", "<opinion>示例中的 `</opinion>` 是文本，保留原文。", "示例中的 `</opinion>` 是文本，保留原文。"},
		{"mixed", "我先查看文件，提交失败时，先检查事务是否已回滚，我还在等待队友回复。", "提交失败时，先检查事务是否已回滚。"},
		{"technical question", "我先阅读代码，你看看有没有遗漏失败重试的路径？", "你看看有没有遗漏失败重试的路径？"},
		{"technical context", "用户要求我们分析的参数是 `req.id`，它只能由服务端生成。", "用户要求我们分析的参数是 `req.id`，它只能由服务端生成。"},
		{"technical wait", "待服务端回复后再重试会增加延迟吗？", "待服务端回复后再重试会增加延迟吗？"},
		{"code", "我先查看文件，`write(k, v)` 需要幂等键，等评审补充后再说。", "`write(k, v)` 需要幂等键。"},
		{"quoted process", "日志显示“我先查看仓库，正在等待队友回复。”，需要换成具体错误。", "日志显示“我先查看仓库，正在等待队友回复。”，需要换成具体错误。"},
		{"fence", "我先查看仓库。\n```text\n我先查看文件。<opinion>示例</opinion>\n```", "```text\n我先查看文件。<opinion>示例</opinion>\n```"},
		{"tagged quote", "<opinion>建议改掉这行提示。\n> 我正在等待回复。</opinion>", "建议改掉这行提示。\n> 我正在等待回复。"},
		{"quote before status", "<opinion>建议修改文案。\n> 我正在等待回复。</opinion>已通知成员。", "建议修改文案。\n> 我正在等待回复。"},
		{"quoted start example", "<opinion>正文：\n> 请使用 `<opinion>` 标记。</opinion>内部交流不要公开。", "正文：\n> 请使用 `<opinion>` 标记。"},
		{"quoted end example", "<opinion>正文：\n> 请使用 `</opinion>` 标记。\n补充意见。", "正文：\n> 请使用 `</opinion>` 标记。\n补充意见。"},
		{"quoted pair", "<opinion>正文：\n> <opinion>样例</opinion></opinion>隐藏内容。", "正文：\n> <opinion>样例</opinion>"},
		{"contraction after answer", "<opinion>Don't merge.</opinion>I'll send the private notes later.", "Don't merge."},
		{"contraction before answer", "We've agreed. <opinion>请保留 Alice's patch。</opinion>不发布。", "请保留 Alice's patch。"},
		{"contraction before quote", "<opinion>It's safe to quote '</opinion>' here.</opinion>内部记录。", "It's safe to quote '</opinion>' here."},
		{"contraction and code", "We've checked `'a'`. <opinion>Don't strip `'</opinion>'`.</opinion>I'll follow up.", "Don't strip `'</opinion>'`."},
		{"contraction inside quote", "<opinion>示例 'Don't use </opinion> here' 仍是正文。</opinion>内部记录。", "示例 'Don't use </opinion> here' 仍是正文。"},
		{"contraction inside Chinese quote", "<opinion>保留‘Don’t write </opinion> here’和“引文”。</opinion>内部记录。", "保留‘Don’t write </opinion> here’和“引文”。"},
		{"contraction unclosed", "We've checked. <opinion>我先查看代码，I'd've kept it.", "I'd've kept it."},
		{"contraction coordination", "我已通知 O'Neil。", ""},
		{"plural possessive", "<opinion>Review the users' changes.</opinion>Keep the reviewers' notes private.", "Review the users' changes."},
		{"plural surname", "<opinion>Check the O'Neils' notes.</opinion>Hide the reviewers' notes.", "Check the O'Neils' notes."},
		{"plural inside quote", "<opinion>Keep 'see </opinion> examples' here.</opinion>Check the users' notes.", "Keep 'see </opinion> examples' here."},
		{"plural next to quote", "<opinion>Check users' tags and quote '</opinion>' here.</opinion>Hidden.", "Check users' tags and quote '</opinion>' here."},
		{"plural coordination", "我已通知 Users' Group。", ""},
		{"identifier version", "<opinion>Review API v2's changes.</opinion>Keep v3's diff private.", "Review API v2's changes."},
		{"identifier product", "Check S3's docs. <opinion>Review GPT-5's output.</opinion>Private.", "Review GPT-5's output."},
		{"identifier underscore", "<opinion>Check field_'s value.</opinion>Hide row_'s value.", "Check field_'s value."},
		{"identifier quote", "<opinion>保留‘S3’s </opinion> 示例’和 'v2's </opinion> example'。</opinion>不发布。", "保留‘S3’s </opinion> 示例’和 'v2's </opinion> example'。"},
		{"protocol", "已阅读 `docs`。<opinion>你看看有没有遗漏？\n\n`a,b:c` 是合法键。</opinion>等补充。", "你看看有没有遗漏？\n\n`a,b:c` 是合法键。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := f.message(t, domain.MessageInput{Content: "请讨论一下异常恢复"}, key(tc.name)).Message
			nextRun(t, f.p)
			first := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
			first.finish <- tc.body
			run := awaitProjectReceipt(t, f, first.id.TurnID)
			if run.Scope != f.scope || run.MemberID != a.ID || run.Trigger == nil || run.Trigger.ID != source.ID || run.State != domain.RunSucceeded {
				t.Fatal("讨论回执未对应当前成员和本轮消息，或执行未成功")
			}
			if tc.want == "" {
				if run.Reply != nil || run.ReplyMessageID != "" {
					t.Fatalf("无观点仍然发言 %+v", run.Reply)
				}
				return
			}
			if run.Reply == nil || run.Reply.Content != tc.want || run.Reply.ReplyToMessageID != source.ID {
				t.Fatalf("期望 %q，实际 %+v", tc.want, run.Reply)
			}
		})
	}
}
