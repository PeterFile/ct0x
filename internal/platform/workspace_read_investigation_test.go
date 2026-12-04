package platform_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

const investigationSample = "本地调查样本"

func readInvestigationFixture(t *testing.T) (fixture, domain.Member, domain.WorkspaceGrant) {
	t.Helper()
	f := newFixture(t)
	worker := f.member(t, "调查负责人", domain.Permanent)
	grant := fixtureProjectDirectoryGrant(t, f, worker.ID, domain.ReadOnly, "read directory")
	if err := os.WriteFile(filepath.Join(grant.Root, "sample.txt"), []byte(investigationSample), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true,
		AllowPreparation: true, AllowedWorkerIDs: []domain.ID{worker.ID}}, key("read investigation only")); err != nil {
		t.Fatal(err)
	}
	return f, worker, grant
}

func readInvestigationChat(t *testing.T, api *http.Server, scope domain.Scope, id string, in domain.MessageInput) domain.MessageResult {
	t.Helper()
	return libraryResponse[domain.MessageResult](t, libraryRequest(t, api, http.MethodPost, channelAPI(scope)+"/messages", id, "", in), http.StatusCreated)
}

func TestChatWorkspaceReadExclusion(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		read          bool
	}{
		{"explicit exclusion", "请只读调查群消息，不要读取工作区。", false},
		{"read guard after contrast", "请调查工作区的导出样本，但千万不要读取工作区。", false},
		{"read guard with the object first", "请调查工作区。工作区文件就算出错也不得打开。", false},
		{"read guard with a chat target", "请调查工作区。绝对不要读取群消息。", true},
		{"read guard described as historical", "请调查工作区。千万不要读取工作区，那是上次的要求。", true},
		{"attention after read request", "请调查工作区的导出样本。注意：不要读取工作区。", false},
		{"attention in comma-separated clause", "请调查工作区的导出样本，提醒一下 :　本轮不要读取任何文件，并核对日志。", false},
		{"attention after inline contrasts", "请调查工作区的导出样本但是先确认现象不过请留意：本次不要读取文件。", false},
		{"quoted attention", "请调查工作区。'注意：不要读取工作区'只是群里的例句。", true},
		{"historical attention", "请调查工作区。注意：不要读取工作区是上次的要求。", true},
		{"reported attention", "请调查工作区。值班人上次说，注意：不要读取工作区。", true},
		{"example inside attention", "请调查工作区。注意：旧例：不要读取工作区。", true},
		{"conditional attention", "请调查工作区。注意：若目录没有授权，不要读取工作区。", true},
		{"mixed evidence", "请调查工作区和群消息的差异。不要读取工作区。", false},
		{"directory fallback", "请调查导出异常，工作区先不要读。", false},
		{"directory access excluded", "请调查导出异常，暂不访问本地目录。", false},
		{"file exclusion", "请调查工作区的导出异常。不要读取文件。", false},
		{"quantified file exclusion", "请调查工作区的导出异常。不要读取任何文件。", false},
		{"directory file exclusion", "请调查工作区的导出异常。不要读取目录下的文件。", false},
		{"quantified directory content exclusion", "请调查工作区的导出异常。不要读取目录下的任意内容。", false},
		{"file exclusion after neutral contrast", "请调查工作区的导出异常。先确认现象但不要读取文件。", false},
		{"nested file quantity", "请调查工作区的导出异常。请勿打开仓库里的任何源文件。", false},
		{"file exclusion with object first", "请调查工作区的导出异常。所有文件都不要读。", false},
		{"English exclusion", "Please investigate the chat. Don't access the repository.", false},
		{"English file exclusion", "Please investigate the workspace. Do not read any files.", false},
		{"parenthetical exclusion", "请调查这次异常（请勿读取工作区）。", false},
		{"room subject", "请调查群聊中关于导出异常的讨论。", false},
		{"room evidence only", "请调查工作区的异常，仅根据现有的群消息。", false},
		{"conditional", "请调查工作区。若目录没有授权，不要读取工作区。", true},
		{"reported speech", "请调查工作区。值班人昨天说，不要读取工作区。", true},
		{"prior instruction", "请调查工作区。不要读取工作区是上次的要求。", true},
		{"quoted example", "请调查工作区。'不要读取工作区'只是群里的例句。", true},
		{"question", "请调查工作区里的导出样本。不要读取工作区吗？", true},
		{"question in display title", "请调查工作区，不要读取工作区？\n请调查工作区里的导出样本。", true},
		{"changes excluded", "请只读调查工作区，不要修改文件或写入工作区。", true},
		{"explicit workspace", "请调查工作区里的导出样本。", true},
		{"explicit mixed evidence", "请调查工作区和群消息里的导出样本。", true},
		{"read supplied text alongside explicit workspace", "请调查工作区里的导出样本，并读取我贴出的文字。", true},
		{"prohibition applies to supplied text", "请调查工作区里的导出样本。不要读取我贴在群里的文件内容。", true},
		{"only chat supplied text", "请调查群聊中的导出异常，请读取我贴出的文件内容。", false},
		{"workspace fallback", "请调查导出异常。", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, worker, grant := readInvestigationFixture(t)
			api := libraryAPI(t, f)
			spec := fixtureRouteSpec{Intent: routeproposal.RequestWork, Limit: routeproposal.NoAccess}
			if tc.read {
				spec = fixtureDirectoryRoute(routeproposal.Discuss, routeproposal.WorkspaceRead, grant)
				spec.Limit = routeproposal.ReadOnly
			}
			request := readInvestigationChat(t, routeFixtureAPI(api, spec), f.scope, "investigation",
				domain.MessageInput{Content: tc.content, Routing: domain.RouteDefault})
			checkReadInvestigation(t, f, api, worker, grant, request, tc.read)
		})
	}
}

