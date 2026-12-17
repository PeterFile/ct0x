package platform

import (
	"regexp"
	"strings"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

const gitAction = `(?:提交|暂存|推送)`
const gitChanges = `(?:(?:本次|当前|这些|刚才)的?)?(?:代码|改动|修改|变更)`
const gitDestination = `(?:到|至)\s*(?:origin(?:/\S+)?|(?:远程|远端)(?:仓库)?|(?:git\s*)?(?:代码)?仓库|.{0,64}分支)吧?$`

var gitMutation = regexp.MustCompile(`\bgit\s+(?:-\S+\s+)*(?:add|am|apply|checkout|cherry-pick|clean|commit|fetch|gc|init|merge|mv|pull|push|rebase|reset|restore|revert|rm|switch|update-ref|(?:branch|tag)\s+(?:-+[dfm]|[a-z0-9_])\S*|worktree\s+(?:add|lock|move|prune|remove|repair|unlock))\b` +
	`|(?:切换|切到|新建|创建|删除|合并|合入|重命名|切回|变基).{0,64}分支` +
	`|(?:^` + currentWorkPrefix + `(?:帮我)?(?:检查后|再)?|` + gitChanges + `|\bgit\s*)` + gitAction + `(?:一下|吧)?$` +
	`|(?:^|[^未已])` + gitAction + `(?:一下)?\s*(?:` + gitChanges + `(?:吧|并推送)?$|(?:` + gitChanges + `)?` + gitDestination + `)` +
	`|^(?:please\s+)?(?:commit|push|rebase)\b`)

var gitReadOnly = regexp.MustCompile(`不要|不用|不必|暂不|不允许|不(?:提交|切换|推送|暂存)|(?:^|先|请)别|无需|禁止|如何|怎么|是否|讨论|解释|^(?:请)?(?:只|仅)?(?:查看|查询|看看|核对)|\b(?:explain|inspect|show|without|never|don't|do not)\b`)

func sharedGitRequest(m domain.Message) bool {
	if m.TaskID != "" || m.SubareaID != "" || m.SourceKind != domain.SourceUser || m.SenderID != domain.LocalUser {
		return false
	}
	m.Content = strings.ReplaceAll(m.Content, "`", "")
	return messageWorkIntent(m) == workPossible && currentWorkClause(m.Content, func(clause string) bool {
		return !gitReadOnly.MatchString(clause) && gitMutation.MatchString(clause)
	})
}

func sharedGitBatch(r domain.Reader, batch []domain.Wakeup, trigger domain.Message) (bool, error) {
	if sharedGitRequest(trigger) {
		return true, nil
	}
	for _, w := range batch[1:] {
		delivery, err := r.Delivery(w.Scope, w.DeliveryID)
		if err != nil {
			return false, err
		}
		message, err := r.Message(w.Scope, delivery.MessageID)
		if err != nil {
			return false, err
		}
		if sharedGitRequest(message) {
			return true, nil
		}
	}
	return false, nil
}

type gitDirectory struct {
	path, key string
	err       error
}

func (g gitDirectory) claim(roots []domain.TurnExecutionRoot) []domain.TurnExecutionRoot {
	if g.err != nil || g.key == "" || g.key == roots[0].ResourceKey {
		return roots
	}
	root := roots[0]
	root.SourceRootID, root.ResolvedRoot, root.ResourceKey = "", g.path, g.key
	return append(roots, root)
}

func projectGitDirectory(path string) *gitDirectory {
	common, err := workspacefs.ProjectGitCommon(path)
	if err != nil || common == "" {
		return &gitDirectory{err: err}
	}
	path, key, _, err := workspacefs.ResolveRoot(common)
	return &gitDirectory{path: path, key: key, err: err}
}

func (g *gitDirectory) verify(path string) error {
	if g == nil {
		return nil
	}
	if g.err == nil {
		current := projectGitDirectory(path)
		if current.err == nil && current.path == g.path && current.key == g.key {
			return nil
		}
	}
	return domain.Problem{Code: domain.PreconditionFailed, Message: "无法核对 Git 共享目录，未启动本轮操作"}
}
