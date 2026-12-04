package platform_test

import (
	"context"
	"encoding/json"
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

const noWorkspaceWrites = "约束：不要修改文件，只提交方案"

func TestThreadWriteConstraintRecheckedAtApproval(t *testing.T) {
	for _, tc := range []struct{ name, effect, constraint string }{
		{"authorize", "authorize", noWorkspaceWrites},
		{"authorize_permanent", "authorize_permanent", noWorkspaceWrites},
		{"prior approval condition", "authorize_permanent", "约束：只有我确认后才能动手。"},
		{"pending gate in a later constraint", "authorize_permanent", "约束：写入阶段必须等我确认后才能执行。"},
		{"write guard with emphasis", "authorize_permanent", "约束：在任何情况下都不要写回配置文件。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			f := newFixtureWithRouter(t, directoryRouter(func(text string) directoryRoute {
				if text == tc.constraint {
					return directoryRoute{intent: routeproposal.AddConstraint, limit: routeproposal.ReadOnly}
				}
				return directoryRoute{operation: domain.WorkspaceWrite}
			}), root)
			worker := f.member(t, "配置负责人", domain.Permanent)
			grant := grantDirectoryForRoute(t, f, worker.ID, root, "directory")
			r := f.message(t, domain.MessageInput{Content: "请修改文件配置。"}, key("pending scoped write"))
			grantDecisionChoice(t, r.Decision, grant)
			choice := slices.IndexFunc(r.Decision.Question.Options, func(option domain.DecisionOption) bool {
				return option.Effect == tc.effect && option.GrantID == grant.ID
			})
			if choice < 0 {
				t.Fatal("initial request did not offer scoped approval")
			}
			f.message(t, domain.MessageInput{ThreadID: r.Message.ThreadID, Content: tc.constraint}, key("new thread constraint"))
			in := domain.AnswerInput{Version: r.Decision.Version, OptionIndex: &choice}
			res := libraryRequest(t, libraryAPI(t, f), http.MethodPost, "/api/v1/me/decisions/"+string(r.Decision.ID)+"/answer", tc.effect, "", in)
			t.Logf("%s returned HTTP %d after %q", tc.effect, res.Code, tc.constraint)
			if res.Code != http.StatusPreconditionFailed {
				t.Errorf("%s after a thread constraint returned HTTP %d, want 412", tc.effect, res.Code)
			}
			tasks, taskErr := f.s.Tasks(f.ctx, r.Message.Scope, domain.PageQuery{})
			p, policyErr := f.s.Policy(f.ctx, r.Message.Scope)
			if err := errors.Join(taskErr, policyErr); err != nil || len(tasks.Items) != 0 || p.TopicWrite != nil {
				t.Fatalf("stale approval persisted %d tasks and topic authority %t: %v", len(tasks.Items), p.TopicWrite != nil, err)
			}
		})
	}
}

