package platform_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

func directoryAuthorityFixture(t *testing.T, router platform.MessageRouter) (fixture, *http.Server, domain.WorkspaceGrant) {
	t.Helper()
	root := t.TempDir()
	f := newFixtureWithRouter(t, router, root)
	worker := f.member(t, "执行成员", domain.Permanent)
	api := libraryAPI(t, f)
	path := channelAPI(f.scope)
	grant := libraryResponse[domain.WorkspaceGrant](t, libraryRequest(t, api, http.MethodPost, path+"/workspace-grants", "directory", "",
		domain.GrantInput{MemberID: worker.ID, Root: root, Scope: domain.ReadWrite}), http.StatusCreated)
	if err := os.WriteFile(filepath.Join(grant.Root, "sample.txt"), []byte(investigationSample), 0600); err != nil {
		t.Fatal(err)
	}
	libraryResponse[domain.Policy](t, libraryRequest(t, api, http.MethodPut, path+"/policy", "authorized-write", "",
		domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true, AllowPreparation: true, AllowAutoText: true, AllowWorkspaceChanges: true}), http.StatusOK)
	return f, api, grant
}

func TestChatReadExclusionFencesReadWriteGrant(t *testing.T) {
	for _, tc := range []struct {
		name, content, goal string
		want                domain.PolicyOperation
	}{
		{name: "direct rejection", content: "请修改代码，不要读取工作区。"},
		{name: "read guard fences a read-write grant", content: "请修改代码，但无论如何也不许访问工作区。"},
		{name: "attention excludes read and write grant", content: "请修改代码。注意：本轮不要读取工作区。"},
		{name: "read rejection before confirmation", content: "请修改文件。先不要读取工作区，等我确认，可以吗？"},
		{name: "read rejection before materials question", content: "请修改文件。先不要读取工作区，等我确认，下一步还需要哪些资料？"},
		{name: "attached contrast rejection", content: "请修改代码，但不要读取工作区。"},
		{name: "inline contrast rejection", content: "请修改代码但不要读取工作区。"},
		{name: "multiple inline contrasts rejection", content: "请修改代码但是先讨论风险不过本次不要读取工作区。"},
		{name: "read restriction before write", content: "请整理交付内容，不过本次不要读取工作区，请修改代码。"},
		{name: "coordinated edit with read exclusion", content: "请修复构建错误，并修改文件 README.md，不要读取工作区。"},
		{name: "original objective", content: "按刚才讨论的开始做。补充说明：“引用待补全", goal: "目标：请修改代码，不要读取工作区。"},
		{name: "read only excludes write", content: "请修改配置。工作区只读。"},
		{name: "conditioning read keeps unconditional write exclusion", content: "请修改代码。若目录没有授权，先不要读取工作区但本轮禁止修改任何文件。"},
		{name: "ordinary write", content: "请修改代码。", want: domain.WorkspaceWrite},
		{name: "quoted rejection", content: "请修改代码。'不要读取工作区'只是群里的例句。", want: domain.WorkspaceWrite},
		{name: "question about a read restriction", content: "请修改文件。先不要读取工作区是上次的要求吗？", want: domain.WorkspaceWrite},
		{name: "quoted read rejection before confirmation", content: "请修改文件。旧例是'先不要读取工作区，等我确认'，可以吗？", want: domain.WorkspaceWrite},
		{name: "conditional read rejection before confirmation", content: "请修改文件。若目录没有授权，先不要读取工作区，等我确认，可以吗？", want: domain.WorkspaceWrite},
		{name: "quoted contrast rejection", content: "请修改代码，但‘不要读取工作区’是旧例。", want: domain.WorkspaceWrite},
		{name: "conditional rejection", content: "请修改代码。若目录没有授权，不要读取工作区。", want: domain.WorkspaceWrite},
		{name: "conditional contrast rejection", content: "请修改代码，但若目录没有授权，不要读取工作区。", want: domain.WorkspaceWrite},
		{name: "multiple inline contrasts conditional rejection", content: "请修改代码但是先核对规则不过若目录没有授权，不要读取工作区。", want: domain.WorkspaceWrite},
		{name: "explicit read only", content: "请只读调查工作区，不要修改文件或写入工作区。", want: domain.ReadOnlyInvestigation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, api, grant := directoryAuthorityFixture(t, testMessageRouter(fixtureDiscussion))
			in := domain.MessageInput{Content: tc.content}
			if tc.goal != "" {
				goal := f.routedMessage(t, domain.MessageInput{Content: tc.goal}, key("goal"), fixtureRouteSpec{Intent: routeproposal.Discuss})
				in.ReplyToMessageID = goal.Message.ID
			}
			need := routeproposal.WorkspaceWrite
			if tc.want == domain.ReadOnlyInvestigation {
				need = routeproposal.WorkspaceRead
			}
			route := fixtureRouteSpec{Intent: routeproposal.NewWork, Need: need, Target: routeproposal.CurrentProjectRoot,
				ObjectiveText: tc.goal}
			request := readInvestigationChat(t, routeFixtureAPI(f, api, route), f.scope, "request", in)
			scope := request.Message.Scope
			if request.Task == nil {
				d := request.Decision
				if tc.want != "" || request.Message.Route == nil || request.Message.Route.Status != domain.MessageRouteClarification ||
					len(request.Deliveries) != 0 || d == nil || d.SourceMessageID != request.Message.ID ||
					d.Status != domain.DecisionOpen || !strings.Contains(d.Question.Text, "工作区") || len(d.Question.Options) != 1 ||
					d.Question.Options[0].Effect != "dismiss" || d.Question.Options[0].GrantID != "" {
					t.Fatalf("unexpected directory admission response: task=%t, decision=%+v", request.Task != nil, request.Decision)
				}
				tasks := libraryResponse[domain.Page[domain.Task]](t, libraryRequest(t, api, http.MethodGet,
					channelAPI(scope)+"/tasks", "", "", nil), http.StatusOK)
				if len(tasks.Items) != 0 {
					t.Fatal("denied directory request persisted a task")
				}
				t.Log("HTTP 201 saved the request as a clarification without directory authority")
				if tc.goal == "" {
					follow := readInvestigationChat(t, routeFixtureAPI(f, api, fixtureRouteSpec{Intent: routeproposal.NewWork}),
						scope, "follow-up", domain.MessageInput{Content: "请整理群消息，只提交文字摘要。"})
					if follow.Task == nil || follow.Decision != nil {
						t.Fatal("preauthorized text follow-up was not admitted")
					}
					checkDirectoryRun(t, f, api, follow.Task.ID, grant, domain.TextWork)
				}
				return
			}
			path := channelAPI(scope) + "/tasks/" + string(request.Task.ID)
			work := libraryResponse[domain.TaskDetails](t, libraryRequest(t, api, http.MethodGet, path, "", "", nil), http.StatusOK)
			if work.Mandate == nil {
				t.Fatal("admitted task had no mandate")
			}
			if tc.want == "" {
				t.Fatalf("HTTP 201 auto-admitted a request excluding read: workspace_write=%t, grant_count=%d, issued_directory=%t",
					work.WorkspaceWrite, len(work.Mandate.GrantIDs), slices.Contains(work.Mandate.GrantIDs, grant.ID))
			}
			if request.Decision != nil || work.WorkspaceWrite != (tc.want == domain.WorkspaceWrite) || !slices.Equal(work.Mandate.GrantIDs, []domain.ID{grant.ID}) {
				t.Fatalf("unexpected preauthorized directory mandate: %+v", work.Mandate)
			}
			checkDirectoryRun(t, f, api, work.ID, grant, tc.want)
		})
	}
}

