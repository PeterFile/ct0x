package platform_test

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestExperiencePromptScopesTaskMessagesAndRetiredEvidence(t *testing.T) {
	f := newFixture(t)
	author := f.member(t, "修复成员", domain.Permanent)
	member := f.member(t, "接手成员", domain.Permanent)
	origin := storedVerificationSource(t, f, domain.MessageInput{Content: "导出兼容故障。"}, key("origin"))
	outside := f
	outside.scope = f.fixtureChannel(t, "无关告警", "other-channel")
	outsideMember := outside.member(t, member.Name, domain.Permanent)
	confirmation := storedVerificationSource(t, f, domain.MessageInput{
		Content: "确认：临时采用旧版。", ReplyToMessageID: origin.ID,
	}, key("confirmation"))
	experience, err := f.s.SaveExperience(f.ctx, f.scope.ProjectID, domain.ExperienceInput{
		ChannelID: f.scope.ChannelID, Problem: "导出兼容", Decision: "暂用旧版", Component: "csv", ApplicableVersion: "v1",
		OriginalMessageID: origin.ID, ConfirmationMessageID: confirmation.ID,
	}, key("experience"))
	if err != nil {
		t.Fatal(err)
	}

	scope := f.scope
	if _, err := f.s.SavePolicy(f.ctx, scope, domain.PolicyInput{Enabled: true, AllowPreparation: true, AllowAutoText: true},
		key("permit text repair")); err != nil {
		t.Fatal(err)
	}
	complete := func(memberID, triggerID, taskID domain.ID) (domain.RunRequest, domain.AgentRun) {
		t.Helper()
		req := nextRun(t, f.p)
		var completed domain.AgentRun
		waitFor(t, func() bool {
			runs, err := f.s.AgentRuns(f.ctx, f.scope, memberID, domain.PageQuery{})
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range runs.Items {
				matched := taskID != "" && item.TaskID == taskID || triggerID != "" && item.Trigger != nil && item.Trigger.ID == triggerID
				if matched && item.State == domain.RunSucceeded {
					completed = item
					return true
				}
			}
			return false
		})
		return req, completed
	}
	goal := storedVerificationSource(t, f, domain.MessageInput{
		Content: "目标：修复旧版 CSV 导出兼容。", ReplyToMessageID: origin.ID,
	}, key("repair goal"))
	work := f.routedMessage(t, domain.MessageInput{
		Content: "请完成现有兼容修复说明。", ReplyToMessageID: goal.ID,
	}, key("repair start"), fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: "完成现有兼容修复说明",
		ObjectiveText: goal.Content, SpeakerNames: []string{author.Name}})
	if work.Task == nil {
		t.Fatal("repair task was not opened")
	}
	saveWorkExperience := func(message domain.Message, label string) domain.ProjectExperience {
		t.Helper()
		item, err := f.s.SaveExperience(f.ctx, f.scope.ProjectID, domain.ExperienceInput{
			ChannelID: f.scope.ChannelID, TaskID: work.Task.ID, Problem: "兼容性",
			Decision: label, Component: "csv", ApplicableVersion: "v1", OriginalMessageID: message.ID,
		}, key(label))
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	linked := saveWorkExperience(goal, "核对旧版 CSV 的表头")
	unlinked := saveWorkExperience(origin, "独立讨论的导出故障")
	unlinkedRetirement := storedVerificationSource(t, f, domain.MessageInput{
		Content: "频道说明：停用原核对方法。", ReplyToMessageID: origin.ID,
	}, key("unlinked retirement"))
	if _, err := f.s.RetireExperience(f.ctx, f.scope.ProjectID, linked.ID, domain.RetireExperienceInput{
		RetirementMessageID: unlinkedRetirement.ID,
	}, key("retire work experience")); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}

	workInput, attemptRun := complete(author.ID, "", work.Task.ID)
	var workPacket struct {
		ContextState struct {
			Experience []domain.ProjectExperience `json:"experience"`
		} `json:"context_state"`
	}
	if err := json.Unmarshal([]byte(workInput.Prompt), &workPacket); err != nil {
		t.Fatal(err)
	}
	if items := workPacket.ContextState.Experience; len(items) != 1 || items[0].ID != linked.ID {
		t.Fatalf("task prompt must contain only linked experience %s, excluding %s: %+v", linked.ID, unlinked.ID, items)
	} else if items[0].RetiredAt == nil || items[0].Retirement != nil {
		t.Fatalf("task prompt must retain retirement status without unlinked evidence: %+v", items[0])
	}
	if attemptRun.Attempt == nil {
		t.Fatal("repair task has no completed attempt")
	}
	retirement := storedVerificationSource(t, f, domain.MessageInput{
		Content: "决定停用旧版。", ReplyToMessageID: origin.ID,
	}, key("retirement"))
	if _, err := f.s.RetireExperience(f.ctx, f.scope.ProjectID, experience.ID, domain.RetireExperienceInput{
		RetirementMessageID: retirement.ID, ReplacementVersion: "v2", TaskID: work.Task.ID,
	}, key("retire")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ShareExperience(f.ctx, scope.ProjectID, experience.ID,
		domain.ShareExperienceInput{ChannelID: outside.scope.ChannelID, RecipientMemberID: outsideMember.ID}, key("foreign share")); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("cross-channel share should be forbidden, got %v", err)
	}
	trigger, err := f.s.ShareExperience(f.ctx, scope.ProjectID, experience.ID,
		domain.ShareExperienceInput{ChannelID: scope.ChannelID, RecipientMemberID: member.ID}, key("share"))
	if err != nil {
		t.Fatal(err)
	}
	run, _ := complete(member.ID, trigger.Message.ID, "")
	if err := json.Unmarshal([]byte(run.Prompt), &workPacket); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(workPacket.ContextState.Experience, func(e domain.ProjectExperience) bool {
		return e.ID == experience.ID && e.Retirement != nil && e.Retirement.ReplacementVersion == "v2" &&
			e.Retirement.TaskID == work.Task.ID && e.Retirement.RetirementMessageID == retirement.ID
	}) {
		t.Fatal("shared experience lost its retirement message or task source")
	}
}
