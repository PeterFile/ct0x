package platform_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestQueuedWriteRequiresCurrentScopedObjective(t *testing.T) {
	const begin = "按刚才讨论的开始做"
	for _, tc := range []struct {
		name, request             string
		move, manual, wantExecute bool
	}{
		{name: "sole objective moved", request: begin, move: true},
		{name: "objective unchanged", request: begin, wantExecute: true},
		{name: "independent instruction survives", request: begin + "。请修改文件。", move: true, wantExecute: true},
		{name: "valid manual approval", request: begin, manual: true, wantExecute: true},
		{name: "approved sole objective moved", request: begin, move: true, manual: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			api := libraryAPI(t, f)
			worker := f.member(t, "写入负责人", domain.Permanent)
			grant := fixtureProjectDirectoryGrant(t, f, worker.ID, domain.ReadWrite, "isolated directory")
			path := channelAPI(f.scope)
			send := func(idem string, input domain.MessageInput, spec fixtureRouteSpec) domain.MessageResult {
				t.Helper()
				return libraryResponse[domain.MessageResult](t, libraryRequest(t, routeFixtureAPI(api, spec), http.MethodPost, path+"/messages", idem, "", input), http.StatusCreated)
			}
			writeSpec := fixtureDirectoryRoute(routeproposal.RequestWork, routeproposal.WorkspaceWrite, grant)
			proposed := send("post-objective", domain.MessageInput{Content: "目标：修改文件"}, writeSpec)
			if proposed.Task != nil || proposed.Decision == nil {
				t.Fatalf("initial objective must wait for authorization: %+v", proposed)
			}
			goal := proposed.Message
			other := f.publicTopicMessage(t, "新话题：独立资料", "独立资料", "write destination").Message
			if !tc.manual {
				if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite,
					Enabled: true, AllowWorkspaceChanges: true}, key("allow scoped writes")); err != nil {
					t.Fatal(err)
				}
			}
			input := domain.MessageInput{ThreadID: goal.ThreadID, Content: tc.request, ReplyToMessageID: goal.ID}
			spec := fixtureRouteSpec{Intent: routeproposal.BeginWork}
			if tc.request != begin {
				input.ReplyToMessageID = ""
				spec = writeSpec
			}
			requested := send("start-from-discussion", input, spec)
			if other.ThreadID == goal.ThreadID || requested.Message.Scope != goal.Scope {
				t.Fatal("test did not create two distinct topics with the start request in the origin")
			}
			task := requested.Task
			if spec.Intent == routeproposal.BeginWork {
				work, _ := approveDirectoryFixtureStart(t, api, requested, &grant, "approve-scoped-write")
				task = &work.Task
			} else if task == nil || requested.Decision != nil {
				t.Fatalf("independently requested write did not use existing exact policy: %+v", requested)
			}
			if task == nil || !task.WorkspaceWrite || !strings.Contains(task.Title, "修改文件") {
				t.Fatalf("initial request did not derive the write task from the discussion goal: %+v", task)
			}
			work, err := f.s.Task(f.ctx, goal.Scope, task.ID)
			if err != nil || work.Mandate == nil || !slices.Equal(work.Mandate.GrantIDs, []domain.ID{grant.ID}) {
				t.Fatalf("initial mandate did not pin the authorized directory: %+v, %v", work.Mandate, err)
			}
			var wakeID domain.ID
			if err := f.db.View(f.ctx, func(r domain.Reader) error {
				queue, err := r.WakeupQueue(10, domain.Wakeup{})
				for _, wake := range queue {
					if wake.TaskID == task.ID && wake.Scope == goal.Scope {
						wakeID = wake.ID
					}
				}
				return err
			}); err != nil || wakeID == "" {
				t.Fatalf("initial isolated wakeup = %q, %v", wakeID, err)
			}
			if tc.move {
				libraryResponse[domain.ThreadCorrection](t, libraryRequest(t, api, http.MethodPost, path+"/threads/corrections", "move-just-the-objective", "",
					domain.ThreadCorrectionInput{MessageID: goal.ID, ThreadID: other.ThreadID}), http.StatusCreated)
				if err := f.db.View(f.ctx, func(r domain.Reader) error {
					if _, err := r.Message(goal.Scope, goal.ID); !errors.Is(err, domain.NotFound) {
						t.Errorf("moved objective remained in topic A: %v", err)
					}
					if _, err := r.Message(other.Scope, goal.ID); err != nil {
						t.Errorf("moved objective is missing from topic B: %v", err)
					}
					_, err := r.Message(goal.Scope, requested.Message.ID)
					return err
				}); err != nil {
					t.Fatalf("the start request did not remain in topic A: %v", err)
				}
			}
			finish := make(chan struct{})
			f.p.run = func(ctx context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				at := time.Now().UTC()
				if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
					return domain.ExecutionReceipt{State: domain.RunUnknown, Process: process}, err
				}
				select {
				case <-finish:
				case <-ctx.Done():
				}
				done := time.Now().UTC()
				return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &done}, nil
			}
			defer close(finish)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			var state domain.WakeupState
			waitFor(t, func() bool {
				if err := f.db.View(f.ctx, func(r domain.Reader) error {
					wake, err := r.Wakeup(wakeID)
					state = wake.State
					return err
				}); err != nil {
					t.Fatal(err)
				}
				return state == domain.WakeupClaimed || state == domain.WakeupSuppressed
			})
			const file, content = "sentinel.txt", "scoped test content"
			filePath := filepath.Join(grant.Root, file)
			if state == domain.WakeupSuppressed {
				if tc.wantExecute {
					t.Fatal("current scoped authority was incorrectly suppressed")
				}
				runs, runErr := f.s.AgentRuns(f.ctx, goal.Scope, worker.ID, domain.PageQuery{})
				attempts, attemptErr := f.s.Attempts(f.ctx, goal.Scope, task.ID, domain.PageQuery{})
				_, diskErr := os.Stat(filePath)
				if err := errors.Join(runErr, attemptErr); err != nil || len(runs.Items) != 0 || len(attempts.Items) != 0 ||
					len(f.p.runs) != 0 || !errors.Is(diskErr, os.ErrNotExist) {
					t.Fatalf("suppressed write left %d runs, %d attempts, %d provider starts, and disk status %v: %v",
						len(runs.Items), len(attempts.Items), len(f.p.runs), diskErr, err)
				}
				manual := libraryRequest(t, api, http.MethodPost, path+"/tasks/"+string(task.ID)+"/attempts", "manual-attempt-after-correction", "", domain.AttemptInput{})
				if manual.Code != http.StatusPreconditionFailed {
					t.Errorf("manual attempt with stale authorization returned HTTP %d, want 412", manual.Code)
				}
				t.Log("suppressed queued write with no provider start, turn, attempt, or file mutation")
				return
			}
			request := nextRun(t, f.p)
			var identity domain.ExecutionIdentity
			waitFor(t, func() bool {
				var err error
				identity, err = f.s.AuthenticateMember(f.ctx, request.MCPToken)
				return err == nil && identity.TaskID == task.ID
			})
			var claims []domain.ResourceClaim
			if err := f.db.View(f.ctx, func(r domain.Reader) error {
				var err error
				claims, err = r.Claims(identity.TurnID)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			text := content
			version, writeErr := policyMCP[domain.ArtifactVersion](t, api, request.MCPToken, domain.ToolPublishArtifact,
				domain.ToolPublishInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "write-scoped-sentinel"},
					PublishInput: domain.PublishInput{Name: "测试标记", Content: &text, WriteGrantID: grant.ID, WritePath: file}})
			run, runErr := f.s.AgentRun(f.ctx, identity.TurnID)
			stored, diskErr := os.ReadFile(filePath)
			hasGrant := strings.Contains(request.Prompt, string(domain.ReadWrite)+":"+string(grant.ID))
			if !tc.wantExecute {
				t.Errorf("stale authority started provider %q, exposed write grant %t, held %d claims, logged %d operations, wrote sentinel %t (tool %v, run %v, disk %v)",
					request.ProviderID, hasGrant, len(claims), len(run.Operations), diskErr == nil, writeErr, runErr, diskErr)
				return
			}
			if err := errors.Join(writeErr, runErr, diskErr); err != nil || !hasGrant || len(claims) != 1 || claims[0].Key != grant.ResourceKey ||
				len(run.Operations) != 1 || run.Operations[0].Outcome != domain.OperationDone || run.Operations[0].ID != version.SourceOperationID || string(stored) != content {
				t.Fatalf("current scoped write returned grant %t, %d claims and %d operations, file %t: %v", hasGrant, len(claims), len(run.Operations), string(stored) == content, err)
			}
			t.Log("current scoped authority started the offline provider and produced one claimed, receipted directory write")
		})
	}
}

