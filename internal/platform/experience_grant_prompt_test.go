package platform_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestLargeExperienceReadOnDemand(t *testing.T) {
	for _, mode := range []string{"chat", "share"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			member := f.member(t, "默认接话人", domain.Permanent)
			setChatDefault(t, f, member.ID, "default")
			origin, confirmation := experienceMessages(t, f)
			input := experienceInput(origin, confirmation, "旧方案")
			input.Decision = strings.Repeat("旧版项目文档", 4000)
			api := libraryAPI(t, f)
			item := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, api, "POST", experiencePath(f), "long", "", input), 201)
			if mode == "share" {
				if _, err := f.s.ShareExperience(f.ctx, f.scope.ProjectID, item.ID, domain.ShareExperienceInput{RecipientMemberID: member.ID}, key("share")); err != nil {
					t.Fatal(err)
				}
			} else {
				f.message(t, domain.MessageInput{Content: "今天进度怎么样？"}, key("chat"))
			}
			startConsoleProvider(t, f)
			waitFor(t, func() bool {
				runs, err := f.s.AgentRuns(f.ctx, f.scope, member.ID, domain.PageQuery{})
				if err != nil {
					t.Fatal(err)
				}
				if len(runs.Items) == 0 {
					return false
				}
				run := runs.Items[0]
				if (run.State == domain.RunNotStarted || run.State == domain.RunFailed) && run.Receipt != nil {
					t.Fatalf("长经验阻塞本轮，状态 %s，回执 %s", run.State, run.Receipt.Reason)
				}
				return run.State == domain.RunRunning
			})
			req := nextRun(t, f.p)
			var packet struct {
				State struct {
					Experience []domain.HistoryRecord `json:"experience"`
				} `json:"context_state"`
			}
			if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil {
				t.Fatal(err)
			}
			sources := packet.State.Experience
			if len(sources) != 1 || sources[0].ID != item.ID || sources[0].SourceID == "" || strings.Contains(req.Prompt, "旧版项目文档") {
				t.Fatal("首轮应只携带一次可回读的经验来源")
			}
			page, err := policyMCP[domain.Page[domain.HistoryRecord]](t, api, req.MCPToken, domain.ToolReadHistory, domain.ToolReadHistoryInput{SourceID: sources[0].SourceID})
			if err != nil || len(page.Items) != 1 || page.Items[0].ID != item.ID || !strings.Contains(page.Items[0].Content, input.Decision) {
				t.Fatalf("按编号回读完整经验失败 %v", err)
			}
		})
	}
}

func TestExperiencePromptScopesTaskMessagesAndRetiredEvidence(t *testing.T) {
	f := newFixture(t)
	author := f.member(t, "修复成员", domain.Permanent)
	member := f.member(t, "接手成员", domain.Permanent)
	origin := storedSourceMessage(t, f, domain.MessageInput{Content: "导出兼容故障。"}, key("origin"))
	outside := f
	outside.scope = f.fixtureChannel(t, "无关告警", "other-channel")
	outsideMember := outside.member(t, member.Name, domain.Permanent)
	confirmation := storedSourceMessage(t, f, domain.MessageInput{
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
	if _, err := f.s.SavePolicy(f.ctx, scope, domain.PolicyInput{Enabled: true, AllowPreparation: true},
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
	goal := storedSourceMessage(t, f, domain.MessageInput{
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
	unlinkedRetirement := storedSourceMessage(t, f, domain.MessageInput{
		Content: "频道说明：停用原核对方法。", ReplyToMessageID: origin.ID,
	}, key("unlinked retirement"))
	if _, err := f.s.RetireExperience(f.ctx, f.scope.ProjectID, linked.ID, domain.RetireExperienceInput{
		RetirementMessageID: unlinkedRetirement.ID,
	}, key("retire work experience")); err != nil {
		t.Fatal(err)
	}
	for i := range 12 {
		label := fmt.Sprintf("其他讨论 %d", i)
		if _, err := f.s.SaveExperience(f.ctx, f.scope.ProjectID, experienceInput(origin, confirmation, label), key(label)); err != nil {
			t.Fatal(err)
		}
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
	retirement := storedSourceMessage(t, f, domain.MessageInput{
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
