package platform_test

import (
	"testing"

	"agentworkspace/internal/domain"
)

func TestExperienceSearchMatchesApplicableVersion(t *testing.T) {
	f := newFixture(t)
	origin := f.message(t, domain.MessageInput{Content: "新话题：导出行数校对。", Routing: domain.RoutePublic}, key("xp-origin")).Message
	confirmation := f.message(t, domain.MessageInput{Content: "确认：校对导出行数。", Routing: domain.RoutePublic, ReplyToMessageID: origin.ID}, key("xp-confirm")).Message
	experience, err := f.s.SaveExperience(f.ctx, f.scope.ProjectID, domain.ExperienceInput{
		ChannelID: f.scope.ChannelID, ThreadID: origin.ThreadID,
		Problem: "导出行数", Decision: "校对导出行数", Component: "csv",
		ApplicableVersion: "2026-Q4-CSV7", OriginalMessageID: origin.ID, ConfirmationMessageID: confirmation.ID,
	}, key("experience"))
	if err != nil {
		t.Fatal(err)
	}

	results, err := f.s.Experiences(f.ctx, f.scope, "q4-csv7", domain.PageQuery{})
	if err != nil || len(results.Items) != 1 || results.Items[0].ID != experience.ID || results.Items[0].OriginalMessageID != origin.ID {
		t.Fatalf("applicable version search = %+v, %v; want experience %s", results, err, experience.ID)
	}
}
