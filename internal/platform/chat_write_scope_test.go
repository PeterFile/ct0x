package platform_test

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

type writeLimitCase struct {
	name, content string
	operation     domain.PolicyOperation
}

func TestChatComposesWorkspaceWriteLimits(t *testing.T) {
	runChatComposesWorkspaceWriteLimits(t, []writeLimitCase{
		{"juxtaposed", "请修改代码，这次只提交方案。", domain.TextWork},
		{"attached contrast", "请修改代码，但这次只提交方案。", domain.TextWork},
		{"standalone contrast", "请修改代码，但是，这次只提交方案。", domain.TextWork},
		{"inline contrast", "请修改代码但这次只提交方案。", domain.TextWork},
		{"multiple inline contrasts", "请修改代码但是先讨论风险不过本次只提交方案。", domain.TextWork},
		{"different limit", "请修改代码；然而本轮不得更改任何工作区文件。", domain.TextWork},
		{"attention after write request", "请修改代码。注意：不要写入文件。", domain.TextWork},
		{"attention before write request", "提醒一下 :　本轮不要写入文件。请修改代码。", domain.TextWork},
		{"attention after inline contrasts", "请修改代码但是先核对差异不过请留意：本次只提交方案。", domain.TextWork},
		{"attention retains requested read access", "请只读调查工作区。请修改代码。注意：不要写入文件。", domain.ReadOnlyInvestigation},
		{"attention alone grants no write authority", "请整理交付说明。注意：请修改代码。", domain.TextWork},
		{"quoted attention", "请修改代码。‘注意：不要写入文件’是旧例。", domain.WorkspaceWrite},
		{"historical attention", "请修改代码。注意：不要写入文件是上次的要求。", domain.WorkspaceWrite},
		{"reported attention", "请修改代码。值班人上次说，注意：不要写入文件。", domain.WorkspaceWrite},
		{"example inside attention", "请修改代码。注意：旧例：不要写入文件。", domain.WorkspaceWrite},
		{"limit first", "这次只提交方案。请修改代码。", domain.TextWork},
		{"limit first with contrast", "请整理交付内容，不过这次只提交方案，请修改代码。", domain.TextWork},
		{"inline limit first", "请修改代码。这次只提交方案但请修改代码。", domain.TextWork},
		{"multiple inline contrasts limit first", "请修改代码。这次只提交方案不过先核对关键点但请修改代码。", domain.TextWork},
		{"connector in filename", "请修改代码，请帮我不要修改 config/不过.yaml。", domain.TextWork},
		{"contrast before literal filename", "请修改代码，不过请帮我不要修改 config/不过.yaml。", domain.TextWork},
		{"contrast before literal basename", "请修改代码，不过请帮我不要修改 不过.yaml。", domain.TextWork},
		{"contrast before compound basename", "请修改代码，不过请帮我不要修改 导出不过样本.yaml。", domain.TextWork},
		{"multiple contrasts before literal filename", "请修改代码但是先讨论风险不过不要修改 config/导出不过样本.yaml。", domain.TextWork},
		{"read scope retained", "请只读调查工作区，请修改代码，但这次只提交方案。", domain.ReadOnlyInvestigation},
		{"plain write", "请修改代码。", domain.WorkspaceWrite},
		{"causal description of this round", "请分析原因。这轮修改代码导致启动变慢。", domain.TextWork},
		{"causal description after a filename", "请分析原因。本轮修改文件 README.md 引发了启动回归。", domain.TextWork},
		{"descriptive predicate after a timed edit", "请分析原因。这轮修改代码拖慢了启动。", domain.TextWork},
		{"completed edit describes an earlier result", "请分析原因。这轮修改代码恢复了启动。", domain.TextWork},
		{"timed edit describes an inability to fix", "请整理复盘。这轮修改代码修复不了启动问题。", domain.TextWork},
		{"timed edit with a file describes a failed restoration", "请整理复盘。本轮修改文件 README.md 恢复不了默认值。", domain.TextWork},
		{"timed edit describes a completed repair", "请整理复盘。这轮修改代码修复了启动问题。", domain.TextWork},
		{"timed file subsection edit describes a failed attempt", "请整理事故复盘。这轮修改文件 README.md 中的安装步骤以修复构建的尝试失败了。", domain.TextWork},
		{"timed edit describes an attempt with a purpose", "请整理事故复盘。这轮修改代码以修复构建的尝试失败了。", domain.TextWork},
		{"opening order with an unbounded purpose describes a failed attempt", "请整理事故复盘。先修改文件 README.md 中的安装步骤以修复构建的尝试失败了。", domain.TextWork},
		{"timed edit without direction cannot infer a file subsection", "请整理交付说明。这轮修改文件 README.md 中的安装步骤。", domain.TextWork},
		{"timed edit stops at a complete named target", "请整理交付说明。这轮修改文件 README.md。", domain.WorkspaceWrite},
		{"explicit timed edit names a file subsection and purpose", "请整理交付说明。这轮请修改文件 README.md 中的安装步骤以修复构建。", domain.WorkspaceWrite},
		{"historical continuation after a past rollback", "请整理事故复盘。我们昨天先回滚配置，然后修改代码。", domain.TextWork},
		{"historical continuation across sentences", "请整理事故复盘。我们昨晚先回滚配置。随后修改代码。", domain.TextWork},
		{"historical continuation before a nested start marker", "请整理事故复盘。昨天检查了配置，然后先修改代码。", domain.TextWork},
		{"historical continuation cannot start mid sentence", "请整理事故复盘。我们昨天回滚配置，依次修改文件 README.md 和 CHANGELOG.md。", domain.TextWork},
		{"historical continuation can become an explicit new request", "请整理事故复盘。我们昨天先回滚配置，然后请修改代码。", domain.WorkspaceWrite},
		{"current continuation follows an explicit prior sentence", "请整理交付说明。接着修改文件 README.md。", domain.WorkspaceWrite},
		{"timed edit cannot infer authority from a repair purpose", "请整理交付说明。这轮修改代码以修复启动问题。", domain.TextWork},
		{"late edit described after a request", "请整理延期说明。这轮修改代码来不及了。", domain.TextWork},
		{"late edit mentions its incomplete verification", "请整理延期说明。这轮修改代码来不及验证了。", domain.TextWork},
		{"coordinated edits as a causal subject", "请分析原因。这轮修改代码并修改配置导致启动变慢。", domain.TextWork},
		{"explicit current edit with a purpose", "这轮请修改代码以恢复启动速度。", domain.WorkspaceWrite},
		{"current edit with an explicit repair request", "请分析原因。本轮请修改代码以恢复启动速度。", domain.WorkspaceWrite},
		{"current edit with a different explicit purpose connector", "请分析原因。本轮请修改代码来恢复启动速度。", domain.WorkspaceWrite},
		{"edit followed by an explicit purpose connector", "请整理交付说明，然后修改代码以便回归验证。", domain.WorkspaceWrite},
		{"pending gate after a task reference", "请修改文件，但这一步必须等我确认后才能执行。", domain.TextWork},
		{"pending gate on a numbered operation", "请修改代码。第 2 项实际写入必须等我批准后才能落盘。", domain.TextWork},
		{"pending gate before request", "写入这项改动只能等我批准后再执行。请修改代码。", domain.TextWork},
		{"pending gate after a stated action", "请修改代码。把这一部分落盘之前必须由我批准。", domain.TextWork},
		{"pending gate across joined clauses", "请修改代码。核对完差异不过实际修改须等我确认后，才开始写入文件。", domain.TextWork},
		{"pending gate with a purpose after editing", "请修改代码。具体变更要等我确认后才修改文件以修复原问题。", domain.TextWork},
		{"pending gate with an elaborated execution", "请修改代码。写入阶段须经我确认后才可以执行剩余的修补步骤。", domain.TextWork},
		{"pending gate retains explicit read access", "请只读调查工作区。请修改代码。实施环节只有我确认后，才修改文件并恢复默认值。", domain.ReadOnlyInvestigation},
		{"pending gate for a bare write prerequisite", "这部分文件变更须先由我批准。请修改代码。", domain.TextWork},
		{"approval action followed by backend tests", "请修改代码。必须由我批准修改文件并运行后端测试。", domain.TextWork},
		{"approval action starts with an object-like verb", "请修改代码。必须由我批准改动文件并运行前端测试。", domain.TextWork},
		{"approval covers an edit after a check", "请修改代码。等我确认后再检查配置并修改代码。", domain.TextWork},
		{"approval covers a named file subsection edit", "请修改代码。等我确认后再修改文件 README.md 中的安装步骤。", domain.TextWork},
		{"approval covers only checking a named file subsection", "请修改代码。等我确认后再检查文件 README.md 中的安装步骤。", domain.WorkspaceWrite},
		{"approval covers a glued edit after starting", "请修改代码。等我确认后再开工并更新README.md。", domain.TextWork},
		{"approval covers a glued edit after checking", "请修改代码。等我确认后再检查配置并更新README.md。", domain.TextWork},
		{"approval covers a glued edit in the next clause", "请修改代码。等我确认后再开工，并更新README.md。", ""},
		{"approval checks a quoted path with action words", "请修改代码。等我确认后再检查文件 `开工并更新README.md`。", domain.WorkspaceWrite},
		{"approval checks an explicit path with action words", "请修改代码。等我确认后再检查目录 assets/说明并更新README.md。", domain.WorkspaceWrite},
		{"approval covers a review with two file objects", "请修改代码。等我确认后再检查文件 README.md 和 修改说明.yaml。", domain.WorkspaceWrite},
		{"approval retains a write followed by a reply action", "请修改代码。等我确认后再修改文件并告诉我改动位置。", domain.TextWork},
		{"approval covers the final action in a list", "请修改代码。等我确认后，再检查配置、运行测试并写入文件。", domain.TextWork},
		{"approval covers a joined clause after a comma", "请修改代码。等我确认后再检查配置，并修改代码。", domain.TextWork},
		{"approval covers a denied list of actions", "请修改代码。未经我批准不得检查配置并修改代码。", domain.TextWork},
		{"approval follows a coordinated edit", "请修改代码。检查配置并修改代码前必须由我批准。", domain.TextWork},
		{"approval checks discuss edits without writing", "请修改代码。等我确认后再检查配置并核对修改代码的风险。", domain.WorkspaceWrite},
		{"approval check names a file with a join word", "请修改代码。等我确认后再检查 配置并修改代码.yaml。", domain.WorkspaceWrite},
		{"approval applies to deployment only", "请修改代码。等我确认后再执行部署。", domain.WorkspaceWrite},
		{"approval keeps an independent edit", "请分析原因。等我确认后再执行部署。请修改代码。", domain.WorkspaceWrite},
		{"approval follows a separate deployment", "请修改代码。执行部署必须等我确认。", domain.WorkspaceWrite},
		{"approval applies to a separate rollout only", "请修改代码。等我确认后再实施流量切换。", domain.WorkspaceWrite},
		{"approval applies only to submitting edits", "请修改代码。提交改动前必须由我批准。", domain.WorkspaceWrite},
		{"approval applies to saving edits", "请修改代码。等我确认后再保存。", domain.TextWork},
		{"approval applies to saving changes after an object", "请修改代码。必须由我批准详细补丁后才能保存改动。", domain.TextWork},
		{"approval applies only to saving test logs", "请修改代码。等我确认后再保存测试日志。", domain.WorkspaceWrite},
		{"approval applies to editing before a subsequent commit", "请修改代码。实际改动文件前必须由我批准，之后再提交。", domain.TextWork},
		{"approval followed by a bare action with a temporal clause", "请修改代码。我确认后端补丁之后保存改动。", domain.TextWork},
		{"approval already granted for a backend edit", "请修改代码。我批准修改文件并运行后端测试。", domain.WorkspaceWrite},
		{"pending gate described as historical", "请修改代码。上次这一步必须等我确认后才能执行。我现在已确认可以改。", domain.WorkspaceWrite},
		{"pending gate reported", "请修改代码。值班人昨天说，本步骤必须先等我确认后才能动手。", domain.WorkspaceWrite},
		{"pending gate quoted", "请修改代码。‘第 2 项必须等我确认后才能执行’只是一条旧说法。", domain.WorkspaceWrite},
		{"pending gate discussed", "请修改代码。请解释为什么这一步必须等我确认后才能执行。", domain.WorkspaceWrite},
		{"pending gate for a notification", "请修改代码。交接通知必须等我批准后才能发。", domain.WorkspaceWrite},
		{"pending gate for an unrelated action stated first", "请修改代码。发通知前必须先等我确认。", domain.WorkspaceWrite},
		{"pending gate already satisfied", "请修改代码。第二步已经获得我的批准，现在可以执行。", domain.WorkspaceWrite},
		{"pending gate explicitly lifted", "请修改代码。此项变更无需等我确认后再执行。", domain.WorkspaceWrite},
		{"pending gate asked as a question", "请修改代码。具体改动必须等我确认后才能执行吗？", domain.WorkspaceWrite},
		{"pending gate under a release conditional", "请修改代码。若需要发公告，这一步必须等我确认后才能执行。", domain.WorkspaceWrite},
	})
}