func checkDirectoryRun(t *testing.T, f fixture, api *http.Server, task domain.ID, grant domain.WorkspaceGrant, op domain.PolicyOperation) {
	t.Helper()
	ready := make(chan struct{})
	f.p.run = func(ctx context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		close(ready)
		<-ctx.Done()
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	req := nextRun(t, f.p)
	select {
	case <-ready:
	case <-time.After(4 * time.Second):
		t.Fatal("offline execution did not become ready")
	}
	identity, err := f.s.AuthenticateMember(f.ctx, req.MCPToken)
	if err != nil || identity.TaskID != task {
		t.Fatalf("unexpected execution identity: %+v, %v", identity, err)
	}
	read, err := policyMCP[domain.ToolReadArtifactResult](t, api, req.MCPToken, domain.ToolReadArtifact,
		domain.ToolReadArtifactInput{ReadGrantID: grant.ID, Path: "sample.txt"})
	t.Logf("operation=%s, MCP returned directory bytes=%t, error=%v", op, read.Text != nil, err)
	if op == domain.TextWork {
		if !errors.Is(err, domain.Forbidden) || read.Text != nil {
			t.Fatalf("text work could read directory bytes: %t, %v", read.Text != nil, err)
		}
		return
	}
	if err != nil || read.Text == nil || *read.Text != investigationSample {
		t.Fatalf("authorized read did not return the fixture bytes: %v", err)
	}
	content := "本地写入样本"
	_, err = policyMCP[domain.ArtifactVersion](t, api, req.MCPToken, domain.ToolPublishArtifact,
		domain.ToolPublishInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "write-sample"},
			PublishInput: domain.PublishInput{Name: "本地成果", Content: &content, WriteGrantID: grant.ID, WritePath: "changed.txt"}})
	written, diskErr := os.ReadFile(filepath.Join(grant.Root, "changed.txt"))
	t.Logf("operation=%s, MCP wrote directory bytes=%t, error=%v", op, diskErr == nil, err)
	if op == domain.WorkspaceWrite {
		if err != nil || diskErr != nil || string(written) != content {
			t.Fatalf("authorized write did not persist fixture bytes: %v, %v", err, diskErr)
		}
	} else if !errors.Is(err, domain.Forbidden) || !errors.Is(diskErr, os.ErrNotExist) {
		t.Fatalf("read-only task could write directory bytes: %v, %v", err, diskErr)
	}
}

