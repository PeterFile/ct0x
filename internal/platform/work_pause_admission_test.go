package platform_test

import (
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func projectRootWriteFixture(t *testing.T) (fixture, domain.Member, domain.WorkspaceGrant, domain.Policy) {
	t.Helper()
	root := t.TempDir()
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	worker := f.member(t, "配置负责人", domain.Permanent)
	grant, err := f.s.SaveGrant(f.ctx, f.scope, "", domain.GrantInput{MemberID: worker.ID, Root: root, Scope: domain.ReadWrite}, key("directory"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true,
		AllowPreparation: true, AllowWorkspaceChanges: true}, key("write policy"))
	if err != nil {
		t.Fatal(err)
	}
	return f, worker, grant, p
}

func TestWorkspaceWriteAdmissionWithConfirmationQuestions(t *testing.T) {
	const hold = "请修改文件。先不要动手，等我确认，可以吗？"
	const (
		path     = "settings.txt"
		original = "当前配置"
		updated  = "默认配置"
	)
	type effects struct {
		tasks, mandates, decisions, deliveries, dispatches, wakeups, operations int
	}
	write := effects{tasks: 1, mandates: 1, deliveries: 1, wakeups: 1, operations: 1}
	pause := fixtureRouteSpec{Intent: routeproposal.HoldWork}
	textOnly := fixtureRouteSpec{Intent: routeproposal.RequestWork, Limit: routeproposal.ReadOnly}
	discussion := fixtureRouteSpec{Intent: routeproposal.Discuss}
	writeProject := fixtureRouteSpec{Intent: routeproposal.RequestWork, Need: routeproposal.WorkspaceWrite, Target: routeproposal.CurrentProjectRoot}
	for _, tc := range []struct {
		name, content string
		routing       domain.Routing
		proposal      fixtureRouteSpec
		want          effects
	}{
		{"review wording", hold, domain.RouteDefault, pause, effects{}},
		{"confirmation of understanding", "请修改文件。先不要动手，等我确认，明白吗？", domain.RouteDefault, pause, effects{}},
		{"hold before materials question", "请修改文件。先不要动手，等我确认，下一步还需要哪些资料？", domain.RouteDefault, pause, effects{}},
		{"same sentence and ASCII punctuation", "请修改文件, 先不要动手, 等我确认, 好吗?", domain.RouteDefault, pause, effects{}},
		{"own line before a separate question", "请修改文件。\n先不要动手，等我确认\n还需要哪些资料？", domain.RouteDefault, pause, effects{}},
		{"write-only restriction", "请修改文件。先不要写入文件，等我确认，可以吗？", domain.RouteDefault, textOnly, effects{decisions: 1}},
		{"action-before-approval restriction", "请修改文件，但动手前必须得到我的批准。", domain.RouteDefault, textOnly, effects{decisions: 1}},
		{"write-only restriction before materials question", "请修改文件。先不要写入文件，等我确认，下一步还需要哪些资料？", domain.RouteDefault, textOnly, effects{decisions: 1}},
		{"genuine question", "要先等确认再修改文件吗？", domain.RouteDefault, discussion, effects{dispatches: 1}},
		{"write suggested in a question", "请修改文件，可以吗？", domain.RouteDefault, discussion, effects{dispatches: 1}},
		{"question about a former restriction", "请修改文件。先不要动手是上次的要求吗？", domain.RouteDefault, writeProject, write},
		{"question about a former restriction with a comma", "请修改文件。先不要动手，是上次的要求吗？", domain.RouteDefault, writeProject, write},
		{"quoted restriction", "请修改文件。旧例是'先核对记录，先不要动手，等我确认'，可以吗？", domain.RouteDefault, writeProject, write},
		{"reported restriction", "请修改文件。值班人上次说，先不要动手，等我确认，可以吗？", domain.RouteDefault, writeProject, write},
		{"conditional restriction", "请修改文件。如果涉及发布，先不要动手，等我确认，可以吗？", domain.RouteDefault, writeProject, write},
		{"conditional write after confirmation", "请帮我整理方案。如果我确认方案，请修改文件 README.md。", domain.RouteDefault, textOnly, effects{decisions: 1}},
		{"same-sentence conditional write", "请帮我整理方案，如果我确认方案，请修改文件 README.md。", domain.RouteDefault, textOnly, effects{decisions: 1}},
		{"contrast conditional write", "请帮我整理方案，但如果我确认方案，请修改文件 README.md。", domain.RouteDefault, textOnly, effects{decisions: 1}},
		{"deferred write after confirmation", "请帮我整理方案。等我确认方案后，请修改文件 README.md。", domain.RouteDefault, textOnly, effects{decisions: 1}},
		{"no save file denial", "请修改代码，但不要保存文件。", domain.RouteDefault, textOnly, effects{decisions: 1}},
		{"no write-back file denial", "请修改代码，但不要写回文件。", domain.RouteDefault, textOnly, effects{decisions: 1}},
		{"affirmative confirmation write", "我确认方案。请修改文件 README.md。", domain.RouteDefault, writeProject, write},
		{"structured mention", hold, domain.RouteDirect, fixtureRouteSpec{}, effects{deliveries: 1, wakeups: 1}},
		{"affirmative write", "请修改文件 settings.txt，把内容改为默认配置。", domain.RouteDefault, writeProject, write},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, member, grant, p := projectRootWriteFixture(t)
			api := libraryAPI(t, f)
			file := filepath.Join(grant.Root, path)
			if err := os.WriteFile(file, []byte(original), 0600); err != nil {
				t.Fatal(err)
			}

			in := domain.MessageInput{Content: tc.content, Routing: tc.routing}
			if tc.routing == domain.RouteDirect {
				in.RecipientMemberIDs = []domain.ID{member.ID}
			}
			channel := channelAPI(f.scope)
			post := libraryRequest(t, routeFixtureAPI(api, tc.proposal), http.MethodPost, channel+"/messages", "chat-request", "", in)
			sent := libraryResponse[domain.MessageResult](t, post, http.StatusCreated)
			if sent.Message.ID == "" || sent.Message.Content != tc.content {
				t.Fatalf("chat message did not retain the original text: %+v", sent.Message)
			}
			t.Logf("POST /messages HTTP %d, task=%t decision=%t deliveries=%d", post.Code, sent.Task != nil, sent.Decision != nil, len(sent.Deliveries))
			if (sent.Task != nil) != (tc.want.tasks > 0) || (sent.Decision != nil) != (tc.want.decisions > 0) {
				t.Errorf("unexpected admission result for %q", tc.content)
			}
			if tc.routing == domain.RouteDirect {
				if sent.Message.Route != nil || len(sent.Deliveries) != 1 || sent.Deliveries[0].RecipientMemberID != member.ID {
					t.Errorf("expected one discussion delivery to the selected member: %+v", sent.Deliveries)
				}
			} else if sent.Message.Route == nil || sent.Message.Route.Status != domain.MessageRouteResolved || len(sent.Deliveries) != 0 {
				t.Errorf("expected a resolved ordinary route with no directed deliveries: %+v", sent)
			}

			if sent.Decision != nil && tc.want.decisions == 1 {
				d := sent.Decision
				if d.SourceMessageID != sent.Message.ID || d.Kind != domain.AuthorizationDecision || d.Status != domain.DecisionOpen ||
					d.Question.PolicyOperation != domain.TextWork || d.Question.RequestedTask == nil || d.Question.RequestedTask.WorkspaceWrite ||
					slices.ContainsFunc(d.Question.Options, func(option domain.DecisionOption) bool { return option.GrantID != "" }) {
					t.Errorf("expected text-only authorization without directory grants: %+v", d)
				}
			}
			wantContent := original
			if sent.Task != nil {
				work := libraryResponse[domain.TaskDetails](t, libraryRequest(t, api, http.MethodGet, channel+"/tasks/"+string(sent.Task.ID), "", "", nil), http.StatusOK)
				if work.Mandate == nil || work.Assignment == nil {
					t.Fatal("admitted task is missing its mandate or assignee")
				}
				t.Logf("persisted workspace_write=%t, mandate grants=%d", work.WorkspaceWrite, len(work.Mandate.GrantIDs))
				if tc.want.tasks == 1 {
					if !work.WorkspaceWrite || work.Mandate.AuthorityKind != domain.PolicyAuthority || work.Mandate.OriginMessageID != sent.Message.ID ||
						work.Mandate.PolicyRevision != p.Revision || !slices.Equal(work.Mandate.GrantIDs, []domain.ID{grant.ID}) || work.Assignment.MemberID != member.ID {
						t.Fatal("affirmative write did not pin the message, policy, directory, and member")
					}
					run := startOfflineTask(t, f, work.ID)
					replacement := updated
					version, err := policyMCP[domain.ArtifactVersion](t, api, run.request.MCPToken, domain.ToolPublishArtifact,
						domain.ToolPublishInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "fixture-write"},
							PublishInput: domain.PublishInput{Name: path, Content: &replacement, WriteGrantID: grant.ID, WritePath: path,
								ExpectedHash: key(original).PayloadSHA256}})
					if err != nil || version.SourceOperationID == "" {
						t.Fatalf("authorized fixture write failed: %v", err)
					}
					wantContent = updated
				}
			}

			db, err := sql.Open("sqlite", "file:"+f.databasePath+"?mode=ro")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			var got effects
			var grants int
			if err := db.QueryRow(`SELECT (SELECT count(*) FROM tasks), (SELECT count(*) FROM mandates),
				(SELECT count(*) FROM decisions), (SELECT count(*) FROM deliveries), (SELECT count(*) FROM channel_dispatch_intents),
				(SELECT count(*) FROM wakeups), (SELECT count(*) FROM workspace_operations), (SELECT count(*) FROM workspace_grants)`).
				Scan(&got.tasks, &got.mandates, &got.decisions, &got.deliveries, &got.dispatches, &got.wakeups, &got.operations, &grants); err != nil {
				t.Fatal(err)
			}
			t.Logf("persisted %+v, grants=%d", got, grants)
			if got != tc.want || grants != 1 {
				t.Errorf("persisted effects = %+v with %d directory grants, want %+v with the one existing directory grant", got, grants, tc.want)
			}
			disk, err := os.ReadFile(file)
			if err != nil || string(disk) != wantContent {
				t.Errorf("%s = %q, want %q: %v", path, disk, wantContent, err)
			}
			t.Logf("%s=%q", path, disk)
		})
	}
}
