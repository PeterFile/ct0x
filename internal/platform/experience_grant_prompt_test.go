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
	origin := f.publicTopicMessage(t, "新话题：导出兼容故障。", "导出兼容故障。", "origin").Message
	otherThread := f.publicTopicMessage(t, "新话题：无关告警。", "无关告警。", "other-thread").Message
	confirmation := f.message(t, domain.MessageInput{
		Content: "确认：临时采用旧版。", Routing: domain.RoutePublic, ReplyToMessageID: origin.ID,
	}, key("confirmation")).Message
	experience, err := f.s.SaveExperience(f.ctx, f.scope.ProjectID, domain.ExperienceInput{
		ChannelID: f.scope.ChannelID, ThreadID: origin.ThreadID,
		Problem: "导出兼容", Decision: "暂用旧版", Component: "csv", ApplicableVersion: "v1",
		OriginalMessageID: origin.ID, ConfirmationMessageID: confirmation.ID,
	}, key("experience"))
	if err != nil {
		t.Fatal(err)
	}

	scope := f.scope
	scope.ThreadID = origin.ThreadID
	if _, err := f.s.SavePolicy(f.ctx, scope, domain.PolicyInput{Enabled: true, AllowPreparation: true, AllowAutoText: true},
		key("permit text repair")); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	complete := func(memberID, triggerID domain.ID) (domain.RunRequest, domain.AgentRun) {
		t.Helper()
		req := nextRun(t, f.p)
		var completed domain.AgentRun
		waitFor(t, func() bool {
			runs, err := f.s.AgentRuns(f.ctx, f.scope, memberID, domain.PageQuery{})
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range runs.Items {
				if item.Trigger != nil && item.Trigger.ID == triggerID && item.State == domain.RunSucceeded {
					completed = item
					return true
				}
			}
			return false
		})
		return req, completed
	}
	goal := f.message(t, domain.MessageInput{
		Content: "目标：修复旧版 CSV 导出兼容。", Routing: domain.RoutePublic, ReplyToMessageID: origin.ID,
	}, key("repair goal")).Message
	work := f.routedMessage(t, domain.MessageInput{
		Content: "请完成现有兼容修复说明。", Routing: domain.RouteDefault, ReplyToMessageID: goal.ID,
		RecipientMemberIDs: []domain.ID{author.ID},
	}, key("repair start"), fixtureRouteSpec{Intent: routeproposal.RequestWork, Goal: "完成现有兼容修复说明"})
	if work.Task == nil {
		t.Fatal("repair task was not opened")
	}
	_, attemptRun := complete(author.ID, work.Message.ID)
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
	retirement := f.message(t, domain.MessageInput{
		Content: "决定：停用旧版。", Routing: domain.RoutePublic, ReplyToMessageID: origin.ID,
	}, key("retirement")).Message
	if _, err := f.s.RetireExperience(f.ctx, f.scope.ProjectID, experience.ID, domain.RetireExperienceInput{
		RetirementMessageID: retirement.ID, ReplacementVersion: "v2", Artifact: &ref,
		TaskID: work.Task.ID, SubmissionID: submission.ID, ReviewID: review.ID,
	}, key("retire")); err != nil {
		t.Fatal(err)
	}

	grant := func(thread, recipient, version domain.ID, label string) domain.ArtifactReadGrant {
		t.Helper()
		g, err := f.s.GrantArtifactRead(f.ctx, f.scope, domain.ArtifactReadGrantInput{
			ThreadID: thread, RecipientMemberID: recipient, ArtifactID: pinned.ArtifactID, VersionID: version,
		}, key(label))
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	grant(origin.ThreadID, other.ID, pinned.ID, "other member grant")
	grant(otherThread.ThreadID, member.ID, pinned.ID, "other thread grant")
	grant(origin.ThreadID, member.ID, latest.ID, "other version grant")

	request := func(content string) (domain.RunRequest, []domain.ToolReadArtifactInput) {
		t.Helper()
		trigger := f.message(t, domain.MessageInput{
			Content: content, ReplyToMessageID: origin.ID, RecipientMemberIDs: []domain.ID{member.ID},
		}, key(content))
		run, _ := complete(member.ID, trigger.Message.ID)
		var packet struct {
			ThreadState struct {
				Experience []domain.ProjectExperience     `json:"experience"`
				Reads      []domain.ToolReadArtifactInput `json:"artifact_reads"`
			} `json:"thread_state"`
		}
		if err := json.Unmarshal([]byte(run.Prompt), &packet); err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(packet.ThreadState.Experience, func(e domain.ProjectExperience) bool {
			return e.ID == experience.ID && e.Retirement != nil && e.Retirement.Artifact != nil && *e.Retirement.Artifact == ref
		}) {
			t.Fatalf("prompt missing retired experience with replacement %+v", ref)
		}
		return run, packet.ThreadState.Reads
	}
	if _, reads := request("请核对旧版导出故障的停用依据。"); len(reads) != 0 {
		t.Fatalf("unrelated grants in prompt: %+v", reads)
	}

	allowed := grant(origin.ThreadID, member.ID, pinned.ID, "replacement grant")
	run, reads := request("继续核对原来钉选的替代版本。")
	want := []domain.ToolReadArtifactInput{{ArtifactRef: ref, ReadGrantID: allowed.ID}}
	if run.NativeSessionID != "" || !slices.Equal(reads, want) {
		t.Fatalf("grant change should refresh the context with the exact-version reference; native session %q, reads %+v, want %+v",
			run.NativeSessionID, reads, want)
	}
}
