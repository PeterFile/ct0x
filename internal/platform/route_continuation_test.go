package platform_test

import (
	"slices"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestRoutedBeginWorkRequiresExactPriorTopicGrant(t *testing.T) {
	for _, tc := range []struct {
		name      string
		need      routeproposal.WorkspaceNeed
		state     string
		quoteOnly bool
		automatic bool
	}{
		{name: "write with approved source", need: routeproposal.WorkspaceWrite, automatic: true},
		{name: "read with quoted approved source", need: routeproposal.WorkspaceRead, quoteOnly: true, automatic: true},
		{name: "broad policy", need: routeproposal.WorkspaceWrite, state: "broad"},
		{name: "same root with another objective", need: routeproposal.WorkspaceWrite, state: "different objective"},
		{name: "different root", need: routeproposal.WorkspaceWrite, state: "different root"},
		{name: "active work has a different goal", need: routeproposal.WorkspaceWrite, state: "different active goal"},
		{name: "revoked grant", need: routeproposal.WorkspaceRead, state: "revoked"},
		{name: "withdrawn topic policy", need: routeproposal.WorkspaceWrite, state: "changed policy"},
		{name: "later pause", need: routeproposal.WorkspaceWrite, state: "hold"},
		{name: "unanchored continuation", need: routeproposal.WorkspaceWrite, state: "unanchored"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
			worker := f.member(t, "维护成员", domain.Permanent)
			grant := grantDirectoryForRoute(t, f, worker.ID, root, "exact route directory")
			var other domain.WorkspaceGrant
			if tc.state == "different root" {
				other = grantDirectoryForRoute(t, f, worker.ID, t.TempDir(), "other route directory")
			}
			if tc.state == "broad" {
				authorizeRoutePolicy(t, f)
			}
			objective := "请修改当前项目里的导出器。验收时核对旧列顺序。"
			if tc.need == routeproposal.WorkspaceRead {
				objective = "请只读检查当前项目里的导出器。验收时核对旧列顺序。"
			}
			const criterion = "验收时核对旧列顺序。"
			origin := f.routedMessage(t, domain.MessageInput{Content: objective, RecipientMemberIDs: []domain.ID{worker.ID}}, key("original route"),
				fixtureRouteSpec{Intent: routeproposal.RequestWork, Need: tc.need, Target: routeproposal.CurrentProjectRoot, AcceptanceQuote: criterion})
			scope := origin.Message.Scope
			var oldTask domain.ID
			if tc.state == "broad" {
				if origin.Task == nil || origin.Decision != nil {
					t.Fatalf("existing general policy did not allow the original request: %+v", origin)
				}
				oldTask = origin.Task.ID
			} else {
				if origin.Decision == nil || origin.Task != nil {
					t.Fatalf("expected an authorization for the original scope: %+v", origin)
				}
				choice := slices.IndexFunc(origin.Decision.Question.Options, func(option domain.DecisionOption) bool {
					return option.Effect == "authorize_permanent" && option.MemberID == worker.ID && option.GrantID == grant.ID
				})
				if choice < 0 {
					t.Fatalf("the exact topic grant option was missing: %+v", origin.Decision.Question.Options)
				}
				if _, err := f.s.AnswerDecision(f.ctx, origin.Decision.ID, domain.AnswerInput{OptionIndex: &choice, Version: origin.Decision.Version}, key("approve exact topic")); err != nil {
					t.Fatal(err)
				}
				oldTasks, err := f.s.Tasks(f.ctx, scope, domain.PageQuery{})
				if err != nil || len(oldTasks.Items) != 1 {
					t.Fatalf("approval produced no original work: %+v, %v", oldTasks.Items, err)
				}
				oldTask = oldTasks.Items[0].ID
			}
			if tc.state != "different active goal" {
				if _, err := f.s.CancelTask(f.ctx, scope, oldTask, "结束上一轮工作", key("end original task")); err != nil {
					t.Fatal(err)
				}
			}
			switch tc.state {
			case "revoked":
				if _, err := f.s.RevokeGrant(f.ctx, scope, grant.ID, key("revoke exact grant")); err != nil {
					t.Fatal(err)
				}
			case "changed policy":
				authorizeRoutePolicy(t, f)
			case "different objective":
				objective = "请在同一目录修改另一份报表。" + criterion
				additional := f.routedMessage(t, domain.MessageInput{ThreadID: scope.ThreadID, Content: objective, RecipientMemberIDs: []domain.ID{worker.ID}},
					key("another authorized request"), fixtureRouteSpec{Intent: routeproposal.RequestWork, Need: tc.need, Target: routeproposal.CurrentProjectRoot})
				if additional.Task == nil || additional.Decision != nil {
					t.Fatalf("same-scope policy did not authorize a fresh request: %+v", additional)
				}
				if _, err := f.s.CancelTask(f.ctx, scope, additional.Task.ID, "结束独立工作", key("end another task")); err != nil {
					t.Fatal(err)
				}
			case "different active goal":
				objective = "另一个尚未授权的方案。" + criterion
				f.message(t, domain.MessageInput{ThreadID: scope.ThreadID, Content: objective, Routing: domain.RoutePublic}, key("publish separate plan"))
			case "hold":
				f.routedMessage(t, domain.MessageInput{ThreadID: scope.ThreadID, Content: "暂停，先不要执行"}, key("pause original work"),
					fixtureRouteSpec{Intent: routeproposal.HoldWork})
			}
			in := domain.MessageInput{Content: "现在继续刚才确认的工作", ThreadID: scope.ThreadID}
			spec := fixtureRouteSpec{Intent: routeproposal.BeginWork, ObjectiveText: objective, AcceptanceText: objective, AcceptanceQuote: criterion}
			if tc.quoteOnly {
				in.ReplyToMessageID, spec.ObjectiveText = origin.Message.ID, ""
			}
			if tc.state == "unanchored" {
				spec.ObjectiveText = ""
			}
			if tc.state == "different active goal" {
				spec.Need, spec.Target = tc.need, routeproposal.CurrentProjectRoot
			}
			if tc.state == "different root" {
				directory := fixtureDirectoryRoute(routeproposal.BeginWork, tc.need, other)
				spec.Need, spec.Target, spec.RootLabel = directory.Need, directory.Target, directory.RootLabel
			}
			continued := f.routedMessage(t, in, key("continue original work"), spec)
			if !tc.automatic {
				if continued.Task != nil || continued.Decision == nil || len(continued.Deliveries) != 0 {
					t.Fatalf("an unbound or stale continuation created work: route=%+v result=%+v", continued.Message.Route, continued)
				}
				inputs, err := f.s.WorkInputs(f.ctx, scope, oldTask, domain.PageQuery{})
				if err != nil || len(inputs.Items) != 0 {
					t.Fatalf("the existing task received a different or stale goal: %+v, %v", inputs.Items, err)
				}
				return
			}
			if continued.Task == nil || continued.Task.ID == oldTask || continued.Decision != nil || continued.Task.Acceptance != criterion {
				t.Fatalf("the exact approved continuation asked again or lost its criterion: route=%+v result=%+v", continued.Message.Route, continued)
			}
			p, err := f.s.Policy(f.ctx, scope)
			if err != nil {
				t.Fatal(err)
			}
			current, err := f.s.Task(f.ctx, scope, continued.Task.ID)
			if err != nil || current.Mandate == nil || current.Mandate.OriginMessageID != continued.Message.ID ||
				current.Mandate.AuthorityKind != domain.PolicyAuthority || current.Mandate.PolicyRevision != p.Revision ||
				current.AssigneeMemberID != worker.ID || !slices.Equal(current.Mandate.GrantIDs, []domain.ID{grant.ID}) ||
				current.WorkspaceWrite != (tc.need == routeproposal.WorkspaceWrite) {
				t.Fatalf("continued work did not keep its exact source, policy, member and directory: %+v, %v", current, err)
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			run := waitProviderRun(t, f, worker.ID, domain.RunSucceeded)
			if run.Attempt == nil || run.Attempt.TaskID != current.ID || run.Trigger == nil || run.Trigger.ID != continued.Message.ID {
				t.Fatalf("the engine did not execute under the continued work mandate: %+v", run)
			}
			follow := f.routedMessage(t, domain.MessageInput{Content: "仍按这条原始确认继续", ThreadID: scope.ThreadID, ReplyToMessageID: origin.Message.ID},
				key("continue the already active task"), fixtureRouteSpec{Intent: routeproposal.BeginWork})
			if follow.Task == nil || follow.Task.ID != current.ID || follow.Decision != nil {
				t.Fatalf("a reply to the recorded original objective did not reuse its active task: route=%+v result=%+v", follow.Message.Route, follow)
			}
			reused, err := f.s.Task(f.ctx, scope, follow.Task.ID)
			if err != nil || reused.Mandate == nil || reused.Mandate.ID != current.Mandate.ID {
				t.Fatalf("a reply acquired another mandate: %+v, %v", reused.Mandate, err)
			}
		})
	}
}
