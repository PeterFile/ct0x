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
		want          []string
		omit          []string
	}{
		{"暂缓写入", hold, true, true, []string{"Do not modify files or assign work this turn", "Do not enter the original directory"}, []string{"small edits directly", "Git", "append the user's original message", "Assign substantial", "writes back each file"}},
		{"无目录暂缓", hold, false, false, []string{"Do not modify files or assign work this turn"}, []string{"small edits directly", "Git", "append the user's original message", "Assign substantial"}},
		{"长文末尾暂缓", strings.Repeat("x", 16<<10) + "。先不要落盘", false, false, []string{"Do not modify files or assign work this turn"}, []string{"Assign substantial"}},
		{"背景要求", "上次说要开发插件，先修改导出", false, false, []string{"Do not modify files or assign work this turn"}, []string{"Assign substantial"}},
		{"引用旧要求", "请把“暂不开工”‘暂停’「不要修改文件」『私下讨论』\"暂不动文件\"'先别执行'`不要落盘`写进文案", true, false, []string{"small edits directly"}, []string{"Do not modify files"}},
		{"原目录小活", "把标题改短一点", true, false, []string{"small edits directly in the current project", "Preserve drafts", "append the user's original message", "Assign substantial", "relevant files in the original directory"}, []string{"Do not modify files", "separate worktree"}},
		{"独立副本", "把标题改短一点", true, true, []string{"Do not enter the original directory", "writes back each file"}, []string{"small edits directly in the current project", "Git", "Do not modify files"}},
		{"指定提交", "请提交当前改动", true, true, []string{"separate worktree", "only the requested changes", "Preserve drafts"}, []string{"Do not enter the original directory", "Do not modify files"}},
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
			instructions := readTurn(t, req).Instructions
			for _, fragment := range tc.want {
				if !strings.Contains(instructions, fragment) {
					t.Errorf("缺少本轮工作位置说明 %q", fragment)
				}
			}
			for _, fragment := range tc.omit {
				if strings.Contains(instructions, fragment) {
					t.Errorf("收到不适用的文件指引 %q", fragment)
				}
			}
		})
	}
}