func TestTopicWriteApprovalRequiresCurrentScopedObjective(t *testing.T) {
	for _, scenario := range []string{"pending approval", "approved recurring policy"} {
		t.Run(scenario, func(t *testing.T) {
			f := newFixture(t)
			api := libraryAPI(t, f)
			worker := f.member(t, "目录写入成员", domain.Permanent)
			grant := fixtureProjectDirectoryGrant(t, f, worker.ID, domain.ReadWrite, "approval directory")
			request := f.routedMessage(t, domain.MessageInput{Content: "目标：修改文件"}, key("write goal"),
				fixtureDirectoryRoute(routeproposal.RequestWork, routeproposal.WorkspaceWrite, grant))
			goal := request.Message
			destination := f.publicTopicMessage(t, "新话题：移动后的说明", "移动后的说明", "new topic").Message
			if request.Decision == nil || request.Task != nil || request.Decision.Question.PolicyOperation != domain.WorkspaceWrite {
				t.Fatal("expected an approval preview for a write into the original topic")
			}
			choice := slices.IndexFunc(request.Decision.Question.Options, func(option domain.DecisionOption) bool {
				return option.Effect == "authorize_permanent" && option.GrantID == grant.ID
			})
			if choice < 0 {
				t.Fatal("the initial valid request did not offer recurring topic authority")
			}
			path := "/api/v1/me/decisions/" + string(request.Decision.ID) + "/answer"
			answer := domain.AnswerInput{Version: request.Decision.Version, OptionIndex: &choice}
			if scenario == "approved recurring policy" {
				approved := libraryResponse[domain.Decision](t, libraryRequest(t, api, http.MethodPost, path, "approve-recurring-policy", "", answer), http.StatusOK)
				if approved.Status != domain.DecisionAnswered {
					t.Fatalf("valid recurring approval returned %q", approved.Status)
				}
				preview, err := f.s.PreviewPolicy(f.ctx, goal.Scope, domain.PolicyPreviewInput{Operation: domain.WorkspaceWrite, MemberID: worker.ID})
				if err != nil || !preview.Eligible || !slices.Equal(preview.GrantIDs, []domain.ID{grant.ID}) {
					t.Fatalf("valid recurring approval did not activate the chosen directory: %+v, %v", preview, err)
				}
			}
			_, err := f.s.CorrectThread(f.ctx, f.scope, domain.ThreadCorrectionInput{MessageID: goal.ID, ThreadID: destination.ThreadID}, key("move write goal"))
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "pending approval" {
				stale := libraryRequest(t, api, http.MethodPost, path, "approve-after-correction", "", answer)
				p, policyErr := f.s.Policy(f.ctx, goal.Scope)
				tasks, taskErr := f.s.Tasks(f.ctx, goal.Scope, domain.PageQuery{})
				if err := errors.Join(policyErr, taskErr); err != nil || stale.Code != http.StatusPreconditionFailed || p.TopicWrite != nil || len(tasks.Items) != 0 {
					t.Errorf("stale approval returned HTTP %d, saved a recurring write rule %t and %d tasks: %v", stale.Code, p.TopicWrite != nil, len(tasks.Items), err)
				}
				return
			}
			preview, err := f.s.PreviewPolicy(f.ctx, goal.Scope, domain.PolicyPreviewInput{Operation: domain.WorkspaceWrite, MemberID: worker.ID})
			if err != nil || preview.Eligible || len(preview.GrantIDs) != 0 {
				t.Errorf("recurring write rule inherited stale objective authority: %+v, %v", preview, err)
			}
		})
	}
}
