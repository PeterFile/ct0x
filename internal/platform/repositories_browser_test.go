package platform_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
)

func TestProjectRepositoriesBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_REPOSITORIES_E2E") != "1" {
		t.Skip("设置 AW_RUN_REPOSITORIES_E2E=1 运行仓库设置检查")
	}
	t.Setenv("TMPDIR", "/tmp")
	root := directProjectRoot(t)
	repo := repositoryFixture(t, root, "#!/bin/sh\nprintf '初始化示例\\n'\ntouch NOT_EXECUTED\n")
	f := newFixture(t)
	if _, err := f.s.UpdateProject(f.ctx, f.scope.ProjectID, domain.ScopeUpdate{Description: &repo.root}, key("sample-directory")); err != nil {
		t.Fatal(err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_REPOSITORIES_EVIDENCE"), "repositories")
	repos, err := f.s.ProjectRepositories(f.ctx, f.scope.ProjectID)
	if err != nil || len(repos) != 0 {
		t.Fatalf("移除后仍绑定仓库: %+v %v", repos, err)
	}
	if _, err := os.Stat(filepath.Join(root, domain.DefaultRepositorySetupPath)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "NOT_EXECUTED")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("预览执行了脚本")
	}
}
