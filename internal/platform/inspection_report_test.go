package platform_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

const inspectionReportPath = "/api/v1/me/look-around/inspections/"

func readInspectionReport(t *testing.T, api *http.Server, id domain.ID) domain.InspectionReport {
	t.Helper()
	res := libraryRequest(t, api, http.MethodGet, inspectionReportPath+string(id), "", "", nil)
	report := libraryResponse[domain.InspectionReport](t, res, http.StatusOK)
	if res.Header().Get("Cache-Control") != "no-store" || report.Inspection.ID != id || report.Suggestions == nil {
		t.Fatalf("巡检结果响应异常 %+v", report)
	}
	return report
}

func TestInspectionReportFollowsDiscoveriesAndOriginalGrant(t *testing.T) {
	f, _, target := inspectionFixture(t, "")
	api := libraryAPI(t, f)
	task := inspectionTask(t, f, "核对导出权限")
	first, err := f.s.GrantInspection(f.ctx, target, key("grant-a"))
	if err != nil {
		t.Fatal(err)
	}
	initial := inspectOnce(t, f, first, "initial")
	item := inspectionSuggestions(t, f, "", 1)[0]
	bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "助手乙", ProviderID: target.ProviderID, Role: "巡检", Model: &target.Model}, key("bot-b"))
	if err != nil {
		t.Fatal(err)
	}
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: bot.ID}, key("member-b"))
	if err != nil {
		t.Fatal(err)
	}
	other := target
	other.BotID, other.MemberID = bot.ID, member.ID
	second, err := f.s.GrantInspection(f.ctx, other, key("grant-b"))
	if err != nil {
		t.Fatal(err)
	}
	next := inspectOnce(t, f, second, "repeat")
	discovered := func() domain.Suggestion {
		t.Helper()
		report := readInspectionReport(t, api, next.ID)
		run := report.Inspection
		if run.InspectionTarget != other || run.GrantID != second.ID || run.Found != 1 || run.Added != 0 ||
			run.ActualUSD == nil || *run.ActualUSD != .01 || len(report.Suggestions) != 1 {
			t.Fatalf("重复发现结果异常 %+v", report)
		}
		got := report.Suggestions[0]
		if got.ID != item.ID || got.InspectionTarget != target || got.FirstInspectionID != initial.ID || got.OriginalGrantID != first.ID {
			t.Fatalf("首次发现信息丢失 %+v", got)
		}
		return got
	}
	if got := discovered(); got.SeenCount != 2 || got.Title != item.Title || got.Evidence.TaskID != task.ID || got.InspectionID != initial.ID {
		t.Fatal(got)
	}
	until := time.Now().UTC().Add(time.Hour)
	deferred, err := f.s.ReviewSuggestion(f.ctx, item.ID, domain.SuggestionAction{Action: "defer", Version: item.Version, Until: &until}, key("defer"))
	if err != nil {
		t.Fatal(err)
	}
	if got := discovered(); got.Status != domain.SuggestionDeferred || got.Until == nil || !got.Until.Equal(until) || got.Version != deferred.Version {
		t.Fatal(got)
	}
	var expired domain.InspectionReport
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		var err error
		expired, err = r.InspectionReport(next.ID, until)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(expired.Suggestions) != 1 || expired.Suggestions[0].Status != domain.SuggestionPending || expired.Suggestions[0].Until != nil || len(expired.Suggestions[0].History) != 1 {
		t.Fatalf("延后到期后没有恢复待处理 %+v", expired)
	}
	hidden := func() {
		t.Helper()
		got := discovered()
		if got.Unavailable == "" || got.Title != "原建议已不可访问" || got.Reason != "" || got.TaskID != "" || got.Evidence != (domain.SuggestionEvidence{Kind: "task"}) {
			t.Fatalf("撤权后仍可访问建议内容 %+v", got)
		}
	}
	if _, err := f.s.RevokeInspection(f.ctx, first.ID, key("revoke")); err != nil {
		t.Fatal(err)
	}
	hidden()
	renewed, err := f.s.GrantInspection(f.ctx, target, key("renew"))
	if err != nil {
		t.Fatal(err)
	}
	hidden()
	inspectionTask(t, f, "后续新增的待办")
	verified := inspectOnce(t, f, renewed, "verify")
	got := discovered()
	if got.Unavailable != "" || got.GrantID != renewed.ID || got.InspectionID != verified.ID || got.Evidence != item.Evidence || got.Status != domain.SuggestionDeferred {
		t.Fatal(got)
	}
	accepted, err := f.s.ReviewSuggestion(f.ctx, got.ID, domain.SuggestionAction{Action: "accept", Version: got.Version}, key("accept"))
	if err != nil {
		t.Fatal(err)
	}
	if got := discovered(); got.Status != domain.SuggestionAccepted || got.TaskID == "" || got.TaskID != accepted.TaskID || len(got.History) != 2 {
		t.Fatal(got)
	}
	if _, err := f.s.RevokeInspection(f.ctx, renewed.ID, key("revoke-again")); err != nil {
		t.Fatal(err)
	}
	hidden()
	if _, err := f.s.GrantInspection(f.ctx, target, key("restore")); err != nil {
		t.Fatal(err)
	}
	if got := discovered(); got.Unavailable != "" || got.TaskID != accepted.TaskID || got.Evidence != item.Evidence {
		t.Fatal(got)
	}
}

