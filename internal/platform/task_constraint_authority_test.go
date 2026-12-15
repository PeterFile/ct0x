package platform_test

import (
	"net/http"

	"testing"

	"agentworkspace/internal/domain"
)

func ordinaryChatWriteTask(t *testing.T, f fixture, api *http.Server) (domain.Scope, domain.TaskDetails, domain.ProjectRoot) {
	t.Helper()
	worker := f.member(t, "执行成员", domain.Permanent)
	task, root := f.authorizeWrite(t, worker, "")
	detail, err := f.s.Task(f.ctx, f.scope, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	return f.scope, detail, root
}
