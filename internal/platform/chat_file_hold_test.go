package platform_test

import (
	"errors"
	"strings"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestChatFileHoldGovernsTaskAdmission(t *testing.T) {
	for _, tc := range []struct {
		text string
		hold bool
	}{
		{"先讨论方案，不要修改文件", true},
		{"先暂停一下", true},
		{"看看配置怎么改，暂不动文件", true},
		{"先核对目录，请勿修改任何项目文件", true},
		{"看看有没有风险，暂时不要对文件做修改", true},
		{"检查测试脚本，先不要落盘", true},
		{"准备两个样例，但先不要创建文件", true},
		{"改一下配置，先不要新建文件，只在群里给草稿", true},
		{"整理发布说明；仅在频道展示", true},
		{"设计一个新接口。只把草稿发给我", true},
		{"写一个新脚本待批准后再保存", true},
		{"先做分析，暂缓生成文档", true},
		{"列出变更，稍后再落盘", true},
		{"等我确认后再执行", true},
		{"更新配置要等我确认以后再动手", true},
		{"先展示改动，等我确认", true},
		{"改一下配置，等我确认后再写入", true},
		{"等我批准后再改 settings.json", true},
		{"等我同意之后再修改代码", true},
		{"请新建配置，不要覆盖现有文件", false},
		{"不要修改已有文件，请另外新建一个脚本", false},
		{"请修改配置，不要修改文件名", false},
		{"请把“不要修改文件”写入使用说明", false},
		{"上次说，暂不动文件，现在开始修改代码", false},
		{"之前说过，先不要改文件。现在请修改配置", false},
		{"等我确认后再写入是上次的要求，现在请新建脚本", false},
		{"如果目录不可用，先不要落盘。现在请新建配置", false},
		{"假如我要求等我确认后再执行，流程会怎样？现在请新建配置", false},
		{"不用等我确认，直接执行", false},
		{"不用等我确认后再写入，直接保存", false},
		{"配置由你确认后再写入", false},
		{"我已确认方案，现在开始执行", false},
	} {
		t.Run(tc.text, func(t *testing.T) {
			f := newFixture(t)
			member := f.member(t, "接话人", domain.Permanent)
			setChatDefault(t, f, member.ID, "default")
			sent := f.routedMessage(t, domain.MessageInput{Content: tc.text}, key("request"), fixtureRouteSpec{})
			run := startOfflineTask(t, f, "")
			if !strings.Contains(run.request.Prompt, tc.text) {
				t.Fatal("接话人没有收到用户原话")
			}
			got, err := policyMCP[domain.MessageResult](t, libraryAPI(t, f), run.request.MCPToken, domain.ToolCreateTask, domain.ToolCreateTaskInput{
				ToolWrite: domain.ToolWrite{IdempotencyKey: "create"}, SourceMessageID: sent.Message.ID, Title: "处理文件",
			})
			if !tc.hold {
				if err != nil || got.Task == nil {
					t.Fatalf("本轮明确授权的工作被拦截，得到 %v", err)
				}
				return
			}
			if !errors.Is(err, domain.Forbidden) {
				t.Errorf("用户要求暂缓，create_task 应被拒绝，得到 %v", err)
			}
			tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(tasks.Items) != 0 {
				t.Fatalf("暂缓期间产生了 %d 项任务，错误 %v", len(tasks.Items), err)
			}
		})
	}
}

func TestFileHoldRequiresCurrentStartAfterDiscussion(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "维护者", domain.Permanent)
	spec := fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: "更新导出脚本", SpeakerNames: []string{member.Name}}
	var in domain.MessageInput
	for _, text := range []string{"更新导出脚本，等我确认后再保存", "再看看日期格式"} {
		in.Content = text
		got := f.routedMessage(t, in, key(text), spec)
		if got.Task != nil || got.Decision != nil || len(got.Deliveries) != 1 {
			t.Fatalf("等待确认时不应按路由建议开工 %q", text)
		}
		in.ReplyToMessageID = got.Message.ID
	}
	in.Content = "现在开始执行"
	got := f.routedMessage(t, in, key("start"), spec)
	if got.Task == nil || got.Task.AssigneeMemberID != member.ID || got.Decision != nil {
		t.Fatal("用户明确开工后未能派工")
	}
}

func TestChatFileInstructionsMatchWorkLocation(t *testing.T) {
	const hold = "看看配置怎么改，暂不动文件"
	for _, tc := range []struct {
		name, request string
		root, peer    bool
		view          string
		hold, git     bool
	}{
		{"暂缓写入", hold, true, true, "review", true, false},
		{"无目录暂缓", hold, false, false, "", true, false},
		{"长文末尾暂缓", strings.Repeat("x", 16<<10) + "。先不要落盘", false, false, "", true, false},
		{"背景要求", "上次说要开发插件，先修改导出", false, false, "", true, false},
		{"引用旧要求", "请把“暂不开工”‘暂停’「不要修改文件」『私下讨论』\"暂不动文件\"'先别执行'`不要落盘`写进文案", true, false, "direct", false, false},
		{"原目录小活", "把标题改短一点", true, false, "direct", false, false},
		{"独立副本", "把标题改短一点", true, true, "copy", false, false},
		{"指定提交", "请提交当前改动", true, true, "direct", false, true},
		{"原始远端命令", "git push --force", true, true, "direct", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := ""
			if tc.root {
				root = directProjectRoot(t)
			}
			f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
			lead := f.member(t, "接话人", domain.Permanent)
			if tc.peer {
				f.member(t, "同事", domain.Permanent)
			}
			setChatDefault(t, f, lead.ID, "default")
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			source := f.message(t, domain.MessageInput{Content: tc.request}, key("request")).Message
			req := nextRun(t, f.p)
			waitForContextRun(t, f, f.scope, lead.ID, source.ID)
			turn := readTurn(t, req)
			if !turn.Coordination || turn.ReplyOnly != tc.hold || turn.View != tc.view ||
				req.SingleUse != (tc.view == "copy" || tc.view == "review") {
				t.Errorf("本轮工作限制不符，位置 %q 暂缓 %v 仅用一次 %v", turn.View, turn.ReplyOnly, req.SingleUse)
			}
			for _, rule := range []string{"reply_only is true, do not modify files or assign work", "coordination is true and reply_only is false", "append the user's original message", "Assign substantial"} {
				if !strings.Contains(req.SystemPrompt, rule) {
					t.Errorf("缺少与开关对应的任务规则 %q", rule)
				}
			}
			for _, rule := range []string{"view=direct, handle small edits directly in the current project", "Preserve drafts", "relevant files in the original directory", "Do not enter the original directory", "view=review, do not edit", "view=copy, edit only this copy", "writes back each file"} {
				if strings.Contains(req.SystemPrompt, rule) != tc.root {
					t.Errorf("工作目录与项目说明不符 %q", rule)
				}
			}
			if strings.Contains(req.SystemPrompt+turn.Instructions, "pull requests") || strings.Contains(req.SystemPrompt+turn.Instructions, "The workspace handles") {
				t.Error("普通对话或本地提交不应带有远端发布指引")
			}
			for _, rule := range []string{"separate worktree", "only the requested changes", "Git", "Do not write to remote repositories"} {
				if strings.Contains(req.SystemPrompt+turn.Instructions, rule) != tc.git {
					t.Errorf("提交要求与 Git 指引不符 %q", rule)
				}
			}
		})
	}
}
