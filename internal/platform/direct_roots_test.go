package platform_test

import (
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestDirectChatProtectsRegisteredRoots(t *testing.T) {
	f := newDirectFixture(t, false, nil)
	root := repositoryFixture(t, directProjectRoot(t), "")
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "数据表", RootPath: root.root}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	extra := repositoryFixture(t, directProjectRoot(t), "")
	repo, err := f.s.AddProjectRepository(f.ctx, project.ID, domain.ProjectRepositoryInput{Name: "参考数据", RootPath: extra.root}, key("extra"))
	if err != nil {
		t.Fatal(err)
	}
	bot := f.documentBot(t, "小禾")
	for _, id := range []domain.ID{"", project.ID} {
		c := f.directChat(t, bot, id, "核对"+string(id))
		f.directSend(t, c.ID, "你好"+string(id))
		req := nextRun(t, f.p)
		f.directState(t, c.ID, domain.RunSucceeded)
		if req.Boundary == nil || len(req.Boundary.WritableRoots) != 0 || len(req.Boundary.ReadOnlyRoots) != 0 {
			t.Fatal("普通私聊不应获得项目读写授权")
		}
		for _, path := range []string{project.RootPath, repo.RootPath, repo.GitCommonPath} {
			if path == "" || !slices.Contains(req.Boundary.ProtectedHomes, path) || strings.Contains(req.Prompt, path) {
				t.Fatal("私聊缺少已登记项目或仓库保护，或向模型泄露了其路径")
			}
		}
	}
}
