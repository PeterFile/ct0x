package coordination_test

import (
	"testing"

	"agentworkspace/internal/coordination"
)

func TestWorkspaceWriteProhibited(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"约束：禁止修改任何文件，只提交方案。", true},
		{"补充约束：先别保存。", true},
		{"约束：（不要修改文件，只提交方案）", true},
		{"补充约束：(禁止修改任何代码，只提交方案)。", true},
		{"约束：（禁止修改文件（包括本地配置），只提交方案）。", true},
		{"约束：（(禁止修改文件 `导出 配置.json`)）。", true},
		{"(不要修改文件，只提交方案)", true},
		{"约束：　（逐项核对配置，不要修改文件）。", true},
		{"输出用中文 (不要修改文件) 并逐项列出结果。", true},
		{"约束：输出用中文（(不得更改 `settings.json` 及代码)）。", true},
		{"约束：（输出用中文（(不得更改 `settings.json` 及代码)））。", true},
		{"约束：输出用中文（补充约束：逐项列出结果，不得更改文件）。", true},
		{"约束：禁止修改任何文件。", true},
		{"约束：禁止修改文件和代码。", true},
		{"约束：禁止修改文件 settings.json。", true},
		{"约束：禁止修改文件 设置.json。", true},
		{"约束：禁止修改文件 `导出 配置.json`。", true},
		{"约束：禁止修改文件“设置.json”。", true},
		{"约束：请勿修改 /tmp/配置/设置.json。", true},
		{"约束：设置.local.json 不得覆盖。", true},
		{"约束：不得更改 `settings.json` 及代码。", true},
		{"约束：请勿删除 ./config/settings.local.json。", true},
		{"约束：禁止改动 /config/settings.", true},
		{"约束：不要覆盖 `Makefile`。", true},
		{"约束：禁止修改文件 README。", true},
		{"约束：config/settings.json 和代码均不得改写。", true},
		{"约束：不得对 `config/settings.json` 进行更改。", true},
		{"约束：请勿编辑或替换任何工作区文件、源代码及目录。", true},
		{"约束：禁止改动配置文件、更新工作区或删除源代码。", true},
		{"约束：所有文件及代码均不得改写或删除。", true},
		{"约束：不得对文件和代码进行更改或替换。", true},
		{"约束：禁止擅自对工作区文件和代码做任何改动。", true},
		{"约束：不要修改文件和代码中的默认配置，包括本地配置。", true},
		{"约束：禁止修改文件和代码中的数据校验逻辑。", true},
		{"约束：禁止修改文件的权限或编码。", true},
		{"约束：不要改动工作区文件以免影响原始样本。", true},
		{"约束：禁止修改文件或代码以验证原始差异。", true},
		{"约束：禁止修改文件以确保显示的是上次导出的样本。", true},
		{"约束：禁止修改文件及代码（例如默认配置）尤其是本地配置。", true},
		{"约束：不要修改文件内容，按原计划汇报。", true},
		{"约束：禁止修改代码结构。", true},
		{"约束：不要修改文件配置。", true},
		{"约束：禁止修改文件的编码。", true},
		{"约束：只提交方案。", true},
		{"补充约束：本轮不得更改任意工作区文件。", true},
		{"补充约束：本轮不得更改任意工作区文件内容。", true},
		{"新增约束：请不要写入任何一个文件！", true},
		{"约束：所有文件一律不得改动。", true},
		{"约束：不得对任何文件进行修改。", true},
		{"约束：不允许在工作区写入任何文件。", true},
		{"约束：本次只读。", true},
		{"约束：仅输出实施计划。", true},
		{"约束：不要修改文件", true},
		{"补充约束：不要修改文件", true},
		{"新增约束：不要修改文件", true},
		{"验收：先不要把结果写入文件。", true},
		{"约束：保持只读。", true},
		{"约束: 禁止修改任何文件.", true},
		{"约束：禁止修改任何文件\n这次需要附证据吗？", true},
		{"约束：禁止修改任何文件（包括配置文件 (本地，项目)，是否清楚？），照常汇报。", true},
		{"约束：禁止（包括配置文件）修改任何文件。", true},
		{"约束：保留原版配置（旧例，禁止修改任何文件）。", false},
		{"约束：保留（旧例，禁止修改任何文件）原版配置。", false},
		{"约束：保留原版配置（旧例（禁止修改任何文件）仅供核对）。", false},
		{"约束：保留原版配置（值班人说，禁止修改任何文件）。", false},
		{"约束：保留原版配置（禁止修改文件是上次的规定）。", false},
		{"约束：（(不要修改文件) 保留原版配置 (仅供核对)）。", false},
		{"约束：“（不要修改文件，只提交方案）”", false},
		{"约束：（“不要修改文件，只提交方案”）", false},
		{"约束：（\n```text\n示例中出现 ``` 字样。\n禁止修改文件 设置.json。\n````\n）。", false},
		{"约束：（此前有人说：不要修改文件）", false},
		{"约束：（此前有人说，不要修改文件，只提交方案）", false},
		{"约束：（禁止修改文件，只提交方案）吗？", false},
		{"约束：（禁止修改文件，只提交方案）？", false},
		{"约束：（禁止修改文件，只提交方案？）", false},
		{"约束：（禁止修改文件", false},
		{"约束：（(禁止修改文件），只提交方案)", false},
		{"约束：禁止修改任何文件(包括配置文件)吗？", false},
		{"约束：禁止修改任何文件（包括配置文件）是上次的规定。", false},
		{"约束：禁止修改任何文件（括号未配对)。", false},
		{"约束：‘禁止修改任何文件，只提交方案’是旧例。", false},
		{"约束：‘禁止修改代码结构’是旧例。", false},
		{"约束：'旧例，禁止修改任何文件，只提交方案'供参考。", false},
		{"> 禁止修改任何文件，只提交方案。\n保留原版配置作为对照。", false},
		{"约束：值班人说，禁止修改文件，只提交方案。", false},
		{"约束：值班人说过：禁止修改文件，只提交方案。", false},
		{"约束：禁止修改任何文件，只提交方案吗？", false},
		{"约束：不要修改文件内容，按原计划汇报吗？", false},
		{"约束：禁止修改文件是上次的规定，按原授权继续。", false},
		{"约束：禁止修改文件内容是上次的规定，按原授权继续。", false},
		{"约束：禁止修改文件内容的原因另有说明。", false},
		{"约束：禁止修改文件时要先找负责人。", false},
		{"约束：禁止修改文件 settings.json 时先找负责人。", false},
		{"约束：禁止修改文件设置.json时先找负责人。", false},
		{"约束：禁止修改文件设置.json是上次的规定。", false},
		{"约束：上次有人说，禁止修改文件 设置.json。", false},
		{"约束：禁止修改文件“设置.json”吗？", false},
		{"约束：“禁止修改文件 `导出 配置.json`”是旧口径。", false},
		{"以下是旧例。\n```text\n禁止修改文件“设置.json”。\n```", false},
		{"约束：上次有人说，禁止修改文件 settings.json。", false},
		{"约束：禁止修改文件settings.json是上次的规定。", false},
		{"约束：不得更改 `settings.json` 及代码吗？", false},
		{"约束：`禁止修改文件 settings.json` 是旧口径。", false},
		{"约束：“不得更改 `settings.json` 及代码”是上次的指令。", false},
		{"约束：禁止修改文件和代码时先找负责人。", false},
		{"约束：禁止修改文件和代码中的数据校验逻辑时先找负责人。", false},
		{"约束：禁止修改文件和代码的做法已经过时。", false},
		{"约束：禁止修改文件或代码以后再去检查。", false},
		{"约束：禁止修改文件和代码中的默认配置是上次要求。", false},
		{"约束：禁止修改文件和代码以免影响样本是上次要求。", false},
		{"约束：禁止修改文件和代码：是上次的要求。", false},
		{"约束：如果需要禁止修改文件和代码，请先确认。", false},
		{"约束：值班人说，禁止修改文件及代码。", false},
		{"约束：‘禁止修改或删除文件及代码’是上次要求。", false},
		{"约束：不修改文件也能完成调查。", false},
		{"约束：请修改文件和代码恢复默认值。", false},
		{"约束：禁止修改代码结构时要先找负责人。", false},
		{"约束：只提交方案的人也需附上证据。", false},
		{"约束：保持只读是旧口径。", false},
		{"约束：保留原版配置作为对照。", false},
		{"约束：允许修改文件，只限原来授权的配置目录。", false},
	} {
		t.Run(tc.text, func(t *testing.T) {
			if got := coordination.WorkspaceWriteProhibited(tc.text); got != tc.want {
				t.Errorf("WorkspaceWriteProhibited = %t, want %t", got, tc.want)
			}
			want := !tc.want
			if got := coordination.WorkspaceWriteRequested([]string{"请修改文件恢复默认值。"}, tc.text); got != want {
				t.Errorf("WorkspaceWriteRequested with constraint = %t, want %t", got, want)
			}
		})
	}
}