func TestChatWorkspaceReadExclusionUsesPersistedThreadConstraint(t *testing.T) {
	f, worker, grant := readInvestigationFixture(t)
	api := libraryAPI(t, f)
	goal := readInvestigationChat(t, api, f.scope, "goal", domain.MessageInput{Content: "目标：请调查工作区的导出样本。原消息：“引文尚未补全", Routing: domain.RoutePublic})
	scope := goal.Message.Scope
	f.seedThreadFact(t, goal.Message, domain.ThreadGoal, 0)
	constraint := readInvestigationChat(t, routeFixtureAPI(api, fixtureRouteSpec{Intent: routeproposal.AddConstraint, Limit: routeproposal.NoAccess}),
		scope, "constraint", domain.MessageInput{Content: "补充约束：提醒一下 : 本轮不要读取工作区。", ThreadID: scope.ThreadID})
	reopenFixture(t, &f)
	api = libraryAPI(t, f)
	path := channelAPI(scope) + "/threads/" + string(scope.ThreadID) + "/state"
	facts := libraryResponse[[]domain.ThreadFact](t, libraryRequest(t, api, http.MethodGet, path, "", "", nil), http.StatusOK)
	if !slices.ContainsFunc(facts, func(fact domain.ThreadFact) bool {
		return fact.Kind == domain.ThreadConstraint && fact.Scope == scope && fact.SourceMessageID == constraint.Message.ID
	}) {
		t.Fatal("the read exclusion did not persist as a confirmed constraint")
	}
	request := readInvestigationChat(t, routeFixtureAPI(api, fixtureRouteSpec{Intent: routeproposal.BeginWork, Limit: routeproposal.NoAccess}),
		scope, "start", domain.MessageInput{Content: "按刚才讨论的开始做", ThreadID: scope.ThreadID})
	checkReadInvestigation(t, f, api, worker, grant, request, false)
}