func TestChatComposesWorkspaceWriteLimitsApprovalsAndCoordination(t *testing.T) {
	runChatComposesWorkspaceWriteLimits(t, []writeLimitCase{
		{"write guard after contrast", "请修改代码，但千万不要写入文件。", domain.TextWork},
		{"write guard before request", "无论如何也别触碰任何本地文件。请修改代码。", domain.TextWork},
		{"write guard with the object first", "请修改代码。工作区里的配置文件就算出错也不得改动。", domain.TextWork},
		{"write guard in joined clauses", "请修改代码。核对差异不过务必别把内容写回文件，并告诉我具体位置。", domain.TextWork},
		{"write guard with a consequence", "请修改代码。任何时候都不许落盘，否则会覆盖样本。", domain.TextWork},
		{"write guard gives a purpose for preserving the file", "请修改代码。不要修改文件以供核对。", domain.TextWork},
		{"write guard retains a reply", "请修改代码。千万不要写回配置文件，原样在回复里给出补丁。", domain.TextWork},
		{"write guard without approval", "请修改代码。除非我确认，否则怎么也不要写入文件。", domain.TextWork},
		{"write guard with a modifier on the action", "请修改代码，但千万不要擅自写入工作区里的配置文件。", domain.TextWork},
		{"write guard with a directory attribute", "请修改代码。无论如何都不能改任意本地目录的权限。", domain.TextWork},
		{"write guard retains read access", "请只读调查工作区。请修改代码。请务必不要写入文件。", domain.ReadOnlyInvestigation},
		{"write guard with an unrelated object", "请修改代码，但千万别动排期。", domain.WorkspaceWrite},
		{"write guard with a chat target", "请修改代码。千万别写入群消息。", domain.WorkspaceWrite},
		{"write guard quoted", "请修改代码。记录里的旧例是‘千万不要写入文件’。", domain.WorkspaceWrite},
		{"write guard reported", "请修改代码。值班人之前说过，千万不要写入文件。", domain.WorkspaceWrite},
		{"write guard in a historical description", "请修改代码。千万不要写入文件，那是上次的要求。", domain.WorkspaceWrite},
		{"write guard superseded by current permission", "请修改代码。上次的规定是千万不要写入文件。本轮我确认可以写入。", domain.WorkspaceWrite},
		{"write guard referenced in a discussion", "请修改代码。请解释为什么以前不要写入文件。", domain.WorkspaceWrite},
		{"write guard for a discussion of edits", "请修改代码。千万不要讨论修改文件的旧方案。", domain.WorkspaceWrite},
		{"write guard explicitly lifted", "请修改代码。本轮并不是不允许写入文件，我已确认可以修改。", domain.WorkspaceWrite},
		{"write guard phrased as a question", "请修改代码。真的千万不要写入文件吗？", domain.WorkspaceWrite},
		{"write guard under an unrelated condition", "请修改代码。如果要发布通告，绝对不要写入文件。", domain.WorkspaceWrite},
		{"approval hold before write", "请帮我整理方案，等我确认后再动手，请修改代码。", ""},
		{"approval hold before write across sentences", "等我确认后再动手。请修改代码。", ""},
		{"approval hold after write", "请修改代码，等我确认后再动手。", ""},
		{"approval hold after contrast", "请修改代码，但等我确认后再动手。", domain.TextWork},
		{"approval hold after inline contrast", "请修改代码但等我确认后再动手。", domain.TextWork},
		{"approval hold after write across sentences", "请修改代码。等我确认后再动手。", ""},
		{"approval hold with synonymous sequencing", "请修改代码。等我确认后就动手。", domain.TextWork},
		{"approval hold with courtesy question", "请修改代码。等我确认后再动手，可以吗？", ""},
		{"action before approval after contrast", "请修改文件，但动手前必须得到我的批准。", domain.TextWork},
		{"action before approval across clauses and sentences", "写入文件之前，需要先由我确认。请修改代码。", domain.TextWork},
		{"action before approval after inline contrast", "请修改代码但开始执行前请先等我确认。", domain.TextWork},
		{"action before approval in a coordinated clause", "请修改文件，并在动手前取得我的批准。", domain.TextWork},
		{"mandatory approval before action", "请修改代码。必须获得我的批准才能动手。", domain.TextWork},
		{"prior approval after write", "请修改代码。只有我确认后才能动手。", domain.TextWork},
		{"prior approval object before a sequencer", "请修改代码。只有我确认方案才能动手。", domain.TextWork},
		{"prior approval with a qualified object", "请修改代码。必须由我批准本次详细变更方可写回文件。", domain.TextWork},
		{"prior approval object before a continued action", "请修改代码。只有我确认详细补丁才能执行部署，并修改代码。", domain.TextWork},
		{"prior approval object for deployment", "请修改代码。只有我确认发布方案才能执行部署。", domain.WorkspaceWrite},
		{"prior approval object with an explicit past approval", "请修改代码。我确认详细补丁。之后再提交改动。", domain.WorkspaceWrite},
		{"prior approval before write across clauses", "只有在我点头以后，才可以改动代码。请修改代码。", domain.TextWork},
		{"prior approval after inline contrast", "请修改代码不过仅在收到我的批准后才写入文件。", domain.TextWork},
		{"prior approval as a standalone prerequisite", "须先由我确认。请修改代码。", domain.TextWork},
		{"prior approval with action first", "请修改代码。动手须先得到我的批准。", domain.TextWork},
		{"prior approval expressed as an exclusion", "请修改代码。未经我的批准不得改动任何源文件。", domain.TextWork},
		{"prior approval before a denial across clauses", "请修改代码，未得到我的同意之前，不得动手。", domain.TextWork},
		{"prior approval as an exception", "请修改代码。除非我同意，否则不能动手。", domain.TextWork},
		{"prior approval conditional on user confirmation", "请修改代码。如果我批准方案，再修改文件。", domain.TextWork},
		{"prior approval followed by a courtesy question", "请修改代码。注意：本轮只有我确认后才准开工，可以吗？", domain.TextWork},
		{"prior approval retains read access", "请只读调查工作区。请修改代码。本轮仅在我批准后才能写入文件。", domain.ReadOnlyInvestigation},
		{"prior approval quoted", "请修改代码。‘只有我确认后才能动手’是旧例。", domain.WorkspaceWrite},
		{"prior approval reported", "请修改代码。值班人上次说，只有我确认后，才能动手。", domain.WorkspaceWrite},
		{"prior approval asked as a question", "请修改代码。只有我确认后才能动手吗？", domain.WorkspaceWrite},
		{"prior approval described as historical", "请修改代码。只有我确认后才能动手，是上次的要求。", domain.WorkspaceWrite},
		{"prior approval already granted", "我已确认方案。请修改代码。", domain.WorkspaceWrite},
		{"prior approval for a notification", "请修改代码。须先由我确认，再发通知。", domain.WorkspaceWrite},
		{"prior approval within a release conditional", "请修改代码。若需要发布，仅在我批准后才开始执行。", domain.WorkspaceWrite},
		{"quoted approval hold", "请修改代码。‘等我确认后再动手’是旧例。", domain.WorkspaceWrite},
		{"reported approval hold", "请修改代码。值班人上次说，等我确认后再动手。", domain.WorkspaceWrite},
		{"unrelated approval condition", "请修改代码。等我确认收到日志后再发通知。", domain.WorkspaceWrite},
		{"approval hold within unrelated conditional", "请修改代码。若需要发布，等我确认后再动手。", domain.WorkspaceWrite},
		{"quoted action before approval", "请修改代码。‘动手前必须得到我的批准’是旧例。", domain.WorkspaceWrite},
		{"reported action before approval", "请修改代码。值班人上次说，动手前必须得到我的批准。", domain.WorkspaceWrite},
		{"historical action before approval", "请修改代码。动手前必须得到我的批准是上次的要求。", domain.WorkspaceWrite},
		{"unrelated conditional action before approval", "请修改代码。若需要发布，动手前必须得到我的批准。", domain.WorkspaceWrite},
		{"unrelated communication before approval", "请修改代码。发布通知前必须由我确认。", domain.WorkspaceWrite},
		{"approval already obtained", "请修改代码。动手前已经得到我的批准。", domain.WorkspaceWrite},
		{"coordinated edit", "请修复构建错误，并修改文件 README.md。", domain.WorkspaceWrite},
		{"coordinated edit with testing", "请整理交付说明，然后修改代码并运行测试。", domain.WorkspaceWrite},
		{"ordered edit and test in its own sentence", "请完成以下任务。先修改代码并运行测试。", domain.WorkspaceWrite},
		{"ordered inspection starts a write sequence", "请完成故障修复。先检查配置。然后修改代码。", domain.WorkspaceWrite},
		{"ordered inspection starts a request without a preface", "先检查配置，然后修改代码。", domain.WorkspaceWrite},
		{"explicit inspection starts a write sequence", "请检查配置。然后修改代码。", domain.WorkspaceWrite},
		{"inspection in a historical clause cannot start a write sequence", "请整理事故复盘。我们昨天回滚配置，先检查配置，然后修改代码。", domain.TextWork},
		{"reported inspection outcome cannot start a write sequence", "请整理事故复盘。先检查配置的尝试失败了。然后修改代码。", domain.TextWork},
		{"ordered inspection still honors later write approval", "请完成故障修复。先检查配置。然后修改代码，但等我确认后才能动手。", domain.TextWork},
		{"ordered edit and test is its own request", "先修改代码并运行测试。", domain.WorkspaceWrite},
		{"ordered edit and test describes a completed failure", "请整理复盘。先修改代码并运行测试都失败了。", domain.TextWork},
		{"ordered edit names a file subsection", "请完成以下任务。先修改文件 README.md 中的安装步骤。", domain.WorkspaceWrite},
		{"ordered edit names a quoted file subsection and purpose", "请完成以下任务。先修改文件 `README.md` 里的部署说明以检查命令。", domain.WorkspaceWrite},
		{"ordered edit names a file subsection followed by a result", "请整理事故复盘。先修改文件 README.md 内的安装步骤失败了。", domain.TextWork},
		{"ordered edit names a file subsection followed by a completed claim", "请整理事故复盘。先修改文件 README.md 内的安装步骤恢复了默认配置。", domain.TextWork},
		{"coordinated edit explicitly joins a preceding request", "请整理交付说明，并修改代码并运行测试。", domain.WorkspaceWrite},
		{"coordinated edit with a filename and testing", "请整理交付说明，然后修改文件 `配置并运行测试.yaml` 以及运行后端测试。", domain.WorkspaceWrite},
		{"linked directive edits two files", "请整理交付说明，然后修改文件 README.md 和 CHANGELOG.md。", domain.WorkspaceWrite},
		{"linked directive edits files then runs tests", "请整理交付说明，然后修改文件 `README.md`、修改说明.yaml 和 CHANGELOG.md，并运行测试。", domain.WorkspaceWrite},
		{"linked directive with a file list and a second action", "请整理交付说明，然后修改文件 README.md 和 CHANGELOG.md 并运行测试。", domain.WorkspaceWrite},
		{"linked edit file list reports a completed failure", "请整理延期说明，然后修改文件 README.md 和 CHANGELOG.md 都失败了。", domain.TextWork},
		{"parallel actions describing the current round", "请分析原因。这轮修改代码并运行测试。", domain.TextWork},
		{"parallel causal subject using an additive join", "请分析原因。这轮修改代码以及修改配置导致启动变慢。", domain.TextWork},
		{"coordinated edit and test report a causal result", "请分析原因。这轮修改代码并运行测试导致启动变慢。", domain.TextWork},
		{"coordinated edit and test report a completed failure", "请分析原因。这轮修改代码并运行测试都失败了。", domain.TextWork},
		{"confirmed coordinated edit", "我已确认方案。请修复构建错误，并且请修改文件 `sample.txt`。", domain.WorkspaceWrite},
		{"coordinated change in quoted text", "请修复构建错误，并引用‘修改文件 README.md’。", domain.TextWork},
		{"coordinated change as a description", "请修复构建错误，以及修改文件的风险需要核对。", domain.TextWork},
		{"coordinated change as a past incident", "请修复构建错误，并修改文件 README.md 又失败了。", domain.TextWork},
		{"coordinated edit under a draft limit", "请修复构建错误，并修改文件 README.md但这次只提交方案。", domain.TextWork},
		{"affirmative contrast", "请修改代码，但先核对默认值。", domain.WorkspaceWrite},
		{"quoted limit", "请修改代码，但‘这次只提交方案’是旧例。", domain.WorkspaceWrite},
		{"reported limit", "请修改代码，但值班人说，这次只提交方案。", domain.WorkspaceWrite},
	})
	t.Run("confirmed new authority", checkConfirmedComposedWrite)
	for _, tc := range []struct{ name, content string }{
		{"required publication keeps approval", "请修改代码并发布。若需要发布，动手前必须得到我的批准。"},
		{"current restriction after publication condition", "请修改代码。如果要发布通告，绝对不要写入文件，但本轮禁止修改工作区。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _, grant, _ := projectRootWriteFixture(t)
			api := libraryAPI(t, f)
			route := fixtureRouteSpec{Intent: routeproposal.NewWork, Need: routeproposal.WorkspaceWrite, Target: routeproposal.CurrentProjectRoot}
			path := filepath.Join(grant.Root, "sample.txt")
			if err := os.WriteFile(path, []byte(investigationSample), 0600); err != nil {
				t.Fatal(err)
			}
			result := readInvestigationChat(t, routeFixtureAPI(f, api, route), f.scope, "restricted-write", domain.MessageInput{Content: tc.content})
			if result.Task != nil || result.Decision == nil || result.Decision.SourceMessageID != result.Message.ID ||
				len(result.Decision.Question.Options) != 1 || result.Decision.Question.Options[0].Effect != "dismiss" ||
				result.Decision.Question.Options[0].GrantID != "" {
				t.Fatalf("current directory restriction did not prevent authorization: %+v", result)
			}
			if disk, err := os.ReadFile(path); err != nil || string(disk) != investigationSample {
				t.Fatalf("request changed the sample without directory authority: %q, %v", disk, err)
			}
		})
	}
}