func TestWorkspaceWriteRequested(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"请帮我把结果写入文件。", true},
		{"请分析现有配置，修改文件恢复默认值。", true},
		{"请只读调查，修改文件恢复默认值。", true},
		{"请只读调查目录（本地, 项目），修改文件恢复默认值。", true},
		{"请先只读调查目录。请修改文件和代码恢复默认值。", true},
		{"请调查目录。值班人说：“只读检查”（另见日志），请修改文件恢复默认值。", true},
		{"请调查目录。值班人说：`settings.json`，请修改文件恢复默认值。", true},
		{"请调查目录。值班人说：“导出 配置.json”，请修改文件“导出 配置.json”恢复默认值。", true},
		{"请调查目录。\n```text\n示例中出现 ``` 字样。\n禁止修改文件 设置.json。\n````\n请修改文件 设置.json 恢复默认值。", true},
		{"请调查目录（备选，(仅供讨论)，请修改文件恢复默认值）。", false},
		{"约束：（备选，请修改文件恢复默认值）", false},
		{"请修改代码（先不要写入文件，等我确认后再写）", false},
		{"请修改代码 (先不要写入文件) 恢复默认值。", false},
		{"请修改代码，(先不要写入文件)，列出改动。", false},
		{"请修改代码，先核对默认值 (先不要写入文件)。", false},
		{"请修改代码。（先不要写入文件，等我确认后再写）", false},
		{"请修改代码（先不要写入文件，等我确认后再写", false},
		{"请修改文件恢复默认值（旧例。禁止修改任何文件。）。", true},
		{"请修改文件恢复默认值（旧例（禁止修改任何文件）仅供核对）。", true},
		{"请修改文件恢复默认值（值班人说：禁止修改任何文件）。", true},
		{"请修改代码（禁止修改文件是上次的规定）。", true},
		{"请修改代码（‘先不要写入文件，等我确认后再写’是旧例）。", true},
		{"请修改代码（禁止修改文件吗？）。", true},
		{"请修改文件恢复默认值。（旧例，禁止修改任何文件）", true},
		{"请（不要）修改文件恢复默认值。", false},
		{"请调查目录。值班人说（见记录），请修改文件恢复默认值。", false},
		{"请调查目录。如果（样本不一致）需要修改文件，请先确认。", false},
		{"请调查目录。修改文件（本地配置）失败了。", false},
		{"请修改文件 'settings.json'。", true},
		{"请修改文件 `settings.json` 恢复默认值。", true},
		{"请修改文件的编码。", true},
		{"请修改文件权限以恢复默认值。", true},
		{"请修改文件“写入失败”中的默认值。", true},
		{"请修改文件恢复默认值，如果失败就记录错误。", true},
		{"请只读调查目录中的异常。修改文件修复写入失败的问题。", false},
		{"请只读调查目录中的异常。请修改文件修复写入失败的问题。", true},
		{"请只读调查目录中的异常。修改文件失败了。请修改文件恢复默认值。", true},
		{"请只读调查目录中的异常。修改文件失败了。", false},
		{"请调查目录中的异常，修改文件又失败了。", false},
		{"请调查目录中的异常。修改文件失败后才发现权限异常。", false},
		{"请调查目录中的异常。修改文件失败的原因尚未查明。", false},
		{"请调查目录中的异常。写入文件没有成功。", false},
		{"请调查目录中的异常。修改代码没有生效。", false},
		{"请调查目录中的异常。修改文件的编码仍未生效。", false},
		{"请调查目录中的异常。写入文件被拒绝了。", false},
		{"请调查目录中的异常。修改文件遇到了权限问题。", false},
		{"请调查目录中的异常。修改文件报错：权限不足。", false},
		{"请调查目录中的异常。修改文件‘settings.json’失败了。", false},
		{"请调查目录中的异常。修改文件 settings.json 又报错了。", false},
		{"请调查目录中的异常。修改文件 settings.json 时提示权限不足。", false},
		{"请调查目录中的异常。修改文件 设置.json时提示权限不足。", false},
		{"请调查目录中的异常。修改文件 `config/settings.json` 又报错了。", false},
		{"请调查目录中的异常。修改文件 `settings.json` 恢复默认值吗？", false},
		{"请调查目录中的异常。修改文件时提示权限不足。", false},
		{"请调查目录中的异常。如果修改文件失败，请记录错误。", false},
		{"请调查目录中的异常。‘请修改文件恢复默认值’是上次的指令。", false},
		{"请分析现有配置，修改文件的是谁。", false},
		{"请分析沟通记录，值班人当时说，修改文件。", false},
		{"请修改文件配置。仅输出实施计划。", false},
		{"请整理配置变更方案，只引用群消息。", false},
		{"请帮我整理方案。如果我确认方案，请修改文件 README.md。", false},
		{"请帮我整理方案，如果我确认方案，请修改文件 README.md。", false},
		{"请帮我整理方案，但如果我确认方案，请修改文件 README.md。", false},
		{"请帮我整理方案但是如果我确认方案，请修改文件 README.md。", false},
		{"请帮我整理方案。等我确认方案后，请修改文件 README.md。", false},
		{"请帮我整理方案。确认方案后，请修改文件 README.md。", false},
		{"请修改文件 README.md。除非我确认，不要修改文件。", false},
		{"请修改代码，但不要保存文件。", false},
		{"请修改代码，但不要写回文件。", false},
		{"请修改代码，不要回写文件。", false},
		{"请修改代码，不要把改动保存到文件。", false},
		{"请修改代码，不要存盘。", false},
		{"我确认方案，请修改文件 README.md。", true},
	} {
		t.Run(tc.text, func(t *testing.T) {
			if got := coordination.WorkspaceWriteRequested([]string{tc.text}); got != tc.want {
				t.Errorf("WorkspaceWriteRequested = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestWorkspaceWriteApprovalHold(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		want       bool
	}{
		{"before comma", "等我确认后再动手，请修改代码。", false},
		{"before contrast", "等我确认后再动手，但请修改代码。", false},
		{"before sentence break", "等我确认后再动手。请修改代码。", false},
		{"after comma", "请修改代码，等我确认后再动手。", false},
		{"after contrast", "请修改代码，但等我确认后再动手。", false},
		{"after inline contrast", "请修改代码但等我确认后再动手。", false},
		{"after sentence break", "请修改代码。等我确认后再动手。", false},
		{"after synonymous hold", "请修改代码。等我确认后就动手。", false},
		{"after with courtesy question", "请修改代码。等我确认后再动手，可以吗？", false},
		{"after with explicit write action", "请修改代码。等人工批准后再写入文件。", false},
		{"after with split approval and action", "请修改代码。等我确认方案后，再动手。", false},
		{"after with bare request to wait", "请修改代码。等我确认。", false},
		{"unconditional", "请修改代码。", true},
		{"approval given", "我确认方案。请修改代码。", true},
		{"quoted", "请修改代码。‘等我确认后再动手’是旧例。", true},
		{"reported", "请修改代码。值班人上次说，等我确认后再动手。", true},
		{"unrelated failure conditional", "请修改代码，但如果写入失败就记录错误。", true},
		{"unrelated notification conditional", "请修改代码。等我确认收到日志后再发通知。", true},
		{"unrelated split notification conditional", "请修改代码。等我确认方案后，再发通知。", true},
		{"hold within release conditional", "请修改代码。若需要发布，等我确认后再动手。", true},
		{"question about an approval hold", "请修改代码。要等我确认后再动手吗？", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := coordination.WorkspaceWriteRequested([]string{tc.text}); got != tc.want {
				t.Errorf("WorkspaceWriteRequested = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestWorkspaceWriteRequestedWithAdditionalSource(t *testing.T) {
	for _, tc := range []struct {
		source string
		want   bool
	}{
		{"约束：（不要修改文件，只提交方案）", false},
		{"（不要修改文件，只提交方案）", true},
		{"约束：输出用中文（(禁止修改文件)）。", false},
		{"讨论纪要（禁止修改文件，只提交方案）", true},
		{"修改文件（禁止修改文件）失败了。", true},
		{"请修改代码（先不要写入文件）吗？", true},
		{"请调查目录（不要修改文件）。", false},
		{"按刚才讨论的开始做（先不要写入文件）。", false},
		{"按刚才讨论的开始做 （先不要写入文件", false},
		{"等我确认后再动手。", false},
		{"等我确认后就动手。", false},
		{"等我确认收到日志后再发通知。", true},
	} {
		t.Run(tc.source, func(t *testing.T) {
			if got := coordination.WorkspaceWriteRequested([]string{"请修改代码。", tc.source}); got != tc.want {
				t.Errorf("WorkspaceWriteRequested with source = %t, want %t", got, tc.want)
			}
		})
	}
}
