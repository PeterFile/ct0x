package platform_test

import (
	"fmt"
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
		original := storedSourceMessage(t, f, domain.MessageInput{Content: "核对旧版导出"}, key("source "+suffix))
		confirmation := storedSourceMessage(t, f, domain.MessageInput{Content: "确认保留旧版表头", ReplyToMessageID: original.ID}, key("confirm "+suffix))
		return original, confirmation
	}
	localOriginal, localConfirmation := messages(f, "local")
	foreignOriginal, foreignConfirmation := messages(foreign, "foreign")
	other, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "另一个导出任务", Requirement: "核对导出"}, key("other task"))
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
	input.Decision = strings.Repeat("保留旧版表头", 500)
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
	retirement := storedSourceMessage(t, f, domain.MessageInput{Content: "停用初版。", ReplyToMessageID: localOriginal.ID}, key("retire message"))
	retire.RetirementMessageID = retirement.ID
	retire.ReplacementVersion = "v2 token=fixture-hidden-secret"
	retired := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, server, "POST", retirePath, "retire", "", retire), 200)
	list := libraryResponse[domain.Page[domain.ProjectExperience]](t, libraryRequest(t, server, "GET", path, "", "", nil), 200)
	if len(list.Items) != 1 || list.Items[0].ExperienceInput != input || list.Items[0].Retirement == nil || *list.Items[0].Retirement != retire {
		t.Fatal("保存后丢失了原始来源或停用依据")
	}
	readHistory := func(args string) domain.HistoryRecord {
		t.Helper()
		page := toolResponse[domain.Page[domain.HistoryRecord]](t, c.tool(coordinator, domain.MemberMCPPath, "read_history", args))
		if len(page.Items) != 1 {
			t.Fatalf("检索应命中一条记录，实际 %d 条", len(page.Items))
		}
		return page.Items[0]
	}
	hit := readHistory(`{"kind":"experience","query":"旧版表头"}`)
	if !hit.Truncated || hit.ID != item.ID || hit.ReportID != report.ID || hit.OriginalMessageID != localOriginal.ID {
		t.Fatal("长经验预览丢失来源")
	}
	if hit.ConfirmationMessageID != localConfirmation.ID || hit.RetiredAt == nil || retired.RetiredAt == nil || !hit.RetiredAt.Equal(*retired.RetiredAt) ||
		hit.RetirementMessageID != retirement.ID || hit.RetirementTaskID != retire.TaskID || hit.RetirementReportID != retire.ReportID {
		t.Fatal("长经验预览未保留确认消息、停用时间和停用依据")
	}
	exact := readHistory(fmt.Sprintf(`{"source_id":%q}`, hit.SourceID))
	if exact.Truncated || exact.ConfirmationMessageID != hit.ConfirmationMessageID || exact.RetirementMessageID != hit.RetirementMessageID ||
		!exact.Redacted || strings.Contains(exact.Content, "fixture-hidden-secret") || !strings.Contains(exact.Content, "v2") {
		t.Fatal("经验回读丢失依据或未脱敏")
	}
	if readHistory(fmt.Sprintf(`{"message_id":%q}`, hit.ConfirmationMessageID)).Content != localConfirmation.Content ||
		readHistory(fmt.Sprintf(`{"message_id":%q}`, hit.RetirementMessageID)).Content != retirement.Content ||
		readHistory(fmt.Sprintf(`{"source_id":"report:%s"}`, hit.RetirementReportID)).Content != report.Report {
		t.Fatal("无法从命中记录回读确认、停用决定和报告原文")
	}
	if got := libraryRequest(t, server, "POST", path+"/"+string(item.ID)+"/share", "denied-share", "",
		domain.ShareExperienceInput{RecipientMemberID: c.child.ID}); got.Code != http.StatusForbidden {
		t.Fatalf("sharing report with non-coordinator returned HTTP %d", got.Code)
	}
	result := toolResponse[domain.Page[domain.HistoryRecord]](t, c.tool(coordinator, domain.MemberMCPPath, "read_history", `{"kind":"report","query":"初版表头"}`))
	if len(result.Items) != 1 || result.Items[0].ID != report.ID || result.Items[0].TaskID != report.TaskID || result.Items[0].Content != report.Report {
		t.Fatal("report source missing in channel history")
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
