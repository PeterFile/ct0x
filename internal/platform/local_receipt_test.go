package platform_test

import (
	"net/http"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestLocalWriteReceipts(t *testing.T) {
	f := newFixture(t)
	server := libraryAPI(t, f)
	projectPath := "/api/v1/projects"
	messagePath := projectPath + "/" + string(f.scope.ProjectID) + "/channels/" + string(f.scope.ChannelID) + "/messages"
	project := domain.ProjectInput{Name: "按原请求创建", Description: "不返回项目简介", CreateDefaultChannel: true}
	message := domain.MessageInput{Content: "按原请求发送"}
	check := func(path, key, actor string, body any, status int) {
		t.Helper()
		w := libraryRequest(t, server, "POST", path+"/receipt", key, actor, body)
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), project.Description) {
			t.Errorf("%s 核对回执得到 %d，期望 %d", path, w.Code, status)
		}
	}
	for path, body := range map[string]any{projectPath: project, messagePath: message} {
		check(path, "lost", "", body, http.StatusNotFound)
		check(path, "", "", body, http.StatusBadRequest)
		check(path, "lost", "member", body, http.StatusForbidden)
	}
	created := libraryResponse[domain.Project](t, libraryRequest(t, server, "POST", projectPath, "lost", "", project), 201)
	sent := libraryResponse[domain.MessageResult](t, libraryRequest(t, server, "POST", messagePath, "lost", "", message), 201)
	for range 2 {
		check(projectPath, "lost", "", project, http.StatusOK)
		found := libraryResponse[domain.Project](t, libraryRequest(t, server, "POST", projectPath+"/receipt", "lost", "", project), 200)
		if found.ID != created.ID || found.DefaultChannelID != created.DefaultChannelID || found.Name != project.Name {
			t.Fatal("未返回原项目或默认频道")
		}
		foundMessage := libraryResponse[domain.MessageResult](t, libraryRequest(t, server, "POST", messagePath+"/receipt", "lost", "", message), 200)
		if foundMessage.Message.ID != sent.Message.ID || foundMessage.Message.Content != message.Content || foundMessage.Message.Scope != f.scope {
			t.Fatal("未返回原消息和原范围")
		}
	}
	check(projectPath, "lost", "", domain.ProjectInput{Name: "不同名称"}, http.StatusConflict)
	check(messagePath, "lost", "", domain.MessageInput{Content: "不同内容"}, http.StatusConflict)
	check(messagePath, "lost", "member", message, http.StatusForbidden)
	tasksPath := strings.TrimSuffix(messagePath, "/messages") + "/tasks"
	task := domain.TaskInput{Title: "待安排的任务", Description: "不返回任务描述"}
	createdTask := libraryResponse[domain.Task](t, libraryRequest(t, server, "POST", tasksPath, "task", "", task), 201)
	foundTask := libraryResponse[domain.Task](t, libraryRequest(t, server, "POST", tasksPath+"/receipt", "task", "", task), 200)
	if createdTask.ID != foundTask.ID || foundTask.Description != "" || foundTask.Title != task.Title {
		t.Fatal("任务回执应返回原任务，省略任务描述")
	}
	db, err := f.openFixtureWriter()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, query := range []string{"SELECT COUNT(*) FROM projects WHERE name='按原请求创建'", "SELECT COUNT(*) FROM messages WHERE content='按原请求发送'"} {
		var count int
		if err := db.QueryRow(query).Scan(&count); err != nil || count != 1 {
			t.Fatalf("核对后副作用应恰好一次，得到 %d，错误 %v", count, err)
		}
	}
	if _, err := f.s.UpdateProject(f.ctx, f.scope.ProjectID, domain.ScopeUpdate{Archived: new(true)}, key("archive")); err != nil {
		t.Fatal(err)
	}
	check(messagePath, "lost", "", message, http.StatusConflict)
}
