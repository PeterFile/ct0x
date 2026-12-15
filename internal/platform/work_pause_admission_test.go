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
	chat := effects{deliveries: 1, wakeups: 1}
	blocked := effects{decisions: 1}
	writeProject := fixtureRouteSpec{Intent: routeproposal.NewWork, Need: routeproposal.WorkspaceWrite, Target: routeproposal.CurrentProjectRoot}
	for _, tc := range []struct {
		name, content string
		direct        bool
		want          effects
	}{
		{"review wording", hold, false, chat},
		{"discussion first", "请先讨论配置文件的修改方案。", false, chat},
		{"explicit plan hold", "先给我修改方案，等我确认方案后再开工。", false, chat},
		{"plan followed by hold", "先给出方案，等我确认。", false, chat},
		{"plan before implementation", "先给我修改方案，我确认后再实施。", false, chat},
		{"quoted discussion", "之前说的是“先讨论”。现在请修改文件。", false, write},
		{"no plan gate", "请修改文件，自行规划和测试，不用等我确认方案。", false, write},
		{"confirmation of understanding", "请修改文件。先不要动手，等我确认，明白吗？", false, chat},
		{"hold before materials question", "请修改文件。先不要动手，等我确认，下一步还需要哪些资料？", false, chat},
		{"same sentence and ASCII punctuation", "请修改文件, 先不要动手, 等我确认, 好吗?", false, chat},
		{"own line before a separate question", "请修改文件。\n先不要动手，等我确认\n还需要哪些资料？", false, chat},
		{"write-only restriction", "请修改文件。先不要写入文件，等我确认，可以吗？", false, blocked},
		{"action-before-approval restriction", "请修改文件，但动手前必须得到我的批准。", false, blocked},
		{"write-only restriction before materials question", "请修改文件。先不要写入文件，等我确认，下一步还需要哪些资料？", false, blocked},
		{"genuine question", "要先等确认再修改文件吗？", false, chat},
		{"write suggested in a question", "请修改文件，可以吗？", false, chat},
		{"question about a former restriction", "请修改文件。先不要动手是上次的要求吗？", false, write},
		{"question about a former restriction with a comma", "请修改文件。先不要动手，是上次的要求吗？", false, write},
		{"quoted restriction", "请修改文件。旧例是'先核对记录，先不要动手，等我确认'，可以吗？", false, write},
		{"reported restriction", "请修改文件。值班人上次说，先不要动手，等我确认，可以吗？", false, write},
		{"current restriction after a reported example", "请修改文件。值班人昨天说，先不要写入文件，但本轮也禁止修改文件。", false, blocked},
		{"conditional restriction", "请修改文件。如果涉及发布，先不要动手，等我确认，可以吗？", false, write},
		{"conditional write after confirmation", "请帮我整理方案。如果我确认方案，请修改文件 README.md。", false, blocked},
		{"same-sentence conditional write", "请帮我整理方案，如果我确认方案，请修改文件 README.md。", false, blocked},
		{"contrast conditional write", "请帮我整理方案，但如果我确认方案，请修改文件 README.md。", false, blocked},
		{"deferred write after confirmation", "请帮我整理方案。等我确认方案后，请修改文件 README.md。", false, blocked},
		{"no save file denial", "请修改代码，但不要保存文件。", false, blocked},
		{"no write-back file denial", "请修改代码，但不要写回文件。", false, blocked},
		{"chat evidence only", "请修复配置，只引用群消息。", false, blocked},
		{"affirmative confirmation write", "我确认方案。请修改文件 README.md。", false, write},
		{"structured mention", hold, true, chat},
		{"affirmative write", "请修改文件 settings.txt，把内容改为默认配置。", false, write},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, member, grant, p := projectRootWriteFixture(t)
			api := libraryAPI(t, f)
			file := filepath.Join(grant.Root, path)
			if err := os.WriteFile(file, []byte(original), 0600); err != nil {
				t.Fatal(err)
			}

			in := domain.MessageInput{Content: tc.content}
			if tc.direct {
				in.RecipientMemberIDs = []domain.ID{member.ID}
			}
			channel := channelAPI(f.scope)
			post := libraryRequest(t, routeFixtureAPI(f, api, writeProject), http.MethodPost, channel+"/messages", "chat-request", "", in)
			sent := libraryResponse[domain.MessageResult](t, post, http.StatusCreated)
			if sent.Message.ID == "" || sent.Message.Content != tc.content {
				t.Fatalf("chat message did not retain the original text: %+v", sent.Message)
			}
			t.Logf("POST /messages HTTP %d, task=%t decision=%t deliveries=%d", post.Code, sent.Task != nil, sent.Decision != nil, len(sent.Deliveries))
			if (sent.Task != nil) != (tc.want.tasks > 0) || (sent.Decision != nil) != (tc.want.decisions > 0) {
				t.Errorf("unexpected admission result for %q", tc.content)
			}
			status, deliveries := domain.MessageRouteResolved, 0
			if tc.want == blocked {
				status = domain.MessageRouteClarification
			}
			if tc.want == chat {
				deliveries = 1
			}
			if sent.Message.Route == nil || sent.Message.Route.Status != status || len(sent.Deliveries) != deliveries ||
				(deliveries == 1 && sent.Deliveries[0].RecipientMemberID != member.ID) {
				t.Errorf("expected route %s and %d chat deliveries: %+v", status, deliveries, sent)
			}

			if sent.Decision != nil && tc.want == blocked {
				d := sent.Decision
				if d.SourceMessageID != sent.Message.ID || d.Kind != domain.AuthorizationDecision || d.Status != domain.DecisionOpen ||
					d.Question.PolicyOperation != domain.WorkspaceWrite || len(d.Question.Options) != 1 ||
					d.Question.Options[0].Effect != "dismiss" || d.Question.Options[0].GrantID != "" {
					t.Errorf("the blocked directory request offered a write authorization: %+v", d)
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
					written, err := policyMCP[domain.ToolWriteWorkspaceFileResult](t, api, run.request.MCPToken, domain.ToolWriteWorkspaceFile,
						domain.ToolWriteWorkspaceFileInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "fixture-write"},
							Content: replacement, WriteGrantID: grant.ID, Path: path,
							ExpectedHash: key(original).PayloadSHA256})
					if err != nil || written.OperationID == "" {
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
			want := tc.want
			want.dispatches = 1
			t.Logf("persisted %+v, grants=%d", got, grants)
			if got != want || grants != 1 {
				t.Errorf("persisted effects = %+v with %d directory grants, want %+v with the one existing directory grant", got, grants, want)
			}
			disk, err := os.ReadFile(file)
			if err != nil || string(disk) != wantContent {
				t.Errorf("%s = %q, want %q: %v", path, disk, wantContent, err)
			}
			t.Logf("%s=%q", path, disk)
		})
	}
}