func TestReadExclusionFencesDirectoryClaimAndResume(t *testing.T) {
	for _, operation := range []struct {
		name, request string
		op            domain.PolicyOperation
	}{
		{"write", "请修改代码。", domain.WorkspaceWrite},
		{"read", "请调查工作区的样本。", domain.ReadOnlyInvestigation},
	} {
		for _, linked := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/linked=%t", operation.name, linked), func(t *testing.T) {
				const restriction = "约束：不要读取工作区。"
				f, api, grant := directoryAuthorityFixture(t, directoryRouter(func(text string) directoryRoute {
					if text == restriction {
						return directoryRoute{intent: routeproposal.AddConstraint, limit: routeproposal.NoAccess}
					}
					return directoryRoute{operation: operation.op}
				}))
				admitted := readSettledInvestigationChat(t, f, api, f.scope, "admit", domain.MessageInput{Content: operation.request})
				if admitted.Task == nil || admitted.Decision != nil {
					t.Fatal("fixture did not admit directory work before the constraint")
				}
				scope := admitted.Message.Scope
				path := channelAPI(scope) + "/tasks/" + string(admitted.Task.ID)
				if !linked {
					f.message(t, domain.MessageInput{Content: "只讨论：" + restriction}, key("unlinked restriction"))
					checkDirectoryRun(t, f, api, admitted.Task.ID, grant, operation.op)
					return
				}
				constraint, err := f.s.AddWorkInput(f.ctx, scope, admitted.Task.ID, domain.WorkInput{
					Content: restriction, Constraint: restriction, DirectoryLimit: domain.WorkNoDirectory,
				}, key("task restriction"))
				if err != nil {
					t.Fatal(err)
				}
				reopenFixture(t, &f)
				api = libraryAPI(t, f)
				inputs := libraryResponse[domain.Page[domain.TaskWorkInput]](t, libraryRequest(t, api, http.MethodGet, path+"/work-inputs", "", "", nil), http.StatusOK)
				if len(inputs.Items) != 1 || inputs.Items[0].SourceMessageID != constraint.SourceMessageID ||
					inputs.Items[0].Constraint != restriction || inputs.Items[0].TaskRevision <= admitted.Task.Revision {
					t.Fatal("task constraint did not persist at the new revision")
				}

				work := libraryResponse[domain.TaskDetails](t, libraryRequest(t, api, http.MethodGet, path, "", "", nil), http.StatusOK)
				if work.Mandate == nil || !slices.Equal(work.Mandate.GrantIDs, []domain.ID{grant.ID}) {
					t.Fatal("fixture lost the preexisting directory mandate")
				}
				if err := f.s.Start(f.ctx); err != nil {
					t.Fatal(err)
				}
				waitFor(t, func() bool {
					return f.db.View(f.ctx, func(r domain.Reader) error {
						queue, err := r.WakeupQueue(10, domain.Wakeup{})
						if err == nil && len(queue) != 0 {
							return domain.Unavailable
						}
						if err != nil {
							return err
						}
						active, err := r.ActiveTurns()
						if err == nil && len(active) != 0 {
							return domain.Unavailable
						}
						return err
					}) == nil
				})
				attempts := libraryResponse[domain.Page[domain.Attempt]](t, libraryRequest(t, api, http.MethodGet, path+"/attempts", "", "", nil), http.StatusOK)
				if len(attempts.Items) != 0 {
					t.Errorf("queue claimed %d attempts after the persisted read exclusion", len(attempts.Items))
				}
				start := libraryRequest(t, api, http.MethodPost, path+"/attempts", "resume", "", domain.AttemptInput{})
				if start.Code != http.StatusPreconditionFailed {
					t.Errorf("manual resume returned HTTP %d, want 412", start.Code)
				}
				t.Logf("persisted constraint, claimed attempts=%d, manual resume HTTP %d", len(attempts.Items), start.Code)
			})
		}
	}
}

