package platform_test

import (
	"errors"
	"slices"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestTaskContinuationReusesOnlyCurrentMandate(t *testing.T) {
	for _, tc := range []struct {
		name    string
		need    routeproposal.WorkspaceNeed
		blocked bool
	}{
		{"write", routeproposal.WorkspaceWrite, false},
		{"read", routeproposal.WorkspaceRead, false},
		{"revoked grant", routeproposal.WorkspaceWrite, true},
		{"changed policy", routeproposal.WorkspaceWrite, true},
		{"cancelled task", routeproposal.WorkspaceWrite, true},
		{"progress question", routeproposal.WorkspaceWrite, true},
		{"discussion only", routeproposal.WorkspaceWrite, true},
		{"discuss first", routeproposal.WorkspaceWrite, true},
		{"foreign channel", routeproposal.WorkspaceWrite, true},
		{"foreign project", routeproposal.WorkspaceWrite, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
			worker := f.member(t, "维护成员", domain.Permanent)
			grant := grantDirectoryForRoute(t, f, worker.ID, root, "exact route directory")
			const requirement = "保留旧列顺序。"
			command := "请修改当前项目里的导出器。"
			if tc.need == routeproposal.WorkspaceRead {
				command = "请只读检查当前项目里的导出器。"
			}
			origin := f.routedMessage(t, domain.MessageInput{Content: command + requirement}, key("original route"),
				fixtureRouteSpec{Intent: routeproposal.NewWork, Need: tc.need, Target: routeproposal.CurrentProjectRoot,
					RequirementQuote: requirement, SpeakerNames: []string{worker.Name}})
			if origin.Task != nil || origin.Decision == nil {
				t.Fatalf("work requested a directory without a decision: %+v", origin)
			}
			choice := grantDecisionChoice(t, origin.Decision, grant)
			answer, err := f.s.AnswerDecision(f.ctx, origin.Decision.ID,
				domain.AnswerInput{OptionIndex: &choice, Version: origin.Decision.Version}, key("approve exact grant"))
			if err != nil {
				t.Fatal(err)
			}
			scope := origin.Message.Scope
			tasks, err := f.s.Tasks(f.ctx, scope, domain.PageQuery{})
			if err != nil || len(tasks.Items) != 1 {
				t.Fatalf("approval produced no original task: %+v, %v", tasks, err)
			}
			oldTask, err := f.s.Task(f.ctx, scope, tasks.Items[0].ID)
			if err != nil || oldTask.Mandate == nil || oldTask.Assignment == nil {
				t.Fatalf("approved task has no mandate or assignment: %+v, %v", oldTask, err)
			}
			p, err := f.s.Policy(f.ctx, scope)
			if err != nil || oldTask.Mandate.PolicyRevision != p.Revision || oldTask.Mandate.AuthorityKind != domain.ExplicitAuthority ||
				oldTask.Mandate.OriginMessageID != answer.AnswerMessageID ||
				!slices.Equal(oldTask.Mandate.GrantIDs, []domain.ID{grant.ID}) || oldTask.Requirement != requirement {
				t.Fatalf("approval did not pin source, policy, grant and requirement: %+v, %v", oldTask, err)
			}
			text := "继续处理已确认的导出器工作"
			switch tc.name {
			case "revoked grant":
				if _, err := f.s.RevokeGrant(f.ctx, scope, grant.ID, key("revoke exact directory")); err != nil {
					t.Fatal(err)
				}
			case "changed policy":
				authorizeRoutePolicy(t, f)
			case "cancelled task":
				if _, err := f.s.CancelTask(f.ctx, scope, oldTask.ID, "停止原任务", key("cancel original task")); err != nil {
					t.Fatal(err)
				}
			case "progress question":
				text = "修到哪了？"
			case "discuss first":
				text = "先讨论继续处理导出器的风险"
			case "discussion only":
				text = "只讨论：继续处理导出器的风险"
			case "foreign channel", "foreign project":
				foreign := sliceChannel(t, f, tc.name == "foreign project")
				_, err := foreign.s.SendMessage(foreign.ctx, foreign.scope, domain.MessageInput{Content: text, TaskID: oldTask.ID}, key("foreign continuation"))
				if !errors.Is(err, domain.NotFound) && !errors.Is(err, domain.Forbidden) {
					t.Fatalf("foreign channel could continue the task: %v", err)
				}
			}
			var source domain.Message
			if tc.name != "foreign channel" && tc.name != "foreign project" {
				in := domain.MessageInput{Content: text, TaskID: oldTask.ID}
				r := f.routedMessage(t, in, key("continue original work"), fixtureRouteSpec{SpeakerNames: []string{worker.Name}})
				if r.Message.Route == nil || (tc.blocked && r.Task != nil) {
					t.Fatalf("unexpected continuation receipt: %+v", r)
				}
				source = r.Message
				if !tc.blocked {
					if again, err := f.s.SendMessage(f.ctx, scope, in, key("continue original work")); err != nil || again.Message.ID != source.ID {
						t.Fatalf("same-key replay changed the source: %+v, %v", again, err)
					}
				}
			}
			inputs, err := f.s.WorkInputs(f.ctx, scope, oldTask.ID, domain.PageQuery{})
			if err != nil {
				t.Fatal(err)
			}
			if tc.blocked {
				if len(inputs.Items) != 0 {
					t.Fatalf("a scoped or invalid continuation changed the task: %+v", inputs.Items)
				}
				return
			}
			current, err := f.s.Task(f.ctx, scope, oldTask.ID)
			if err != nil || current.Mandate == nil || current.Mandate.ID != oldTask.Mandate.ID ||
				current.Assignment == nil || current.Assignment.ID != oldTask.Assignment.ID ||
				current.AssigneeMemberID != worker.ID || current.WorkspaceWrite != (tc.need == routeproposal.WorkspaceWrite) ||
				len(inputs.Items) != 1 || inputs.Items[0].SourceMessageID != source.ID || inputs.Items[0].Content != text {
				t.Fatalf("continuation escaped the original grant or lost its source: %+v, %+v, %v", current, inputs.Items, err)
			}
		})
	}
}