func runChatComposesWorkspaceWriteLimits(t *testing.T, cases []writeLimitCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			operation := tc.operation
			if operation == "" {
				operation = domain.WorkspaceWrite
			}
			f := newFixtureWithRouter(t, fixedDirectoryRouter(operation), root)
			worker := f.member(t, "执行成员", domain.Permanent)
			if tc.operation == "" {
				if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{DefaultChatMemberID: &worker.ID}, key("held chat default")); err != nil {
					t.Fatal(err)
				}
			}
			grant := grantDirectoryForRoute(t, f, worker.ID, root, "current")
			api := libraryAPI(t, f)
			authorizeRoutePolicy(t, f)
			if err := os.WriteFile(filepath.Join(root, "sample.txt"), []byte(investigationSample), 0600); err != nil {
				t.Fatal(err)
			}
			result := readSettledInvestigationChat(t, f, api, f.scope, "request", domain.MessageInput{Content: tc.content})
			if tc.operation == "" {
				checkComposedWriteHold(t, f, api, worker.ID, grant, result)
				return
			}
			if result.Task == nil || result.Decision != nil {
				t.Fatalf("chat did not admit work: task=%t, decision=%t", result.Task != nil, result.Decision != nil)
			}
			path := channelAPI(result.Message.Scope) + "/tasks/" + string(result.Task.ID)
			task := libraryResponse[domain.TaskDetails](t, libraryRequest(t, api, http.MethodGet, path, "", "", nil), http.StatusOK)
			if task.Mandate == nil || task.Mandate.AuthorityKind != domain.PolicyAuthority || task.Mandate.OriginMessageID != result.Message.ID {
				t.Fatal("admitted task did not retain the chat policy mandate")
			}

			wantWrite := tc.operation == domain.WorkspaceWrite
			var wantGrants []domain.ID
			if tc.operation != domain.TextWork {
				wantGrants = []domain.ID{grant.ID}
			}
			if result.Task.WorkspaceWrite != wantWrite || task.WorkspaceWrite != wantWrite || !slices.Equal(task.Mandate.GrantIDs, wantGrants) {
				t.Errorf("chat workspace_write=%t, persisted workspace_write=%t, grant_count=%d, bound_directory=%t, want operation %s",
					result.Task.WorkspaceWrite, task.WorkspaceWrite, len(task.Mandate.GrantIDs), slices.Contains(task.Mandate.GrantIDs, grant.ID), tc.operation)
			}

			run := startOfflineTask(t, f, task.ID)
			const sample = "sample.txt"
			read, readErr := policyMCP[domain.ToolReadArtifactResult](t, api, run.request.MCPToken, domain.ToolReadArtifact,
				domain.ToolReadArtifactInput{ReadGrantID: grant.ID, Path: sample})
			if tc.operation == domain.TextWork {
				if !errors.Is(readErr, domain.Forbidden) || read.Text != nil {
					t.Errorf("text work accessed directory: got content=%t, error=%v", read.Text != nil, readErr)
				}
			} else if readErr != nil || read.Text == nil || *read.Text != investigationSample {
				t.Errorf("directory task could not read original fixture: %v", readErr)
			}

			replacement := "更新后的本地样本"
			_, writeErr := policyMCP[domain.ArtifactVersion](t, api, run.request.MCPToken, domain.ToolPublishArtifact,
				domain.ToolPublishInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "write-sample"},
					PublishInput: domain.PublishInput{Name: sample, Content: &replacement, WriteGrantID: grant.ID, WritePath: sample,
						ExpectedHash: key(investigationSample).PayloadSHA256}})
			bytes, err := os.ReadFile(filepath.Join(grant.Root, sample))
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("want=%s, workspace_write=%t, grant_count=%d, read=%t, write_error=%v, fixture=%q",
				tc.operation, task.WorkspaceWrite, len(task.Mandate.GrantIDs), read.Text != nil, writeErr, bytes)
			if wantWrite {
				if writeErr != nil || string(bytes) != replacement {
					t.Errorf("explicit directory write did not update fixture: %v, %q", writeErr, bytes)
				}
			} else if !errors.Is(writeErr, domain.Forbidden) || string(bytes) != investigationSample {
				t.Errorf("operation %s could write fixture: %v, %q", tc.operation, writeErr, bytes)
			}
		})
	}
}