func checkReadInvestigation(t *testing.T, f fixture, api *http.Server, worker domain.Member, grant domain.WorkspaceGrant, request domain.MessageResult, wantRead bool) {
	t.Helper()
	scope := request.Message.Scope
	if request.Message.SourceKind != domain.SourceUser || request.Message.SenderID != domain.LocalUser {
		t.Fatalf("unexpected chat source: %s, %s", request.Message.SourceKind, request.Message.SenderID)
	}
	var taskID domain.ID
	if request.Task != nil {
		taskID = request.Task.ID
	}
	if admitted := request.Task != nil && request.Decision == nil; admitted != wantRead {
		t.Errorf("HTTP chat auto-admitted task=%t, want %t", admitted, wantRead)
	}
	if request.Decision != nil {
		d := request.Decision
		if d.Kind != domain.AuthorizationDecision || d.Question.PolicyOperation != domain.TextWork ||
			slices.ContainsFunc(d.Question.Options, func(option domain.DecisionOption) bool { return option.GrantID != "" }) {
			t.Fatalf("expected a text authorization decision with no directory options: %+v", d.Question)
		}
		choice := slices.IndexFunc(d.Question.Options, func(option domain.DecisionOption) bool { return option.Effect == "authorize" })
		if choice < 0 {
			t.Fatal("missing one-time text authorization")
		}
		answer := domain.AnswerInput{Version: d.Version, OptionIndex: &choice}
		libraryResponse[domain.Decision](t, libraryRequest(t, api, http.MethodPost, "/api/v1/me/decisions/"+string(d.ID)+"/answer", "approve-text", "", answer), http.StatusOK)
		tasks := libraryResponse[domain.Page[domain.Task]](t, libraryRequest(t, api, http.MethodGet, channelAPI(scope)+"/tasks?thread_id="+string(scope.ThreadID), "", "", nil), http.StatusOK)
		if len(tasks.Items) != 1 {
			t.Fatalf("text authorization produced %d tasks, want 1", len(tasks.Items))
		}
		taskID = tasks.Items[0].ID
	}
	if taskID == "" {
		t.Fatal("no investigation available to run")
	}
	var wantGrants []domain.ID
	if wantRead {
		wantGrants = []domain.ID{grant.ID}
	}
	path := channelAPI(scope) + "/tasks/" + string(taskID)
	work := libraryResponse[domain.TaskDetails](t, libraryRequest(t, api, http.MethodGet, path, "", "", nil), http.StatusOK)
	if work.WorkspaceWrite || work.Mandate == nil || work.Assignment == nil || work.Assignment.MemberID != worker.ID {
		t.Fatalf("unexpected investigation authority: %+v", work)
	}
	if !slices.Equal(work.Mandate.GrantIDs, wantGrants) {
		t.Errorf("Mandate carried %d directory grants, want %d", len(work.Mandate.GrantIDs), len(wantGrants))
	}
	active := make(chan domain.ExecutionIdentity, 1)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return domain.ExecutionReceipt{}, err
		}
		active <- id
		<-ctx.Done()
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	req := nextRun(t, f.p)
	select {
	case id := <-active:
		if id.Scope != scope || id.MemberID != worker.ID || id.TaskID != taskID || id.AttemptID == "" {
			t.Fatalf("fixture ran under the wrong execution identity: %+v", id)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("offline investigation did not acquire an execution session")
	}
	read, err := policyMCP[domain.ToolReadArtifactResult](t, api, req.MCPToken, domain.ToolReadArtifact,
		domain.ToolReadArtifactInput{ReadGrantID: grant.ID, Path: "sample.txt"})
	t.Logf("HTTP chat auto-admitted=%t, Mandate grants=%d, MCP read returned sample=%t, error=%v", request.Task != nil, len(work.Mandate.GrantIDs), read.Text != nil, err)
	if wantRead {
		if err != nil || read.Text == nil || *read.Text != investigationSample {
			t.Fatalf("authorized read did not return the sample: %v", err)
		}
	} else if !errors.Is(err, domain.Forbidden) || read.Text != nil {
		t.Errorf("excluded directory was readable through MCP: sample=%t, error=%v", read.Text != nil, err)
	}
}