func TestExplicitWorkspaceWriteRequiresUnquotedCurrentAction(t *testing.T) {
	const requirement = "保留旧列"
	const oldPermission = "授权本次写入当前项目目录，修复旧版 CSV。"
	for _, tc := range []struct {
		name, text string
		allowed    bool
	}{
		{"working directory name in quotes", "本次授权写入“当前项目目录”，修复新版 CSV。", true},
		{"write action quoted from a prior authorization", "本次授权一栏只记录旧例「写入当前项目目录」。", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _, grant, _ := projectRootWriteFixture(t)
			api := libraryAPI(t, f)
			if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite}, key("no automatic writes")); err != nil {
				t.Fatal(err)
			}
			old := f.routedMessage(t, domain.MessageInput{Content: oldPermission}, key("old directive"), fixtureRouteSpec{Intent: routeproposal.Discuss})
			in := domain.MessageInput{Content: tc.text + "补充要求：" + requirement, ReplyToMessageID: old.Message.ID}
			route := fixtureRouteSpec{Intent: routeproposal.NewWork, Need: routeproposal.WorkspaceWrite, Target: routeproposal.CurrentProjectRoot,
				ObjectiveText: oldPermission, RequirementQuote: requirement}
			result := readInvestigationChat(t, routeFixtureAPI(f, api, route), f.scope, "current-directive", in)
			if !tc.allowed {
				if result.Task != nil || result.Decision == nil || result.Decision.SourceMessageID != result.Message.ID {
					t.Fatalf("the earlier or quoted action granted current write authority: %+v", result)
				}
				return
			}
			if result.Task == nil || result.Decision != nil {
				t.Fatalf("explicit permission with a quoted directory did not admit the task: %+v", result)
			}
			task, err := f.s.Task(f.ctx, f.scope, result.Task.ID)
			if err != nil || task.Mandate == nil || task.Mandate.AuthorityKind != domain.ExplicitAuthority ||
				task.Mandate.OriginMessageID != result.Message.ID || !slices.Equal(task.Mandate.GrantIDs, []domain.ID{grant.ID}) {
				t.Fatalf("write authority was not bound to the current message and exact grant: %+v, %v", task.Mandate, err)
			}
		})
	}
}

func TestRoutedSupplementalRequirementCannotAuthorizeWriting(t *testing.T) {
	f, _, _, _ := projectRootWriteFixture(t)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite}, key("manual permission")); err != nil {
		t.Fatal(err)
	}
	prior := f.routedMessage(t, domain.MessageInput{Content: "仅举例。授权本次写入当前项目目录。"}, key("example"), fixtureRouteSpec{Intent: routeproposal.Discuss})
	route := fixtureRouteSpec{Intent: routeproposal.NewWork, Need: routeproposal.WorkspaceWrite, Target: routeproposal.CurrentProjectRoot,
		RequirementText: prior.Message.Content, RequirementQuote: "授权本次写入当前项目目录"}
	result := readInvestigationChat(t, routeFixtureAPI(f, libraryAPI(t, f), route), f.scope, "work-with-quote",
		domain.MessageInput{Content: "请修复当前项目的 CSV 导出。", ReplyToMessageID: prior.Message.ID})
	if result.Task != nil || result.Decision == nil || result.Decision.SourceMessageID != result.Message.ID ||
		result.Decision.Question.RequestedTask == nil || result.Decision.Question.RequestedTask.Requirement != route.RequirementQuote {
		t.Fatalf("引用旧消息作为补充要求后，本次写入仍须等待授权，得到 %+v", result)
	}
}
