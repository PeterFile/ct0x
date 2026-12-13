package platform_test

import (
	"net/http"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestProjectExperienceUsesScopedMessagesAndReports(t *testing.T) {
	c := collaborationSetup(t, false)
	owner := c.next(t)
	defer close(owner.release)
	f, server, path := c.fixture, c.server, experiencePath(c.fixture)
	report := response[domain.WorkReport](t, c.request("POST", c.path()+"/handbacks", `{"report":"请沿用初版表头"}`, "report", ""), 201)
	coordinator := c.next(t)
	defer close(coordinator.release)
	foreign := f
	foreign.scope = f.fixtureChannel(t, "另一导出频道", "foreign channel")
	messages := func(f fixture, suffix string) (domain.Message, domain.Message) {
		original := storedVerificationSource(t, f, domain.MessageInput{Content: "核对旧版导出"}, key("source "+suffix))
		confirmation := storedVerificationSource(t, f, domain.MessageInput{Content: "确认保留旧版表头", ReplyToMessageID: original.ID}, key("confirm "+suffix))
		return original, confirmation
	}
	localOriginal, localConfirmation := messages(f, "local")
	foreignOriginal, foreignConfirmation := messages(foreign, "foreign")
	other, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "另一个导出任务", Acceptance: "核对导出"}, key("other task"))
	if err != nil {
		t.Fatal(err)
	}
	reportURL := c.path() + "/reports/" + string(report.ID)
	read := libraryResponse[domain.WorkReport](t, libraryRequest(t, server, "GET", reportURL, "", "", nil), 200)
	if read.ID != report.ID || read.TaskID != c.task.ID || read.Report != "请沿用初版表头" {
		t.Fatalf("report detail lost its source: %+v", read)
	}
	for _, bad := range []string{
		strings.Replace(reportURL, string(c.task.ID), string(other.ID), 1),
		strings.Replace(reportURL, string(f.scope.ChannelID), string(foreign.scope.ChannelID), 1),
	} {
		if reply := libraryRequest(t, server, "GET", bad, "", "", nil); reply.Code != http.StatusNotFound {
			t.Fatalf("out-of-scope report read returned HTTP %d", reply.Code)
		}
	}
	input := experienceInput(localOriginal, localConfirmation, "本频道导出经验")
	input.ReportID = report.ID
	if reply := libraryRequest(t, server, "POST", path, "missing-task", "", input); reply.Code != http.StatusBadRequest {
		t.Fatalf("report without a task returned HTTP %d", reply.Code)
	}
	input.TaskID = other.ID
	if reply := libraryRequest(t, server, "POST", path, "wrong-task", "", input); reply.Code != http.StatusNotFound {
		t.Fatalf("report from a different task returned HTTP %d", reply.Code)
	}
	input.TaskID = c.task.ID
	item := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, server, "POST", path, "save", "", input), 201)
	if item.ExperienceInput != input {
		t.Fatalf("experience lost the report source: %+v", item)
	}
	retirePath := path + "/" + string(item.ID) + "/retire"
	retire := domain.RetireExperienceInput{RetirementMessageID: foreignConfirmation.ID, TaskID: c.task.ID, ReportID: report.ID}
	if reply := libraryRequest(t, server, "POST", retirePath, "foreign-retirement", "", retire); reply.Code != http.StatusNotFound {
		t.Fatalf("foreign retirement returned HTTP %d", reply.Code)
	}
	retire.RetirementMessageID = storedVerificationSource(t, f, domain.MessageInput{Content: "停用初版。", ReplyToMessageID: localOriginal.ID}, key("retire message")).ID
	libraryResponse[domain.ProjectExperience](t, libraryRequest(t, server, "POST", retirePath, "retire", "", retire), 200)
	list := libraryResponse[domain.Page[domain.ProjectExperience]](t, libraryRequest(t, server, "GET", path, "", "", nil), 200)
	if len(list.Items) != 1 || list.Items[0].ExperienceInput != input || list.Items[0].Retirement == nil || *list.Items[0].Retirement != retire {
		t.Fatalf("retired experience lost the exact reports: %+v", list.Items)
	}
	coordinatorSearch := toolResponse[domain.Page[domain.ProjectExperience]](t, c.tool(coordinator, domain.MemberMCPPath, "search_project_experiences", "{}"))
	if len(coordinatorSearch.Items) != 1 || coordinatorSearch.Items[0].ReportID != report.ID {
		t.Fatalf("coordinator cannot read own report reference: %+v", coordinatorSearch)
	}
	if got := libraryRequest(t, server, "POST", path+"/"+string(item.ID)+"/share", "denied-share", "",
		domain.ShareExperienceInput{RecipientMemberID: c.child.ID}); got.Code != http.StatusForbidden {
		t.Fatalf("sharing report with non-coordinator returned HTTP %d", got.Code)
	}
	tools := c.coordinator.MemberInput
	tools.Tools = []domain.ToolName{domain.ToolSendMessage, domain.ToolRecordExperience, domain.ToolSearchExperiences, domain.ToolReadTaskProgress}
	if _, err := f.s.SaveMember(f.ctx, f.scope, c.coordinator.ID, tools, key("allow references")); err != nil {
		t.Fatal(err)
	}
	proposal := domain.ToolRecordExperienceInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "propose-with-report"},
		OriginalMessageID: localOriginal.ID, Problem: "核对导出", Decision: "保留原列顺序", Component: "CSV", ApplicableVersion: "v1",
		TaskID: c.task.ID, ReportID: report.ID}
	proposed := libraryRequest(t, server, "POST", domain.MemberMCPPath, "", coordinator.request.MCPToken, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": domain.ToolRecordExperience, "arguments": proposal},
	})
	pending := pendingExperienceConfirmation(t, proposed, localOriginal, proposal)
	if pending.Question.Experience.Candidate.ReportID != report.ID {
		t.Fatal("proposal lost its report reference")
	}
	tools.Tools = tools.Tools[:3]
	if _, err := f.s.SaveMember(f.ctx, f.scope, c.coordinator.ID, tools, key("revoke report access")); err != nil {
		t.Fatal(err)
	}
	if got := libraryRequest(t, server, "POST", experienceConfirmationAnswerPath(pending.ID), "stale-confirmation", "",
		domain.AnswerInput{Version: pending.Version, OptionIndex: new(int)}); got.Code != http.StatusForbidden {
		t.Fatalf("report access was revoked before confirmation, got HTTP %d: %s", got.Code, got.Body)
	}
	hidden := toolResponse[domain.Page[domain.ProjectExperience]](t, c.tool(coordinator, domain.MemberMCPPath, "search_project_experiences", "{}"))
	if len(hidden.Items) != 0 {
		t.Fatalf("report reference remained visible after revocation: %+v", hidden.Items)
	}
	t.Run("message authority", func(t *testing.T) {
		for _, entry := range []struct {
			id                     string
			original, confirmation domain.Message
		}{
			{"foreign-original", foreignOriginal, localConfirmation},
			{"foreign-confirmation", localOriginal, foreignConfirmation},
		} {
			input := experienceInput(localOriginal, localConfirmation, "跨频道来源")
			input.OriginalMessageID, input.ConfirmationMessageID = entry.original.ID, entry.confirmation.ID
			reply := libraryRequest(t, server, http.MethodPost, path, entry.id, "", input)
			problem := libraryResponse[struct{ Error domain.Problem }](t, reply, http.StatusNotFound).Error
			if problem.Code != domain.NotFound || !strings.Contains(problem.Message, "当前频道") {
				t.Fatalf("source error %+v", problem)
			}
		}
	})
}
