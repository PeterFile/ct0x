package httpapi

import (
	"context"
	"net/http"
	"testing"

	"agentworkspace/internal/domain"
)

type promptAPI struct{ domain.Service }

func (promptAPI) SendMessage(context.Context, domain.Scope, domain.MessageInput, domain.Mutation) (domain.MessageResult, error) {
	return domain.MessageResult{}, nil
}
func (promptAPI) CreateTask(context.Context, domain.Scope, domain.TaskInput, domain.Mutation) (domain.Task, error) {
	return domain.Task{}, nil
}
func (promptAPI) CreateSubarea(context.Context, domain.Scope, domain.SubareaInput, domain.Mutation) (domain.Task, error) {
	return domain.Task{}, nil
}
func (promptAPI) AddWorkInput(context.Context, domain.Scope, domain.ID, domain.WorkInput, domain.Mutation) (domain.TaskWorkInput, error) {
	return domain.TaskWorkInput{}, nil
}

func TestPromptPublicationRequiresLocalWorkbench(t *testing.T) {
	server := serverFor(t, promptAPI{}, DefaultAddress)
	base := "/api/v1/projects/p/channels/c"
	origin := "http://" + server.Addr
	for _, tc := range []struct{ path, body string }{
		{"/messages", `{"content":"请推送"}`},
		{"/messages", `{"content":"修复后建 PR","recipient_member_ids":["m"]}`},
		{"/messages", `{"content":"请推送\n\n[说明](/api/v1/projects/p/channels/c/attachments/file/content)","attachment_ids":["file"]}`},
		{"/tasks", `{"title":"请推送"}`},
		{"/tasks", `{"title":"修改代码","description":"完成后推送"}`},
		{"/subareas", `{"title":"提 PR"}`},
		{"/subareas", `{"title":"修复","requirement":"open a PR"}`},
		{"/tasks/task/work-inputs", `{"content":"Please push these changes."}`},
		{"/tasks/task/work-inputs", `{"content":"修复","constraint":"建 PR"}`},
	} {
		for _, header := range []http.Header{
			{},
			{"Authorization": {"Bearer member"}, "Origin": {origin}},
			{"Authorization": {""}, "Origin": {origin}},
			{"Authorization": {"invalid", "Bearer member"}, "Origin": {origin}},
			{"Origin": {origin, origin}},
			{"Origin": {"https://other.example"}},
			{"Origin": {origin}, "Forwarded": {"for=127.0.0.1"}},
			{"Origin": {origin}, "X-Forwarded-Host": {"127.0.0.1"}},
			{"Origin": {origin}, "Proxy-Authorization": {"invalid"}},
		} {
			header.Set("Idempotency-Key", "request")
			if res := callHTTP(t, server, http.MethodPost, base+tc.path, tc.body, header); res.Code != http.StatusForbidden {
				t.Fatalf("%s %s allowed with untrusted source: %d", tc.path, tc.body, res.Code)
			}
		}
		if res := callHTTP(t, server, http.MethodPost, base+tc.path, tc.body, http.Header{"Origin": {origin}, "Idempotency-Key": {"request"}}); res.Code != http.StatusCreated {
			t.Fatalf("%s blocked for local workbench: %d %s", tc.path, res.Code, res.Body)
		}
	}
	for _, body := range []string{`{"content":"查看改动"}`, `{"content":"How do I push these changes?"}`, `{"content":"修复推送通知"}`} {
		if res := callHTTP(t, server, http.MethodPost, base+"/messages", body, http.Header{"Idempotency-Key": {"request"}}); res.Code != http.StatusCreated {
			t.Fatalf("ordinary message blocked: %d %s", res.Code, res.Body)
		}
	}
}