func TestThreadWriteConstraintRecheckedBeforeClaim(t *testing.T) {
	root := t.TempDir()
	f := newFixtureWithRouter(t, directoryRouter(func(text string) directoryRoute {
		if text == noWorkspaceWrites {
			return directoryRoute{intent: routeproposal.AddConstraint, limit: routeproposal.ReadOnly}
		}
		return directoryRoute{operation: domain.WorkspaceWrite}
	}), root)
	worker := f.member(t, "配置负责人", domain.Permanent)
	_ = grantDirectoryForRoute(t, f, worker.ID, root, "directory")
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true,
		AllowPreparation: true, AllowWorkspaceChanges: true}, key("write policy")); err != nil {
		t.Fatal(err)
	}
	r := f.message(t, domain.MessageInput{Content: "请修改文件配置。"}, key("queued scoped write"))
	if r.Task == nil {
		t.Fatal("initial write should be admitted and pending claim")
	}
	var queued domain.Wakeup
	if err := f.db.View(f.ctx, func(reader domain.Reader) error {
		items, err := reader.WakeupQueue(10, domain.Wakeup{})
		if err == nil && len(items) == 1 {
			queued = items[0]
		}
		return err
	}); err != nil || queued.TaskID != r.Task.ID {
		t.Fatalf("setup did not queue the authorized work: %v", err)
	}
	peer := f.member(t, "约束讨论成员", domain.Permanent)
	constraint := f.message(t, domain.MessageInput{ThreadID: r.Message.ThreadID, Content: noWorkspaceWrites,
		RecipientMemberIDs: []domain.ID{peer.ID}}, key("new thread constraint"))
	facts, err := f.s.ThreadState(f.ctx, r.Message.Scope)
	if err != nil || !slices.ContainsFunc(facts, func(fact domain.ThreadFact) bool {
		return fact.TaskID == "" && fact.Kind == domain.ThreadConstraint && fact.SourceMessageID == constraint.Message.ID
	}) {
		t.Fatalf("the new topic restriction was not recorded at topic scope: %+v, %v", facts, err)
	}
	preview, err := f.s.PreviewPolicy(f.ctx, r.Message.Scope, domain.PolicyPreviewInput{Operation: domain.WorkspaceWrite, MemberID: worker.ID})
	if err != nil || preview.Eligible || len(preview.GrantIDs) != 0 || !strings.Contains(preview.Reason, "当前话题约束不允许修改工作区") {
		t.Errorf("preview still offers workspace writes: %+v, %v", preview, err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	var state domain.WakeupState
	waitFor(t, func() bool {
		err := f.db.View(f.ctx, func(reader domain.Reader) error {
			wake, err := reader.Wakeup(queued.ID)
			state = wake.State
			return err
		})
		return err == nil && (state == domain.WakeupSuppressed || state == domain.WakeupSettled)
	})
	runs, runErr := f.s.AgentRuns(f.ctx, r.Message.Scope, worker.ID, domain.PageQuery{})
	attempts, attemptErr := f.s.Attempts(f.ctx, r.Message.Scope, r.Task.ID, domain.PageQuery{})
	if err := errors.Join(runErr, attemptErr); err != nil || state != domain.WakeupSuppressed || len(runs.Items) != 0 || len(attempts.Items) != 0 {
		t.Errorf("queued write reached %s with %d runs and %d attempts: %v", state, len(runs.Items), len(attempts.Items), err)
	}
	if _, err := f.s.StartAttempt(f.ctx, r.Message.Scope, r.Task.ID, domain.AttemptInput{}, key("manual start after constraint")); !errors.Is(err, domain.PreconditionFailed) {
		t.Errorf("manual start with a thread constraint returned %v, want precondition failure", err)
	}
}

func TestMessageOnlyInvestigationAdmitsTextWork(t *testing.T) {
	for _, tc := range []struct {
		name, request string
		directory     bool
	}{
		{"no directory", "请调查本群上面三份答复的分歧，只引用群消息。", false},
		{"directory with a messages-only request", "请调查导出目录是否存在争议。\n只引用群消息。", true},
		{"directory with a chat subject", "请调查本群上面三份答复的分歧。", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixtureWithRouter(t, fixedDirectoryRouter(domain.TextWork), "")
			if !tc.directory {
				project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "群聊项目"}, key("chat project"))
				if err != nil {
					t.Fatal(err)
				}
				channel, err := f.s.CreateChannel(f.ctx, project.ID, domain.ChannelInput{Name: "讨论群"}, key("chat channel"))
				if err != nil {
					t.Fatal(err)
				}
				f.scope = domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
			}
			worker := f.member(t, "调查负责人", domain.Permanent)
			p := domain.PolicyInput{Tier: domain.ChatOnly, Enabled: true, AllowPreparation: true, AllowAutoText: true}
			if tc.directory {
				p.Tier = domain.ReadOnlyCollab
				_ = writeGrant(t, f, worker.ID, "workspace directory")
			}
			if _, err := f.s.SavePolicy(f.ctx, f.scope, p, key("text policy")); err != nil {
				t.Fatal(err)
			}
			r := f.message(t, domain.MessageInput{Content: tc.request}, key("chat investigation"))
			if r.Task == nil || r.Decision != nil {
				t.Fatalf("message-only inquiry did not produce a text task: task=%t decision=%t", r.Task != nil, r.Decision != nil)
			}
			work, err := f.s.Task(f.ctx, r.Message.Scope, r.Task.ID)
			if err != nil || work.WorkspaceWrite || work.Mandate == nil || len(work.Mandate.GrantIDs) != 0 {
				t.Fatalf("message-only inquiry should run without filesystem grants: %+v, %v", work.Mandate, err)
			}
		})
	}
}

