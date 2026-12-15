package platform_test

import (
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestChatRunsInCurrentProjectWithoutApproval(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	owner := f.member(t, "小李", domain.Permanent)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "把标题改短一点", RecipientMemberIDs: []domain.ID{owner.ID}}, key("chat"))
	req := nextRun(t, f.p)
	if req.CWD != root || strings.Contains(req.SystemPrompt, "普通聊天不能直接读写项目") {
		t.Fatalf("聊天执行目录不符，项目 %s，实际 %s", root, req.CWD)
	}
}

func TestTaskRunsInPrivateProjectCopyWithoutApproval(t *testing.T) {
	f := newAnswerWorkspace(t, false)
	run := f.next(t)
	defer close(run.release)
	if run.request.CWD == "" || run.request.CWD == f.root || strings.Contains(run.request.Prompt, "write_grant_id") {
		t.Fatalf("执行目录或权限参数错误 %q", run.request.CWD)
	}
	if run.identity.MemberID != f.owner.ID || run.identity.TaskID != f.task.ID {
		t.Fatal("执行归属不匹配")
	}
	pending, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(pending.Items) != 0 {
		t.Fatalf("意外的审批 %v %v", pending, err)
	}
}

func TestProjectPermissionsAreNotWorkspaceEndpoints(t *testing.T) {
	f := newFixture(t)
	api := libraryAPI(t, f)
	for _, path := range []string{"/workspace-grants", "/policy/preview"} {
		res := libraryRequest(t, api, "POST", channelAPI(f.scope)+path, "legacy", "", map[string]any{})
		if res.Code != 404 {
			t.Errorf("旧接口 %s 返回 %d", path, res.Code)
		}
	}
	for _, field := range []string{"allow_workspace_changes", "network_mode", "tier", "investigation"} {
		res := libraryRequest(t, api, "PUT", channelAPI(f.scope)+"/policy", field, "", map[string]any{field: true})
		if res.Code != 400 {
			t.Errorf("旧策略 %s 返回 %d", field, res.Code)
		}
	}
}