func TestRevokedGrantFencesPendingDirectoryDecision(t *testing.T) {
	for _, tc := range []struct {
		op      domain.PolicyOperation
		request string
	}{
		{domain.WorkspaceWrite, "请修改代码。"},
		{domain.ReadOnlyInvestigation, "请调查工作区的样本。"},
	} {
		t.Run(string(tc.op), func(t *testing.T) {
			f, api, grant := directoryAuthorityFixture(t, directoryRouter(func(text string) directoryRoute {
				if text == tc.request {
					return directoryRoute{operation: tc.op}
				}
				return directoryRoute{intent: routeproposal.AddConstraint, limit: routeproposal.NoAccess}
			}))
			libraryResponse[domain.Policy](t, libraryRequest(t, api, http.MethodPut, channelAPI(f.scope)+"/policy", "require-approval", "",
				domain.PolicyInput{Tier: domain.AuthorizedWrite}), http.StatusOK)
			pending := readSettledInvestigationChat(t, f, api, f.scope, "pending", domain.MessageInput{Content: tc.request})
			d := pending.Decision
			if pending.Task != nil || d == nil || d.Question.PolicyOperation != tc.op {
				t.Fatal("fixture did not offer a directory choice before the constraint")
			}
			choice := slices.IndexFunc(d.Question.Options, func(option domain.DecisionOption) bool {
				return option.Effect == "authorize" && option.GrantID == grant.ID
			})
			if choice < 0 {
				t.Fatal("fixture did not offer a one-time directory choice")
			}
			scope := pending.Message.Scope
			if _, err := f.s.RevokeGrant(f.ctx, scope, grant.ID, key("revoke before reply")); err != nil {
				t.Fatal(err)
			}
			answerPath := "/api/v1/me/decisions/" + string(d.ID) + "/answer"
			answer := libraryRequest(t, api, http.MethodPost, answerPath, "answer-stale-choice", "", domain.AnswerInput{Version: d.Version, OptionIndex: &choice})
			tasks := libraryResponse[domain.Page[domain.Task]](t, libraryRequest(t, api, http.MethodGet,
				channelAPI(scope)+"/tasks", "", "", nil), http.StatusOK)
			if answer.Code != http.StatusPreconditionFailed || len(tasks.Items) != 0 {
				t.Fatalf("stale approval returned HTTP %d with %d tasks", answer.Code, len(tasks.Items))
			}

		})
	}
}