func TestCoordinatedWorkspaceWriteDirective(t *testing.T) {
	root := t.TempDir()
	f := newFixtureWithRouter(t, directoryRouter(func(text string) directoryRoute {
		if text == "请分析现有配置，修改文件恢复默认值。" {
			return directoryRoute{operation: domain.WorkspaceWrite}
		}
		return directoryRoute{operation: domain.TextWork}
	}), root)
	worker := f.member(t, "配置负责人", domain.Permanent)
	grant := grantDirectoryForRoute(t, f, worker.ID, root, "directory")
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true,
		AllowPreparation: true, AllowAutoText: true, AllowWorkspaceChanges: true}, key("write policy")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		request string
		write   bool
	}{
		{"请分析现有配置，修改文件恢复默认值。", true},
		{"请分析现有配置，修改文件的是谁。", false},
		{"请分析现有配置，修改文件的风险需要核对。", false},
		{"请分析沟通记录，值班人当时说，修改文件。", false},
	} {
		t.Run(tc.request, func(t *testing.T) {
			r := f.message(t, domain.MessageInput{Content: tc.request}, key(tc.request))
			if r.Task == nil || r.Decision != nil {
				t.Fatalf("request was not admitted: task=%t decision=%t", r.Task != nil, r.Decision != nil)
			}
			work, err := f.s.Task(f.ctx, r.Message.Scope, r.Task.ID)
			if err != nil || work.Mandate == nil {
				t.Fatalf("missing mandate: %v", err)
			}
			var want []domain.ID
			if tc.write {
				want = []domain.ID{grant.ID}
			}
			if work.WorkspaceWrite != tc.write || !slices.Equal(work.Mandate.GrantIDs, want) {
				t.Errorf("workspace_write=%t with %d pinned grants, want %t with %d", work.WorkspaceWrite, len(work.Mandate.GrantIDs), tc.write, len(want))
			}
		})
	}
}