func TestInspectionReportIsolatesRunsAndProjects(t *testing.T) {
	f, _, target := inspectionFixture(t, "")
	api := libraryAPI(t, f)
	grant, err := f.s.GrantInspection(f.ctx, target, key("grant"))
	if err != nil {
		t.Fatal(err)
	}
	empty := inspectOnce(t, f, grant, "empty")
	for n := 1; n <= 8; n++ {
		inspectionTask(t, f, fmt.Sprintf("本项目待办 %d", n))
	}
	full := inspectOnce(t, f, grant, "full")
	other := sliceChannel(t, f, true)
	inspectionTask(t, other, "其他项目的待办")
	member, err := f.s.SaveMember(f.ctx, other.scope, "", domain.MemberInput{BotID: target.BotID}, key("other-member"))
	if err != nil {
		t.Fatal(err)
	}
	target.Scope, target.MemberID = other.scope, member.ID
	otherGrant, err := f.s.GrantInspection(f.ctx, target, key("other-grant"))
	if err != nil {
		t.Fatal(err)
	}
	otherRun := inspectOnce(t, other, otherGrant, "other-run")
	foreign := readInspectionReport(t, api, otherRun.ID)
	if len(foreign.Suggestions) != 1 || foreign.Suggestions[0].Unavailable != "" {
		t.Fatal(foreign)
	}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.RecordSuggestionDiscovery(foreign.Suggestions[0].ID, empty.ID, time.Now().UTC())
	}); err != nil {
		t.Fatal(err)
	}
	if report := readInspectionReport(t, api, empty.ID); len(report.Suggestions) != 0 || report.Inspection.Found != 0 {
		t.Fatalf("空巡检混入其他轮次或项目的建议 %+v", report)
	}
	report := readInspectionReport(t, api, full.ID)
	if len(report.Suggestions) != 8 || report.Inspection.Found != 8 || report.Inspection.Added != 8 {
		t.Fatal(report)
	}
	seen := map[domain.ID]bool{}
	for _, item := range report.Suggestions {
		if seen[item.ID] || item.ProjectID != f.scope.ProjectID || item.FirstInspectionID != full.ID || item.Unavailable != "" {
			t.Fatal(item)
		}
		seen[item.ID] = true
	}
}

func TestInspectionReportLocalReadAndFailedCharge(t *testing.T) {
	f, driver, target := inspectionFixture(t, "")
	api := libraryAPI(t, f)
	inspectionTask(t, f, "检查进度")
	grant, err := f.s.GrantInspection(f.ctx, target, key("grant"))
	if err != nil {
		t.Fatal(err)
	}
	driver.inspect = func(_ context.Context, req domain.InspectionModelRequest) (domain.InspectionModelReply, error) {
		if err := req.Bind(domain.ProviderEvent{}); err != nil {
			t.Fatal(err)
		}
		return domain.InspectionModelReply{Dispatched: true, Model: req.Model}, errors.New("private model error")
	}
	run, err := f.s.InspectProject(f.ctx, grant.ID, key("failed"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		suffix, token string
		status        int
	}{
		{string(run.ID), "member", http.StatusForbidden},
		{"missing", "", http.StatusNotFound},
		{strings.Repeat("x", 257), "", http.StatusBadRequest},
		{string(run.ID) + "?project_id=other", "", http.StatusBadRequest},
	} {
		res := libraryRequest(t, api, http.MethodGet, inspectionReportPath+tc.suffix, "", tc.token, nil)
		if res.Code != tc.status || res.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("GET %s 返回 %d，期望 %d", tc.suffix, res.Code, tc.status)
		}
	}
	report := readInspectionReport(t, api, run.ID)
	got := report.Inspection
	if got.State != domain.InspectionFailed || got.Error == "" || strings.Contains(got.Error, "private") || !got.PendingCharge || len(report.Suggestions) != 0 {
		t.Fatal(report)
	}
	if _, err := f.s.SettleBudget(f.ctx, run.ID, .03, key("settle")); err != nil {
		t.Fatal(err)
	}
	if got := readInspectionReport(t, api, run.ID).Inspection; got.PendingCharge || got.ActualUSD == nil || *got.ActualUSD != .03 || driver.calls.Load() != 1 {
		t.Fatal(got)
	}
}