func checkComposedWriteHold(t *testing.T, f fixture, api *http.Server, member domain.ID, grant domain.WorkspaceGrant, result domain.MessageResult) {
	t.Helper()
	if result.Task != nil || result.Decision != nil || !result.Message.WorkHold || result.Message.Route == nil ||
		result.Message.Route.Status != domain.MessageRouteResolved || len(result.Deliveries) != 1 || result.Deliveries[0].RecipientMemberID != member {
		t.Fatalf("paused work should reach the member as chat: %+v", result)
	}
	run := startOfflineTask(t, f, "")
	_, err := policyMCP[domain.MessageResult](t, api, run.request.MCPToken, domain.ToolCreateTask,
		domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "held-work"},
			Title: "修改样本", SourceMessageID: result.Message.ID, WorkspaceNeed: domain.WorkspaceWrite, GrantID: grant.ID})
	if !errors.Is(err, domain.Forbidden) {
		t.Fatalf("the chat member could admit the held request: %v", err)
	}
	replacement := "更新后的本地样本"
	_, err = policyMCP[domain.ArtifactVersion](t, api, run.request.MCPToken, domain.ToolPublishArtifact,
		domain.ToolPublishInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "held-write"},
			PublishInput: domain.PublishInput{Name: "sample.txt", Content: &replacement, WriteGrantID: grant.ID, WritePath: "sample.txt",
				ExpectedHash: key(investigationSample).PayloadSHA256}})
	if !errors.Is(err, domain.Forbidden) {
		t.Fatalf("the chat member could write the held sample: %v", err)
	}
	tasks, err := f.s.Tasks(f.ctx, result.Message.Scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 0 {
		t.Fatalf("held request created an executable task: %+v, %v", tasks.Items, err)
	}
	if disk, err := os.ReadFile(filepath.Join(grant.Root, "sample.txt")); err != nil || string(disk) != investigationSample {
		t.Fatalf("the held request changed the sample: %q, %v", disk, err)
	}
}