func TestMCPDraftApprovalPinsOnlyTheSelectedReadGrant(t *testing.T) {
	for _, tc := range []struct {
		name, goal, description string
		read, revoke            bool
	}{
		{"active directory", "只读调查导出目录", "读取样本并提交证据", true, false},
		{"messages only", "调查本群的导出报告", "只引用群消息", false, false},
		{"revoked selection", "只读调查导出目录", "读取样本并提交证据", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixtureWithRouter(t, directoryRouter(func(string) directoryRoute {
				return directoryRoute{intent: routeproposal.Discuss}
			}), "")
			worker := f.member(t, "调查负责人", domain.Permanent)
			grant, err := f.s.SaveGrant(f.ctx, f.scope, "", domain.GrantInput{MemberID: worker.ID, Root: t.TempDir(), Scope: domain.ReadOnly}, key("read directory"))
			if err != nil {
				t.Fatal(err)
			}
			other := writeGrant(t, f, worker.ID, "unselected directory")
			for _, g := range []domain.WorkspaceGrant{grant, other} {
				if err := os.WriteFile(filepath.Join(g.Root, "sample.txt"), []byte(g.ID), 0600); err != nil {
					t.Fatal(err)
				}
			}
			origin := f.message(t, domain.MessageInput{Content: "先草拟任务。目标：" + tc.goal + "。" + tc.description,
				RecipientMemberIDs: []domain.ID{worker.ID}}, key("draft discussion")).Message
			finishDiscussion := make(chan struct{})
			f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				at := time.Now().UTC()
				receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at}
				if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
					return receipt, err
				}
				id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
				if err != nil {
					return receipt, err
				}
				if id.TaskID == "" {
					select {
					case <-finishDiscussion:
					case <-ctx.Done():
					}
				} else {
					<-ctx.Done()
				}
				return receipt, nil
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			api := libraryAPI(t, f)
			discussion := nextRun(t, f.p)
			waitFor(t, func() bool {
				_, err := f.s.AuthenticateMember(f.ctx, discussion.MCPToken)
				return err == nil
			})
			readSample := func(req domain.RunRequest, grantID domain.ID) (domain.ToolReadArtifactResult, error) {
				return policyMCP[domain.ToolReadArtifactResult](t, api, req.MCPToken, domain.ToolReadArtifact,
					domain.ToolReadArtifactInput{Path: "sample.txt", ReadGrantID: grantID})
			}
			if _, err := readSample(discussion, grant.ID); !errors.Is(err, domain.Forbidden) {
				t.Fatalf("discussion received workspace access before approval: %v", err)
			}
			draft, err := policyMCP[domain.Task](t, api, discussion.MCPToken, domain.ToolCreateTask,
				domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "draft"}, Title: tc.goal, Description: tc.description, Acceptance: "列出结论"})
			if err != nil {
				t.Fatal(err)
			}
			var operation domain.PolicyOperation
			if tc.read {
				operation = domain.ReadOnlyInvestigation
			}
			d, err := policyMCP[domain.Decision](t, api, discussion.MCPToken, domain.ToolProposeTaskDecision,
				domain.ToolProposeDecisionInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "proposal"}, TaskID: draft.ID, Question: "是否批准这个草稿？", PolicyOperation: operation})
			if err != nil {
				t.Fatal(err)
			}
			var wanted domain.ID
			if tc.read {
				wanted = grant.ID
				if d.Question.PolicyOperation != domain.ReadOnlyInvestigation {
					t.Errorf("readonly directory draft offered operation %q", d.Question.PolicyOperation)
				}
			}
			choice := slices.IndexFunc(d.Question.Options, func(o domain.DecisionOption) bool {
				return o.Effect == "authorize" && o.MemberID == worker.ID && o.GrantID == wanted
			})
			if choice < 0 {
				t.Error("approval did not offer the expected grant")
				choice = slices.IndexFunc(d.Question.Options, func(o domain.DecisionOption) bool { return o.Effect == "authorize" })
				if choice < 0 {
					t.FailNow()
				}
			}
			for _, option := range d.Question.Options {
				if option.Effect == "authorize_permanent" || (!tc.read && option.GrantID != "") {
					t.Errorf("draft offered authority outside the current task: %+v", option)
				}
			}
			if tc.revoke {
				if _, err := f.s.RevokeGrant(f.ctx, f.scope, grant.ID, key("revoke selected grant")); err != nil {
					t.Fatal(err)
				}
			}
			answer := libraryRequest(t, api, http.MethodPost, "/api/v1/me/decisions/"+string(d.ID)+"/answer", "approve-draft", "",
				domain.AnswerInput{Version: d.Version, OptionIndex: &choice})
			if tc.revoke {
				work, err := f.s.Task(f.ctx, origin.Scope, draft.ID)
				if answer.Code != http.StatusPreconditionFailed || err != nil || work.Mandate != nil || work.Assignment != nil {
					t.Errorf("revoked draft selection returned HTTP %d, mandate=%t assignment=%t: %v", answer.Code, work.Mandate != nil, work.Assignment != nil, err)
				}
				return
			}
			approved := libraryResponse[domain.Decision](t, answer, http.StatusOK)
			work, err := f.s.Task(f.ctx, origin.Scope, draft.ID)
			var expected []domain.ID
			if wanted != "" {
				expected = []domain.ID{wanted}
			}
			if err != nil || work.WorkspaceWrite || work.Mandate == nil || work.Mandate.OriginMessageID != approved.AnswerMessageID ||
				!slices.Equal(work.Mandate.GrantIDs, expected) {
				t.Errorf("approved draft did not pin exactly the selected directory: %+v, %v", work.Mandate, err)
			}
			p, err := f.s.Policy(f.ctx, origin.Scope)
			if err != nil || p.TopicRead != nil {
				t.Errorf("one-off approval extended topic authority: %v", err)
			}
			close(finishDiscussion)
			run := nextRun(t, f.p)
			var identity domain.ExecutionIdentity
			waitFor(t, func() bool {
				var err error
				identity, err = f.s.AuthenticateMember(f.ctx, run.MCPToken)
				return err == nil && identity.TaskID == draft.ID
			})
			read, err := readSample(run, grant.ID)
			if tc.read {
				if err != nil || read.Text == nil || *read.Text != string(grant.ID) {
					t.Errorf("approved MCP read of the selected directory failed: %v", err)
				}
			} else if !errors.Is(err, domain.Forbidden) {
				t.Errorf("text-only draft received a workspace read: %v", err)
			}
			if _, err := readSample(run, other.ID); !errors.Is(err, domain.Forbidden) {
				t.Errorf("unselected directory was readable: %v", err)
			}
			content := "越权写入"
			if _, err := policyMCP[domain.ArtifactVersion](t, api, run.MCPToken, domain.ToolPublishArtifact,
				domain.ToolPublishInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "write-outside-mandate"},
					PublishInput: domain.PublishInput{Name: "草稿调查", Content: &content, WriteGrantID: other.ID, WritePath: "changed.txt"}}); !errors.Is(err, domain.Forbidden) {
				t.Errorf("read-only task could write in the workspace: %v", err)
			}
			if _, err := os.Stat(filepath.Join(other.Root, "changed.txt")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the denied tool call had a filesystem effect: %v", err)
			}
		})
	}
}

func policyMCP[T any](t *testing.T, api *http.Server, token string, name domain.ToolName, input any) (T, error) {
	t.Helper()
	res := libraryRequest(t, api, http.MethodPost, domain.MemberMCPPath, "", token, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": input},
	})
	wire := libraryResponse[struct {
		Result struct {
			IsError bool                    `json:"isError"`
			Content []struct{ Text string } `json:"content"`
		}
	}](t, res, http.StatusOK)
	var out T
	if len(wire.Result.Content) != 1 {
		t.Fatalf("unexpected MCP %s response: %s", name, res.Body.String())
	}
	payload := []byte(wire.Result.Content[0].Text)
	if wire.Result.IsError {
		var problem domain.Problem
		if err := json.Unmarshal(payload, &problem); err != nil {
			t.Fatal(err)
		}
		return out, problem
	}
	err := json.Unmarshal(payload, &out)
	return out, err
}