func TestWorkspaceReadConstraintFencesQueuedInvestigation(t *testing.T) {
	for _, tc := range []struct {
		name, constraint string
		routing          domain.Routing
	}{
		{"public workspace exclusion", "约束：不要读取工作区。", domain.RoutePublic},
		{"default workspace exclusion", "约束：不要读取工作区。", domain.RouteDefault},
		{"public quantified file exclusion", "约束：不要读取任何文件。", domain.RoutePublic},
		{"default directory file exclusion", "补充约束：目录下的文件先不要读。", domain.RouteDefault},
		{"read guard with emphasis", "约束：无论如何也别打开任何本地文件。", domain.RouteDefault},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, worker, grant := readInvestigationFixture(t)
			api := libraryAPI(t, f)
			readSpec := fixtureDirectoryRoute(routeproposal.Discuss, routeproposal.WorkspaceRead, grant)
			readSpec.Limit = routeproposal.ReadOnly
			admitted := readInvestigationChat(t, routeFixtureAPI(api, readSpec), f.scope, "read-directory",
				domain.MessageInput{Content: "请调查工作区里的导出样本。"})
			if admitted.Task == nil || admitted.Decision != nil {
				t.Fatal("fixture did not admit directory work before the constraint")
			}
			scope, task := admitted.Message.Scope, admitted.Task.ID
			constraintSpec := fixtureRouteSpec{Intent: routeproposal.AddConstraint, Limit: routeproposal.NoAccess}
			if tc.routing == domain.RoutePublic {
				published := readInvestigationChat(t, routeFixtureAPI(api, constraintSpec), scope, "public-exclusion",
					domain.MessageInput{Content: tc.constraint, ThreadID: scope.ThreadID, Routing: domain.RoutePublic})
				current, err := f.s.Task(f.ctx, scope, task)
				if err != nil || published.Message.Route != nil || published.Message.Content != tc.constraint ||
					current.Revision != admitted.Task.Revision {
					t.Fatalf("only-public message changed the queued investigation: %+v, revision=%d, error=%v", published, current.Revision, err)
				}
			}
			constraint := readInvestigationChat(t, routeFixtureAPI(api, constraintSpec), scope, "exclude-directory",
				domain.MessageInput{Content: tc.constraint, ThreadID: scope.ThreadID})
			if constraint.Task != nil || constraint.Decision != nil || constraint.Message.Scope != scope {
				t.Fatalf("constraint did not stay in the investigation thread: %+v", constraint)
			}
			reopenFixture(t, &f)
			api = libraryAPI(t, f)
			var queued []domain.Wakeup
			if err := f.db.View(f.ctx, func(r domain.Reader) error {
				var err error
				queued, err = r.WakeupQueue(10, domain.Wakeup{})
				return err
			}); err != nil || len(queued) == 0 {
				t.Fatalf("fixture did not retain queued work: %v", err)
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool {
				return f.db.View(f.ctx, func(r domain.Reader) error {
					for _, pending := range queued {
						wake, err := r.Wakeup(pending.ID)
						if err != nil {
							return err
						}
						if wake.State != domain.WakeupSuppressed && wake.State != domain.WakeupSettled {
							return domain.Unavailable
						}
					}
					return nil
				}) == nil
			})
			runs, err := f.s.AgentRuns(f.ctx, scope, worker.ID, domain.PageQuery{})
			if err != nil || len(runs.Items) != 0 {
				t.Errorf("queue ran %d times after the persisted workspace-read exclusion: %v", len(runs.Items), err)
			}
			path := channelAPI(scope) + "/tasks/" + string(task) + "/attempts"
			start := libraryRequest(t, api, http.MethodPost, path, "start-under-read-exclusion", "", domain.AttemptInput{})
			if start.Code != http.StatusPreconditionFailed {
				t.Errorf("manual start after read exclusion returned HTTP %d, want 412", start.Code)
			}
			t.Logf("queued investigation ran %d times, manual start returned HTTP %d", len(runs.Items), start.Code)
		})
	}
}