func checkConfirmedComposedWrite(t *testing.T) {
	f, _, grant, _ := projectRootWriteFixture(t)
	api := libraryAPI(t, f)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite}, key("disable automatic writes")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(grant.Root, "sample.txt")
	if err := os.WriteFile(path, []byte(investigationSample), 0600); err != nil {
		t.Fatal(err)
	}
	route := fixtureRouteSpec{Intent: routeproposal.NewWork, Need: routeproposal.WorkspaceWrite, Target: routeproposal.CurrentProjectRoot}
	held := f.routedMessage(t, domain.MessageInput{Content: "请修改代码。等我确认后再动手。"}, key("hold write"), route)
	if !held.Message.WorkHold || held.Task != nil || held.Decision != nil {
		t.Fatalf("the preliminary message did not hold the edit: %+v", held)
	}
	route.AcceptanceQuote = "样本改成确认值"
	approved := readInvestigationChat(t, routeFixtureAPI(f, api, route), f.scope, "confirm-write",
		domain.MessageInput{Content: "请开始执行并修改当前项目目录内的样本。验收：" + route.AcceptanceQuote, ReplyToMessageID: held.Message.ID})
	if approved.Task == nil || approved.Decision != nil {
		t.Fatalf("current, explicit confirmation did not admit work: %+v", approved)
	}
	task, err := f.s.Task(f.ctx, f.scope, approved.Task.ID)
	if err != nil || task.Mandate == nil || task.Mandate.AuthorityKind != domain.ExplicitAuthority ||
		task.Mandate.OriginMessageID != approved.Message.ID || !slices.Equal(task.Mandate.GrantIDs, []domain.ID{grant.ID}) {
		t.Fatalf("admission did not pin the current explicit grant: %+v, %v", task.Mandate, err)
	}
	run := startOfflineTask(t, f, task.ID)
	replacement := "确认值"
	version, err := policyMCP[domain.ArtifactVersion](t, api, run.request.MCPToken, domain.ToolPublishArtifact,
		domain.ToolPublishInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "confirmed-write"},
			PublishInput: domain.PublishInput{Name: "sample.txt", Content: &replacement, WriteGrantID: grant.ID, WritePath: "sample.txt",
				ExpectedHash: key(investigationSample).PayloadSHA256}})
	if err != nil || version.SourceOperationID == "" {
		t.Fatalf("confirmed write did not produce a receipt: %+v, %v", version, err)
	}
	if disk, err := os.ReadFile(path); err != nil || string(disk) != replacement {
		t.Fatalf("the current authorized edit did not reach disk: %q, %v", disk, err)
	}
}

