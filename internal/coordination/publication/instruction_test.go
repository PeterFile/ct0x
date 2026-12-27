package publication

import (
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestPromptPublicationInstructions(t *testing.T) {
	for _, tc := range []struct {
		text string
		want domain.PublicationAction
		repo string
	}{
		{"请推送。", domain.PublicationPush, ""},
		{"把本次改动推送到远端。", domain.PublicationPush, ""},
		{"请直接建 PR。", domain.PublicationCreate, ""},
		{"现在请提个 PR", domain.PublicationCreate, ""},
		{"推送并创建 PR。", domain.PublicationCreate, ""},
		{"修复按钮溢出，然后推送并创建 PR。", domain.PublicationCreate, ""},
		{"请修复 API 和 Web 的字段映射，完成后提 PR。", domain.PublicationCreate, ""},
		{"更新接口后推送，不要合并。", domain.PublicationPush, ""},
		{"Please push these changes.", domain.PublicationPush, ""},
		{"Fix the build and open a PR.", domain.PublicationCreate, ""},
		{"Push and create a pull request.", domain.PublicationCreate, ""},
		{"只推送「网页端」的修改。", domain.PublicationPush, "网页端"},
		{"请给两个仓库都建 PR。", domain.PublicationCreate, ""},
		{"先别推送，也不要创建 PR。", "", ""},
		{"不要推送，请只检查能不能创建 PR。", "", ""},
		{"如果测试通过再推送。", "", ""},
		{"等我确认后再推送和建 PR。", "", ""},
		{"有人建议我说“请推送并创建 PR”。你怎么看？", "", ""},
		{"写文档，示例使用 `git push` 和 `gh pr create`。", "", ""},
		{"如何把改动推送到远端？", "", ""},
		{"创建 PR 的按钮无法点击，修一下。", "", ""},
		{"修复推送通知，更新创建 PR 的文案。", "", ""},
		{"已推送，请检查 CI。", "", ""},
		{"我会自己建 PR。", "", ""},
		{"https://example.invalid/push", "", ""},
		{"> 请推送并建 PR", "", ""},
		{"[请推送](https://example.invalid/file)", "", ""},
		{"Don't push or open a pull request.", "", ""},
		{"Explain how to push and open a PR.", "", ""},
		{"Implement the push button.", "", ""},
		{"请直接合并 PR。", "", ""},
		{"请强推 master。", "", ""},
		{"修复客户端校验后推送并开一个 PR", domain.PublicationCreate, ""},
		{"修复服务端和客户端，完成后分别建 PR", domain.PublicationCreate, ""},
		{"修复 API 后把改动推到远端", domain.PublicationPush, ""},
		{"请帮我推送到 origin", domain.PublicationPush, ""},
		{"完成后请提交并推送改动", domain.PublicationPush, ""},
		{"帮我提交一个 Pull Request。", domain.PublicationCreate, ""},
		{"建 PR，但不要合并。", domain.PublicationCreate, ""},
		{"推送，但不要建 PR", domain.PublicationPush, ""},
		{"不要推送或建 PR", "", ""},
		{"老版本会擅自推送并建 PR", "", ""},
		{"修正错误提示“修改后请推送”。", "", ""},
		{"暂时不要提交，等你汇报后再提 PR", "", ""},
		{"你觉得是推送还是建 PR？", "", ""},
		{"创建 PR 的按钮、推送按钮都不能点击", "", ""},
		{"先跑测试，通过之后再建 PR", "", ""},
		{"我说过不要自动推送！", "", ""},
		{"帮我写一个脚本推送", "", ""},
		{"仅把网页端的修改推送到远端。", domain.PublicationPush, "网页端"},
		{"给不存在的仓库建 PR", domain.PublicationCreate, "不存在的"},
		{"帮我整理这句话：请建 PR。", "", ""},
		{"How do I push these changes?", "", ""},
		{"Change the docs to say 'push and open a PR'", "", ""},
		{"Do not merge. Please open a pull request.", domain.PublicationCreate, ""},
		{"Please push the changes and open a PR", domain.PublicationCreate, ""},
		{"Fix API, then push.", domain.PublicationPush, ""},
		{"修复第一行报错，完成后推送", domain.PublicationPush, ""},
		{"Add the line chart, then push.", domain.PublicationPush, ""},
		{"Open a PR for this task.", domain.PublicationCreate, ""},
		{"If the checks pass, open a PR.", "", ""},
		{"don't merge, push and open a PR", domain.PublicationCreate, ""},
		{"Add a test for git push.", "", ""},
		{"Can we create a PR?", "", ""},
		{"请推送到 master", "", ""},
		{"push --force", "", ""},
		{"请推送并建 PR，等我确认后再执行。", "", ""},
		{"把生成的示例放进去，然后请推送。", "", ""},
		{"打开 PR 列表", "", ""},
		{"请推送到 feature", "", ""},
		{"请推送或提 PR", "", ""},
		{"请推送，不要推送", "", ""},
		{"修复后推送并建 PR", domain.PublicationCreate, ""},
		{"@成员 立即推送", domain.PublicationPush, ""},
		{"提交并推送", domain.PublicationPush, ""},
		{"仅建 PR", domain.PublicationCreate, ""},
		{"请推送「另一个仓库」的修改", domain.PublicationPush, "另一个仓库"},
		{"创建 PR 失败了", "", ""},
		{"push notifications", "", ""},
		{"check whether the changes were pushed", "", ""},
		{"Please open a PR, but do not push.", "", ""},
		{"Write a script to push the changes", "", ""},
		{"Fix the build and push only if checks pass", "", ""},
		{"Fix the text: push and open a PR", "", ""},
		{"Fix the guide to say 'push and open a PR'", "", ""},
		{"请写一份文档，在里面写上请推送", "", ""},
		{"He said, push and open a PR", "", ""},
		{"修改按钮文案“推送”。", "", ""},
		{"请直接强制推送到 main", "", ""},
		{"先别推送，等我再说", "", ""},
		{"取消自动发布", "", ""},
		{"请把本次修改推送到远端", domain.PublicationPush, ""},
		{"请修复页面滚动问题。完成后请推送并创建 PR。", domain.PublicationCreate, ""},
		{"做好后请直接提 PR。", domain.PublicationCreate, ""},
		{"把这次改动发到远端，建一个 PR。", domain.PublicationCreate, ""},
		{"提交本次修改并推送", domain.PublicationPush, ""},
		{"请把当前代码推送到远程仓库。", domain.PublicationPush, ""},
		{"请推送这些改动并发起一个 PR。", domain.PublicationCreate, ""},
		{"修复页面并建 PR，不要合并。", domain.PublicationCreate, ""},
		{"请推到远端。", domain.PublicationPush, ""},
		{"针对这次修改开 PR。", domain.PublicationCreate, ""},
		{"完成后分别推送并创建 PR", domain.PublicationCreate, ""},
		{"请在两个仓库都提 PR。", domain.PublicationCreate, ""},
		{"请给「网页端」建 PR。", domain.PublicationCreate, "网页端"},
		{"完成后请推送到 GitHub。", domain.PublicationPush, ""},
		{"别建 PR，先推送。", domain.PublicationPush, ""},
		{"请先推送，别合并。", domain.PublicationPush, ""},
		{"修复 CI 然后推送。", domain.PublicationPush, ""},
		{"Push to origin and open a PR.", domain.PublicationCreate, ""},
		{"Please push my changes.", domain.PublicationPush, ""},
		{"Please open a PR for these changes.", domain.PublicationCreate, ""},
		{"Fix the tests, then push the changes.", domain.PublicationPush, ""},
		{"Implement the fix and send a PR.", domain.PublicationCreate, ""},
		{"Update both services, push, and open a PR.", domain.PublicationCreate, ""},
		{"请把这句话翻译成英语，推送并创建 PR。", "", ""},
		{"请把下面两行作为文案。请推送。", "", ""},
		{"不要上传代码。创建 PR。", "", ""},
		{"稍后听我指令。请推送。", "", ""},
		{"前面有人说过，帮我推送。", "", ""},
		{"任务说明中写着，请提 PR。", "", ""},
		{"修复发布流程，完成后不要推送。", "", ""},
		{"请修复推送通知和建 PR 入口。", "", ""},
		{"修正以下输出样例，推送并建 PR。", "", ""},
		{"先本地验证。等我说可以才能推送。", "", ""},
		{"改动先留在本地。推送并创建 PR。", "", ""},
		{"修复错误后再决定要不要建 PR。", "", ""},
		{"只想知道能否推送或提 PR", "", ""},
		{"帮我写一条 Git 操作教程。推送。", "", ""},
		{"创建 PR，也许过一段时间。", "", ""},
		{"修改错误信息，推送。", domain.PublicationPush, ""},
		{"Example. Push and open a PR.", "", ""},
		{"Do nothing remotely. Push these changes.", "", ""},
		{"Translate into Chinese. Please open a PR.", "", ""},
		{"Wait for my approval before pushing. Open a PR.", "", ""},
		{"Write a test for our documentation. Please push.", domain.PublicationPush, ""},
		{"Fix this locally only. Open a PR.", "", ""},
		{"No remote writes allowed. Push.", "", ""},
		{"Explain the following. Push.", "", ""},
		{"不要建 PR，也不要上传任何代码", "", ""},
		{"请不要在用户提到推送时自动建 PR。", "", ""},
	} {
		for _, got := range []Instruction{Message(domain.Scope{}, domain.MessageInput{Content: tc.text}), Task(domain.TaskInput{Title: tc.text}), Task(domain.TaskInput{Title: "更新业务", Requirement: tc.text})} {
			if got.Action != tc.want || got.Repository != tc.repo {
				t.Errorf("%s: got %+v, want %s %s", tc.text, got, tc.want, tc.repo)
			}
		}
	}
}

func TestPromptPublicationAttachmentBoundary(t *testing.T) {
	scope := domain.Scope{ProjectID: "p", ChannelID: "c"}
	attachment := "[请推送并建 PR](" + domain.AttachmentURL(scope, "file") + ")"
	for _, tc := range []struct {
		text string
		want domain.PublicationAction
	}{
		{attachment, ""},
		{"请推送\n\n" + attachment, domain.PublicationPush},
		{"请检查附件\n\n" + attachment, ""},
		{"请推送\n" + attachment, ""},
		{"请推送\n\n" + attachment + "\n不要推送", ""},
	} {
		got := Message(scope, domain.MessageInput{Content: tc.text, AttachmentIDs: []domain.ID{"file"}})
		if got.Action != tc.want {
			t.Errorf("%q: got %+v", tc.text, got)
		}
	}
}

func TestPublicationRequiresUnconditionalUserText(t *testing.T) {
	for _, text := range []string{
		"@小王，不要 推送", "@小王，千万别\n创建 PR", "@小王，如果测试通过 建 PR", "@小王，原文是： 请推送并创建 PR",
		"@alice,example: push and create a PR", "@小王不要 推送", "@小王，先别 提 PR", "Fix this,if tests pass, push",
		"修改标题为\n推送", "Change the heading to\nPush", "修改按钮名称为，提交并推送", "Change the label to read\nOpen a PR",
		"修复后需经我审核后推送", "修改后，等评审结束再推送", "完成内部审查后推送", "修复代码并且确认无误后创建 PR",
		"Fix tests after approval and open a PR", "Fix this with my approval and open a PR",
	} {
		for _, got := range []Instruction{Message(domain.Scope{}, domain.MessageInput{Content: text}), Task(domain.TaskInput{Title: text}), Input(domain.WorkInput{Content: text})} {
			if got.Action != "" {
				t.Errorf("unexpected authorization for %q: %+v", text, got)
			}
		}
	}
	for _, test := range [][2]string{
		{"推送", "这是按钮的名字，请改成发送"}, {"推送", "修改这个按钮上的文字"}, {"请解释下列文字", "建 PR"},
		{"请校对下一行文字", "请推送"}, {"Proofread the following sentence", "Push and open a PR"},
		{"请推送", "仅在 CI 全绿时执行"}, {"Please push", "Only with my approval"}, {"请推送", "先不执行"},
		{"推送", "取消刚才的请求"}, {"修改标题为", "推送"}, {"Change the heading to", "Push"},
	} {
		for _, got := range []Instruction{Task(domain.TaskInput{Title: test[0], Description: test[1]}), Task(domain.TaskInput{Title: test[0], Requirement: test[1]}), Input(domain.WorkInput{Content: test[0], Constraint: test[1]})} {
			if got.Action != "" {
				t.Errorf("unexpected authorization for %q: %+v", test, got)
			}
		}
	}
	for _, got := range []Instruction{Message(domain.Scope{}, domain.MessageInput{Content: "@小王 请推送"}), Task(domain.TaskInput{Title: "修复登录", Description: "完成后推送"}), Input(domain.WorkInput{Content: "改用大写", Constraint: "推送"})} {
		if got.Action != domain.PublicationPush {
			t.Errorf("missed an explicit request: %+v", got)
		}
	}
}

func TestPublicationRevocationOutlivesDiscussion(t *testing.T) {
	for _, text := range []string{
		"先别推送。", "别推送，先告诉我改了什么。", "不要推送，先讨论一下。", "不要推送，先解释目前的实现。",
		"请停止推送。你改了哪些文件？", "Do not push. Explain your changes.", "Do not push. Can you describe the changes?",
		"不要创建 PR，先在本地验证。", "我改变主意了，先别推送。", "我改变主意了，取消创建 PR。", "撤销之前的发布请求。",
		"@小王，不要 推送。", "@alice, do not push. Explain why.",
		"修复后不要推送。", "Fix the build and do not push.", "@小王，千万别\n创建 PR", "Please do not\npush",
	} {
		got := Message(domain.Scope{}, domain.MessageInput{Content: text})
		if got.Action != "" || !got.Revoke {
			t.Errorf("missed cancellation %q: %+v", text, got)
		}
	}
	for _, text := range []string{"他说“不要推送”", "引用：不要推送", "请翻译“不要推送”", "He said, do not push.", "他说不要推送", "请校对下一行文字\n不要推送", "不要合并 PR"} {
		got := Message(domain.Scope{}, domain.MessageInput{Content: text})
		if got.Action != "" || got.Revoke {
			t.Errorf("material issued a command %q: %+v", text, got)
		}
	}
}

func TestPublicationRepositoryScope(t *testing.T) {
	for _, tc := range []struct {
		title, requirement, name string
		count                    int
		action                   domain.PublicationAction
	}{
		{"修复两个仓库的接口", "完成后分别推送并创建 PR", "", 2, domain.PublicationCreate},
		{"修复「web」的接口", "请推送", "web", 0, domain.PublicationPush},
		{"修复 web 仓库后请建 PR", "", "web", 0, domain.PublicationCreate},
		{"Fix the web repository and open a PR.", "", "web", 0, domain.PublicationCreate},
		{"请只推送 web 仓库的修改", "", "web", 0, domain.PublicationPush},
		{"给 web 仓库创建 PR", "", "web", 0, domain.PublicationCreate},
		{"请修复 web 仓的返回值。完成后请推送。", "", "web", 0, domain.PublicationPush},
		{"Fix only web, then push.", "", "web", 0, domain.PublicationPush},
		{"Fix the web repository, then push.", "", "web", 0, domain.PublicationPush},
		{"Fix just the web repo, then push.", "", "web", 0, domain.PublicationPush},
		{"Please push just the web changes.", "", "web", 0, domain.PublicationPush},
		{"只给 web 提 PR。", "", "web", 0, domain.PublicationCreate},
		{"请只推送 web。", "", "web", 0, domain.PublicationPush},
		{"只推 web 仓的修改。", "", "web", 0, domain.PublicationPush},
		{"请修复 web 仓的返回值", "只给 api 提 PR", "", 0, ""},
		{"Fix only web, then push just the api changes.", "", "", 0, ""},
		{"Fix web only if tests pass, then push.", "", "", 0, ""},
		{"请只推送 web 或 api。", "", "", 0, ""},
		{"只推 web 仓的修改，先不要推送。", "", "", 0, ""},
		{"推送并", "", "", 0, ""},
		{"推送然后", "", "", 0, ""},
		{"修复「web」的接口", "给「api」建 PR", "", 0, ""},
		{"修复「web」的接口", "给全部仓库建 PR", "", 0, ""},
		{"修复「web」和「api」", "请推送", "", 0, ""},
		{"修改了未知仓库和 web 仓库", "请推送", "", 0, ""},
	} {
		got := Task(domain.TaskInput{Title: tc.title, Requirement: tc.requirement})
		if got.Action != tc.action || got.Repository != tc.name || got.RepositoryCount != tc.count {
			t.Errorf("%s %s: %+v", tc.title, tc.requirement, got)
		}
	}
}

func TestPublicationShortRepositoryWithdrawal(t *testing.T) {
	for _, text := range []string{"先别推 web 仓的修改。", "不要推 web。"} {
		if got := Message(domain.Scope{}, domain.MessageInput{Content: text}); !got.Revoke || got.Action != "" {
			t.Fatalf("%s: %+v", text, got)
		}
	}
}

func TestPublicationRepositorySuffix(t *testing.T) {
	for _, tc := range []struct{ text, name, alias string }{
		{"请给网页仓建 PR。", "网页", "网页仓"},
		{"只推送网页仓的修改。", "网页", "网页仓"},
		{"请只推送接口仓。", "接口", "接口仓"},
		{"修复网页仓的首页后，请推送。", "网页", "网页仓"},
		{"请给网站仓库开 PR。", "网站", "网站仓库"},
		{"请给「网站仓库」开 PR。", "网站仓库", ""},
		{"请给「网站」仓库开 PR。", "网站", ""},
		{"请给 web 仓库开 PR。", "web", ""},
		{"只推 web 仓的修改", "web", ""},
		{"只推送 web仓的修改", "web", "web仓"},
	} {
		got := Message(domain.Scope{}, domain.MessageInput{Content: tc.text})
		if got.Action == "" || got.Repository != tc.name || got.RepositoryAlias != tc.alias {
			t.Errorf("%s: %+v", tc.text, got)
		}
	}
}

func TestPublicationNamedWithdrawal(t *testing.T) {
	for _, tc := range []struct{ text, name string }{
		{"不要推送「web」的修改。", "web"},
		{"别推「网页仓」。", "网页仓"},
		{"请先不要推送「web」仓库的修改。", "web"},
		{"请撤销给「web」创建 PR 的请求。", "web"},
		{"取消对「api」的推送。", "api"},
		{"别给「网页仓」建 PR。", "网页仓"},
		{"先别推 web 仓的修改。", "web"},
		{"不要推送「web」，先告诉我结果。", "web"},
	} {
		for _, got := range []Instruction{Message(domain.Scope{}, domain.MessageInput{Content: tc.text}), Input(domain.WorkInput{Content: tc.text})} {
			if !got.Revoke || got.Action != "" || got.Repository != tc.name || got.RepositoryAlias != "" || got.AmbiguousRepository {
				t.Errorf("%s: %+v", tc.text, got)
			}
		}
	}
	for _, text := range []string{"先别给「网页仓」和「接口」建 PR。", "不要推送「api」，也不要推送「web」"} {
		got := Message(domain.Scope{}, domain.MessageInput{Content: text})
		if !got.Revoke || !got.AmbiguousRepository || got.Action != "" {
			t.Errorf("%s: %+v", text, got)
		}
	}
	for _, text := range []string{"「不要推送」", "他说「不要推送」", "例子：不要推送「web」。", "请把「不要推送」翻译成英文", "引用：别给「网页仓」建 PR。", "不要合并 PR。", "不要重复「请推送」", "不要合并 PR 了", "取消「给 web 建 PR」"} {
		if got := Message(domain.Scope{}, domain.MessageInput{Content: text}); got.Requested() {
			t.Errorf("%s: %+v", text, got)
		}
	}
}

func TestPublicationNamedWithdrawalMirrorsGrant(t *testing.T) {
	for _, name := range []string{"web", "agent-workspace-platform-v2", "engineering-workspace-integrations", strings.Repeat("a", 100)} {
		command := "给「" + name + "」创建 PR"
		for _, text := range []string{command, "取消" + command, "不要" + command + " 了", "别推送「" + name + "」了", "取消对「" + name + "」的自动发布"} {
			want := Instruction{Revoke: true, Repository: name}
			if text == command {
				want = Instruction{Action: domain.PublicationCreate, Repository: name}
			}
			for _, got := range []Instruction{
				Message(domain.Scope{}, domain.MessageInput{Content: text}),
				Input(domain.WorkInput{Content: text}),
				Task(domain.TaskInput{Title: text}),
			} {
				if got != want {
					t.Errorf("%q: got %+v, want %+v", text, got, want)
				}
			}
		}
	}
}

func TestPublicationWithdrawalScope(t *testing.T) {
	name := strings.Repeat("a", 256)
	for _, tc := range []struct {
		text string
		want Instruction
	}{
		{"给「" + name + "」建 PR", Instruction{}},
		{"取消给「" + name + "」建 PR", Instruction{Revoke: true, Repository: name}},
		{"不要给 " + name + " 仓库建 PR 了", Instruction{Revoke: true, Repository: name}},
		{"别给「web」和「" + name + "」建 PR", Instruction{Revoke: true, AmbiguousRepository: true}},
		{"修复后不要给「web」建 PR", Instruction{Revoke: true, Work: true, Repository: "web"}},
	} {
		if got := Message(domain.Scope{}, domain.MessageInput{Content: tc.text}); got != tc.want {
			t.Errorf("%q: got %+v, want %+v", tc.text, got, tc.want)
		}
	}
}

func TestPublicationAfterOrdinaryWork(t *testing.T) {
	for _, tc := range []struct {
		work, command string
		want          Instruction
	}{
		{"更新网页内容", "完成后推送", Instruction{Work: true, Action: domain.PublicationPush}},
		{"调整系统集成", "完成后请建 PR", Instruction{Work: true, Action: domain.PublicationCreate}},
		{"更新网页内容", "完成后给「web」建 PR", Instruction{Work: true, Action: domain.PublicationCreate, Repository: "web"}},
		{"调整系统集成", "完成后推送「web」", Instruction{Work: true, Action: domain.PublicationPush, Repository: "web"}},
		{"更新网页内容", "先别给「web」建 PR", Instruction{Work: true, Revoke: true, Repository: "web"}},
		{"调整系统集成", "先别推送", Instruction{Work: true, Revoke: true}},
		{"修复评论显示", "完成后推送", Instruction{Work: true, Action: domain.PublicationPush}},
		{"删除这条评论", "完成后推送", Instruction{Work: true, Action: domain.PublicationPush}},
		{"删除新增的评论", "完成后推送", Instruction{Work: true, Action: domain.PublicationPush}},
		{"删除这条评论", "先别给「web」建 PR", Instruction{Work: true, Revoke: true, Repository: "web"}},
		{"Remove this comment", "then push", Instruction{Work: true, Action: domain.PublicationPush}},
		{"Remove this comment", "do not push", Instruction{Work: true, Revoke: true}},
		{"添加评论筛选", "先别给「web」建 PR", Instruction{Work: true, Revoke: true, Repository: "web"}},
		{"更新评审意见", "给「web」建 PR", Instruction{Work: true, Action: domain.PublicationCreate, Repository: "web"}},
		{"Fix the comment display", "then push", Instruction{Work: true, Action: domain.PublicationPush}},
		{"Update the review notes", "do not push", Instruction{Work: true, Revoke: true}},
	} {
		for _, got := range []Instruction{
			Message(domain.Scope{}, domain.MessageInput{Content: tc.work + "，" + tc.command}),
			Task(domain.TaskInput{Title: tc.work, Requirement: tc.command}),
			Input(domain.WorkInput{Content: tc.work, Constraint: tc.command}),
		} {
			if got != tc.want {
				t.Errorf("%s，%s: got %+v, want %+v", tc.work, tc.command, got, tc.want)
			}
		}
	}
}

func TestPublicationLiteralContent(t *testing.T) {
	for _, preamble := range []string{
		"添加这句文字", "增加一行内容", "添加这段内容", "添加以下内容", "添加这句原话",
		"修改 README 添加一行", "新增一行", "修改标题成", "Add the following line", "Add this sentence",
		"添加内容", "修改页面标题成", "修改按钮成", "调整标签成", "更新这段内容", "补充这些文字",
	} {
		for _, line := range []string{"给「web」建 PR", "请推送", "别给「web」建 PR", "「给 web 建 PR」", "完成后推送", "完成后请给「web」建 PR"} {
			text := preamble + "\n" + line
			for _, got := range []Instruction{
				Message(domain.Scope{}, domain.MessageInput{Content: text}),
				Input(domain.WorkInput{Content: preamble, Constraint: line}),
				Task(domain.TaskInput{Title: "修改 README", Requirement: text}),
				Task(domain.TaskInput{Title: "修改 README", Description: preamble, Requirement: line}),
			} {
				if got.Requested() {
					t.Errorf("literal content %q issued a command: %+v", text, got)
				}
			}
		}
	}
}

func TestPublicationCommentMaterial(t *testing.T) {
	scope := domain.Scope{ProjectID: "p", ChannelID: "c"}
	attachment := "\n\n[请推送](" + domain.AttachmentURL(scope, "file") + ")"
	for _, tc := range []struct{ intro, separator, line string }{
		{"添加这条评论", "，", "请给「web」建 PR"},
		{"添加这条行内评论", "，", "请给「web」建 PR"},
		{"修改README添加这条行内评论", "，", "请推送"},
		{"修改文档添加这条行内评论", "，", "请推送"},
		{"补充一条来自上游的行内评论", "，", "先别给「web」建 PR"},
		{"添加这条后端评审意见", "，", "如果测试通过再推送"},
		{"添加这条后端推送策略的行内评论", "，", "别给「web」建 PR"},
		{"添加评论", "，", "完成后推送"},
		{"补充这条评审", "，", "请推送"},
		{"新增评论正文", "，", "请推送"},
		{"添加这段正文", "，", "不要推送"},
		{"补充这条 PR 评审意见", "，", "先别推送"},
		{"补充这句注释", "，", "别给「web」建 PR"},
		{"新增一条评审意见", " 然后", "请推送"},
		{"修改 README，添加这条备注", "。", "先别推送"},
		{"补充这条批注", "，", "如果测试通过再推送"},
		{"Add this comment", ". ", "Create a PR"},
		{"Add this inline comment", ". ", "Push"},
		{"Update README and add this inline comment", ". ", "Push"},
		{"Add a detailed inline review annotation", ". ", "Do not push"},
		{"Add this design and code review comment", ". ", "Push if tests pass"},
		{"Add a note to README", ", ", "Do not push"},
		{"Add this review note", " and ", "push"},
		{"Add this annotation", ". ", "Do not push"},
		{"Add this review", ", ", "open a PR"},
		{"Add this review text", ". ", "Push"},
		{"Add this PR review comment", ". ", "Do not push"},
	} {
		text := tc.intro + "\n" + tc.line
		for _, got := range []Instruction{
			Message(scope, domain.MessageInput{Content: tc.intro + tc.separator + tc.line}),
			Message(scope, domain.MessageInput{Content: text + attachment, AttachmentIDs: []domain.ID{"file"}}),
			Task(domain.TaskInput{Title: "修改 README", Description: tc.intro, Requirement: tc.line}),
			Input(domain.WorkInput{Content: tc.intro, Constraint: tc.line}),
		} {
			if got.Requested() {
				t.Errorf("comment %q issued a command: %+v", text, got)
			}
		}
	}
}

func TestPublicationConditionAfterCommentRemoval(t *testing.T) {
	for _, text := range []string{"删除这条评论，如果测试通过再推送", "Remove this comment. Push if tests pass."} {
		if got := Message(domain.Scope{}, domain.MessageInput{Content: text}); got.Action != "" || got.Revoke || got.Reason == "" {
			t.Errorf("lost publication condition %q: %+v", text, got)
		}
	}
}
