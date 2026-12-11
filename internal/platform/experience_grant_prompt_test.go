package platform_test

import (
	"encoding/json"
	"slices"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestExperiencePromptExposesOnlyGrantedArtifactVersion(t *testing.T) {
	f := newFixture(t)
	author := f.member(t, "修复成员", domain.Permanent)
	member := f.member(t, "接手成员", domain.Permanent)
	other := f.member(t, "其他成员", domain.Permanent)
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
	replacement := "已接纳的兼容修复"
	pinned, err := f.s.PublishArtifact(f.ctx, scope, domain.PublishInput{
		Name: "兼容修复", Content: &replacement, SourceTaskID: work.Task.ID,
	}, key("pinned"))
	if err != nil {
		t.Fatal(err)
	}
	newer := "后续修订"
	latest, err := f.s.PublishArtifact(f.ctx, scope, domain.PublishInput{
		ArtifactID: pinned.ArtifactID, ExpectedVersionID: pinned.ID, Content: &newer,
	}, key("latest"))
	if err != nil {
		t.Fatal(err)
	}
	ref := domain.ArtifactRef{ArtifactID: pinned.ArtifactID, VersionID: pinned.ID}
	submission, err := f.s.Submit(f.ctx, scope, work.Task.ID, domain.SubmissionInput{
		AttemptID: attemptRun.Attempt.ID, Summary: "通过兼容性修复验收", Artifacts: []domain.ArtifactRef{ref},
	}, key("submit pinned"))
	if err != nil {
		t.Fatal(err)
	}
	review, err := f.s.Review(f.ctx, scope, work.Task.ID, domain.ReviewInput{
		SubmissionID: submission.ID, Outcome: domain.ReviewAccepted,
	}, key("accept pinned"))
	if err != nil {
		t.Fatal(err)
	}
	retirement := storedVerificationSource(t, f, domain.MessageInput{
		Content: "决定：停用旧版。", ReplyToMessageID: origin.ID,
	}, key("retirement"))
	if _, err := f.s.RetireExperience(f.ctx, f.scope.ProjectID, experience.ID, domain.RetireExperienceInput{
		RetirementMessageID: retirement.ID, ReplacementVersion: "v2", Artifact: &ref,
		TaskID: work.Task.ID, SubmissionID: submission.ID, ReviewID: review.ID,
	}, key("retire")); err != nil {
		t.Fatal(err)
	}

	grant := func(grantScope domain.Scope, recipient, version domain.ID, label string) domain.ArtifactReadGrant {
		t.Helper()
		g, err := f.s.GrantArtifactRead(f.ctx, grantScope, domain.ArtifactReadGrantInput{
			SourceChannel:     domain.SourceChannel{SourceProjectID: f.scope.ProjectID, SourceChannelID: f.scope.ChannelID},
			RecipientMemberID: recipient, ArtifactID: pinned.ArtifactID, VersionID: version,
		}, key(label))
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	grant(f.scope, other.ID, pinned.ID, "other member grant")
	grant(outside.scope, outsideMember.ID, pinned.ID, "other channel grant")
	grant(f.scope, member.ID, latest.ID, "other version grant")

	request := func(content string) (domain.RunRequest, []domain.ToolReadArtifactInput) {
		t.Helper()
		trigger, err := f.s.ShareExperience(f.ctx, scope.ProjectID, experience.ID,
			domain.ShareExperienceInput{ChannelID: scope.ChannelID, RecipientMemberID: member.ID}, key(content))
		if err != nil {
			t.Fatal(err)
		}
		run, _ := complete(member.ID, trigger.Message.ID, "")
		var packet struct {
			ContextState struct {
				Experience []domain.ProjectExperience     `json:"experience"`
				Reads      []domain.ToolReadArtifactInput `json:"artifact_reads"`
			} `json:"context_state"`
		}
		if err := json.Unmarshal([]byte(run.Prompt), &packet); err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(packet.ContextState.Experience, func(e domain.ProjectExperience) bool {
			return e.ID == experience.ID && e.Retirement != nil && e.Retirement.Artifact != nil && *e.Retirement.Artifact == ref
		}) {
			t.Fatalf("prompt missing retired experience with replacement %+v", ref)
		}
		return run, packet.ContextState.Reads
	}
	if _, reads := request("请核对旧版导出故障的停用依据。"); len(reads) != 0 {
		t.Fatalf("unrelated grants in prompt: %+v", reads)
	}

	allowed := grant(f.scope, member.ID, pinned.ID, "replacement grant")
	run, reads := request("继续核对原来钉选的替代版本。")
	want := []domain.ToolReadArtifactInput{{ArtifactRef: ref, ReadGrantID: allowed.ID}}
	if run.NativeSessionID != "" || !slices.Equal(reads, want) {
		t.Fatalf("grant change should refresh the context with the exact-version reference; native session %q, reads %+v, want %+v",
			run.NativeSessionID, reads, want)
	}
}