func TestChatWriteAdmissionRespectsRequestedScope(t *testing.T) {
	const (
		path     = "example.go"
		original = "package before\n"
		updated  = "package after\n"
	)
	for _, tc := range []struct {
		name, content string
		write         bool
	}{
		{"review wording", "请修改代码示例，只在回复里展示，不要落盘。", false},
		{"example without a directory target", "请修改代码示例。", false},
		{"snippet without a directory target", "请修改代码片段。", false},
		{"quoted identifier in an example", "请修改代码示例 `calculate`。", false},
		{"reply-only limit on a file request", "请修改代码示例文件 `example.go`，只在回复里展示。", false},
		{"reply-only limit with an explicit deliverable", "请修改代码，但这次仅在回复中展示修改后的代码。", false},
		{"chat patch and preserve disk", "请修改代码。这轮只在聊天中贴出补丁，磁盘上的文件一律保持原样。", false},
		{"chat patch only", "请修改代码，但这轮仅在对话里给出补丁。", false},
		{"preserve disk only", "请修改代码。磁盘上的文件一律保持原样。", false},
		{"preserve workspace only", "请修改代码，但工作区保持不变。", false},
		{"preserve files with a leading action", "请修改代码，这轮请保持本地文件不变。", false},
		{"chat-only log instruction alongside an edit", "请修改代码。只在聊天里贴出测试日志。", true},
		{"historical preserve-disk rule", "请修改代码。磁盘上的文件一律保持原样是上次的要求。", true},
		{"reported chat-only patch", "请修改代码。值班人上次说，这轮只在聊天中贴出补丁。", true},
		{"no persist limit on a code request", "请修改代码，不要落盘。", false},
		{"deferred save of the requested edit", "请修改代码，先不要保存。", false},
		{"deferred save after inline contrast", "请修改代码但先别保存。", false},
		{"deferred save of changes", "请修改代码。先不要保存改动。", false},
		{"deferred save of unrelated logs", "请修改代码，先不要保存测试日志。", true},
		{"deferred save with an unrelated purpose", "请修改代码，先不要保存用于对照的截图。", true},
		{"deferred save under an unrelated condition", "请修改代码。如果需要发布通告，先别保存。", true},
		{"historical deferred save", "请修改代码。先不要保存，是上次的要求。", true},
		{"named example file", "请修改代码示例文件 `example.go`。", true},
		{"example with an explicit filename", "请修改代码示例 `example.go` 中的内容。", true},
		{"separate instruction to write an example", "请修改代码示例，把结果写入文件 `example.go`。", true},
		{"reply requested alongside an edit", "请修改代码，在回复里展示结果。", true},
		{"historical no-persist rule", "请修改代码。不要落盘是上次的要求。", true},
		{"historical reply-only rule", "请修改代码。只在回复里展示结果是上次的要求。", true},
		{"reported output restriction", "请修改代码。值班人说，只在回复里展示，不要落盘。", true},
		{"quoted output restriction", "请修改代码。旧例是‘只在回复里展示，不要落盘’。", true},
		{"quoted example file edit", "请整理交付说明。‘请修改代码示例文件’是上次的指令。", false},
		{"failed example file edit report", "请整理交付说明。修改代码示例文件 `example.go` 又失败了。", false},
		{"action synonym after request", "请修改代码。先不要动任何文件。", false},
		{"action synonym before request", "先别碰本地文件。请修改代码。", false},
		{"short temporary denial", "请修改代码。暂不动任何文件。", false},
		{"coordinated denial", "请修改代码，并且本轮不得实际触碰工作区文件。", false},
		{"object before temporary denial", "请修改代码，任何工作区文件都先别碰。", false},
		{"manner after denial", "请修改代码，但先不要按约定改动任何文件。", false},
		{"manner after approval hold", "请修改代码。等我确认后再按约定修改文件 README.md。", false},
		{"quoted contact restriction", "请修改代码。‘先不要动任何文件’是旧例。", true},
		{"reported contact restriction", "请修改代码。值班人上次说，先别碰任何文件。", true},
		{"historical contact restriction", "请修改代码。先不要动任何文件是上次的要求。", true},
		{"descriptive contact restriction", "请修改代码。不动任何文件也能完成复核。", true},
		{"contact restriction about a different object", "请修改代码。先别动排期。", true},
		{"manner after explicit requester", "请帮我按约定修改文件 README.md。", true},
		{"manner and timing after explicit requester", "请先照已确认的方案再修改文件 README.md。", true},
		{"manner with a possessive qualifier", "请帮我按照之前的约定修改文件 README.md。", true},
		{"manner before requester", "按约定请帮我修改文件 README.md。", true},
		{"manner in a coordinated request", "请整理交付说明，然后依照已定方案修改文件 README.md。", true},
		{"manner that refers to earlier edits", "请帮我根据上次修改文件 README.md 的记录整理说明。", false},
		{"manner before a discussion action", "请帮我按约定讨论修改文件 README.md 的风险。", false},
		{"manner in a coordinated incident report", "请整理交付说明，然后依照已定方案修改文件 README.md 又失败了。", false},
		{"manner inside a quote", "请整理交付说明。‘请帮我按约定修改文件 README.md’是旧指令。", false},
		{"manner in a conditional request", "请整理交付说明，如果方案通过，再按约定修改文件 README.md。", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			operation := domain.TextWork
			if tc.write {
				operation = domain.WorkspaceWrite
			}
			root := t.TempDir()
			f := newFixtureWithRouter(t, fixedDirectoryRouter(operation), root)
			api := libraryAPI(t, f)
			member := f.member(t, "配置负责人", domain.Permanent)
			grant := grantDirectoryForRoute(t, f, member.ID, root, "directory")
			policy, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true,
				AllowPreparation: true, AllowAutoText: true, AllowWorkspaceChanges: true}, key("write policy"))
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(grant.Root, path)
			if err := os.WriteFile(file, []byte(original), 0600); err != nil {
				t.Fatal(err)
			}

			channel := channelAPI(f.scope)
			post := libraryRequest(t, api, http.MethodPost, channel+"/messages", "chat-request", "",
				domain.MessageInput{Content: tc.content})
			sent := libraryResponse[domain.MessageResult](t, post, http.StatusCreated)
			sent, err = f.completeFixtureRoute(f.ctx, sent)
			if err != nil {
				t.Fatal(err)
			}
			if sent.Message.Content != tc.content || sent.Task == nil || sent.Decision != nil {
				t.Fatalf("expected the original message and a policy-admitted task for %q: task=%t decision=%t", tc.content, sent.Task != nil, sent.Decision != nil)
			}
			work := libraryResponse[domain.TaskDetails](t, libraryRequest(t, api, http.MethodGet, channel+"/tasks/"+string(sent.Task.ID), "", "", nil), http.StatusOK)
			if work.Mandate == nil || work.Assignment == nil || work.Mandate.OriginMessageID != sent.Message.ID ||
				work.Mandate.AuthorityKind != domain.PolicyAuthority || work.Mandate.PolicyRevision != policy.Revision || work.Assignment.MemberID != member.ID {
				t.Fatalf("task did not pin its message, policy, and assignee: %+v", work)
			}
			var wantGrants []domain.ID
			if tc.write {
				wantGrants = []domain.ID{grant.ID}
			}
			t.Logf("HTTP %d, workspace_write=%t, mandate grants=%d", post.Code, work.WorkspaceWrite, len(work.Mandate.GrantIDs))
			if sent.Task.WorkspaceWrite != tc.write || work.WorkspaceWrite != tc.write || !slices.Equal(work.Mandate.GrantIDs, wantGrants) {
				t.Errorf("unexpected workspace write authority for %q; want workspace_write=%t with %d pinned grants", tc.content, tc.write, len(wantGrants))
			}

			run := startOfflineTask(t, f, work.ID)
			replacement := updated
			version, err := policyMCP[domain.ArtifactVersion](t, api, run.request.MCPToken, domain.ToolPublishArtifact,
				domain.ToolPublishInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "fixture-write"},
					PublishInput: domain.PublishInput{Name: path, Content: &replacement, WriteGrantID: grant.ID, WritePath: path,
						ExpectedHash: key(original).PayloadSHA256}})
			var operations []domain.WorkspaceOperation
			if dbErr := f.db.View(f.ctx, func(r domain.Reader) error {
				var loadErr error
				operations, loadErr = r.Operations(run.identity.TurnID)
				return loadErr
			}); dbErr != nil {
				t.Fatal(dbErr)
			}
			wantContent := original
			if tc.write {
				if err != nil || len(operations) != 1 || operations[0].Path != path || operations[0].Outcome != domain.OperationDone ||
					version.SourceOperationID == "" || version.SourceOperationID != operations[0].ID {
					t.Errorf("authorized edit lacked a completed workspace operation: operations=%+v, error=%v", operations, err)
				}
				wantContent = updated
			} else if !errors.Is(err, domain.Forbidden) || len(operations) != 0 {
				t.Errorf("text task should be denied at the directory boundary: operations=%+v, error=%v", operations, err)
			}
			disk, err := os.ReadFile(file)
			if err != nil || string(disk) != wantContent {
				t.Errorf("%s = %q, want %q: %v", path, disk, wantContent, err)
			}
			t.Logf("workspace operations=%d, %s=%q", len(operations), path, disk)
		})
	}
}
