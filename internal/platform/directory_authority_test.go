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
	read, err := policyMCP[domain.ToolReadWorkspaceFileResult](t, api, req.MCPToken, domain.ToolReadWorkspaceFile,
		domain.ToolReadWorkspaceFileInput{ReadGrantID: grant.ID, Path: "sample.txt"})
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
	_, err = policyMCP[domain.ToolWriteWorkspaceFileResult](t, api, req.MCPToken, domain.ToolWriteWorkspaceFile,
		domain.ToolWriteWorkspaceFileInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "write-sample"},
			Content: content, WriteGrantID: grant.ID, Path: "changed.txt"})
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

func requestProjectWork(t *testing.T, f fixture, name string, write bool) domain.Decision {
	t.Helper()
	need, content := routeproposal.WorkspaceRead, "请只读调查项目里的样本。"
	if write {
		need, content = routeproposal.WorkspaceWrite, "请修改当前项目并运行检查。"
	}
	result := f.routedMessage(t, domain.MessageInput{Content: content}, key(name), consoleProjectRootRoute(need))
	if result.Task != nil || result.Decision == nil || len(result.Decision.Question.Options) != 2 ||
		result.Decision.Question.Options[0].Effect != "authorize_project" || result.Decision.Question.Options[1].Effect != "dismiss" {
		t.Fatalf("expected a single task-scoped choice, got task=%v decision=%+v", result.Task, result.Decision)
	}
	return *result.Decision
}

func TestProjectWorkspaceApprovalPinsOnlyCurrentTask(t *testing.T) {
	for _, write := range []bool{false, true} {
		t.Run(fmt.Sprintf("write=%t", write), func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "sample.txt"), []byte(investigationSample), 0600); err != nil {
				t.Fatal(err)
			}
			f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
			worker := f.member(t, "负责人", domain.Permanent)
			authorizeRoutePolicy(t, f)
			d := requestProjectWork(t, f, "first", write)
			grants, err := f.s.Grants(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(grants.Items) != 0 {
				t.Fatalf("project selection gave file access: %+v %v", grants, err)
			}
			idx := 0
			approval := domain.AnswerInput{Version: d.Version, OptionIndex: &idx}
			receipt, err := f.s.AnswerDecision(f.ctx, d.ID, approval, key("approve"))
			if err != nil {
				t.Fatal(err)
			}
			reopenFixture(t, &f)
			replay, err := f.s.AnswerDecision(f.ctx, d.ID, approval, key("replay"))
			if err != nil || replay.AnswerID != receipt.AnswerID {
				t.Fatalf("approval replay: %v", err)
			}
			tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(tasks.Items) != 1 {
				t.Fatalf("task count %d: %v", len(tasks.Items), err)
			}
			grants, err = f.s.Grants(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(grants.Items) != 1 {
				t.Fatalf("access count %d: %v", len(grants.Items), err)
			}
			g := grants.Items[0]
			if !g.TaskOnly || g.MemberID != worker.ID || (g.Scope == domain.ReadWrite) != write || g.ResolvedRoot != g.Root {
				t.Fatalf("project scope %+v", g)
			}
			next := requestProjectWork(t, f, "next", write)
			if next.Question.Options[0].GrantID != g.ID {
				t.Fatal("the next task did not ask to reuse the exact resource")
			}
			op := domain.ReadOnlyInvestigation
			if write {
				op = domain.WorkspaceWrite
			}
			checkDirectoryRun(t, f, libraryAPI(t, f), tasks.Items[0].ID, g, op)
			if _, err = f.s.RevokeGrant(f.ctx, f.scope, g.ID, key("revoke")); err != nil {
				t.Fatal(err)
			}
			pending, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(pending.Items) != 0 {
				t.Fatalf("revoked choice remains available: %+v %v", pending.Items, err)
			}
			if _, err = f.s.AnswerDecision(f.ctx, next.ID, domain.AnswerInput{Version: next.Version, OptionIndex: &idx}, key("approve stale")); !errors.Is(err, domain.PreconditionFailed) {
				t.Fatalf("stale grant approved: %v", err)
			}
			if _, err = f.s.StartAttempt(f.ctx, f.scope, tasks.Items[0].ID, domain.AttemptInput{}, key("resume")); err == nil {
				t.Fatal("resumed a revoked attempt")
			}
		})
	}
}

func TestProjectWorkspaceRejectsReplacedDirectoryAndReadOnlyWorker(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "project")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	worker := f.member(t, "负责人", domain.Permanent)
	d := requestProjectWork(t, f, "before rename", true)
	if err := os.Rename(root, filepath.Join(parent, "old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	idx := 0
	if _, err := f.s.AnswerDecision(f.ctx, d.ID, domain.AnswerInput{Version: d.Version, OptionIndex: &idx}, key("late approval")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("directory replacement: %v", err)
	}
	if _, err := f.s.SaveGrant(f.ctx, f.scope, "", domain.GrantInput{Root: root, Scope: domain.ReadOnly, MemberID: worker.ID}, key("read only")); err != nil {
		t.Fatal(err)
	}
	authorizeRoutePolicy(t, f)
	result := f.routedMessage(t, domain.MessageInput{Content: "请修改当前项目。"}, key("restricted"), consoleProjectRootRoute(routeproposal.WorkspaceWrite))
	if result.Task != nil || result.Decision == nil || len(result.Decision.Question.Options) != 1 || result.Decision.Question.Options[0].Effect != "dismiss" {
		t.Fatalf("read only project got a write option: %+v", result)
	}
}

func TestProjectWorkspaceChatWithoutFolder(t *testing.T) {
	f := newFixture(t)
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "讨论项目", CreateDefaultChannel: true}, key("blank"))
	if err != nil {
		t.Fatal(err)
	}
	f.scope = domain.Scope{ProjectID: project.ID, ChannelID: project.DefaultChannelID}
	f.member(t, "文档负责人", domain.Permanent)
	chat := f.routedMessage(t, domain.MessageInput{Content: "只讨论，不修改文件"}, key("chat"), fixtureRouteSpec{Intent: routeproposal.Discuss})
	if chat.Task != nil || chat.Decision != nil || len(chat.Deliveries) != 1 {
		t.Fatalf("chat: %+v", chat)
	}
	request := f.routedMessage(t, domain.MessageInput{Content: "请调查项目文件。"}, key("investigate"), consoleProjectRootRoute(routeproposal.WorkspaceRead))
	if request.Task != nil || request.Decision == nil || !strings.Contains(request.Decision.Question.Text, "没有文件夹") || len(request.Decision.Question.Options) != 1 || request.Decision.Question.Options[0].Effect != "dismiss" {
		t.Fatalf("folderless request: %+v", request)
	}
}

type projectProbeProvider struct {
	*testProvider
	stopped chan string
}

func (*projectProbeProvider) SupportsNativeExecution(id string) bool { return id == "test" }
func (*projectProbeProvider) InspectNativeWorker(context.Context, domain.NativeWorkerIdentity) (domain.ProcessState, error) {
	return domain.ProcessMatching, nil
}
func (p *projectProbeProvider) Cancel(_ context.Context, _ domain.ProcessIdentity, token string) error {
	select {
	case p.stopped <- token:
	default:
	}
	return nil
}

func TestProjectWorkspaceRevocationStopsNativeWorkerAndRetainsClaim(t *testing.T) {
	root := t.TempDir()
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	worker := f.member(t, "执行者", domain.Permanent)
	grant := grantDirectoryForRoute(t, f, worker.ID, root, "trusted")
	authorizeRoutePolicy(t, f)
	service := &projectProbeProvider{testProvider: f.p, stopped: make(chan string, 1)}
	f.executor = service
	reopenFixture(t, &f)
	result := f.routedMessage(t, domain.MessageInput{Content: "请修复项目中的计算错误。"}, key("request"), consoleProjectRootRoute(routeproposal.WorkspaceWrite))
	if result.Task == nil || result.Decision != nil {
		t.Fatal("expected a trusted project task")
	}
	bound := make(chan domain.ExecutionIdentity, 1)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		receipt := domain.ExecutionReceipt{State: domain.RunUnknown, Process: process}
		if req.NativeScope == nil || len(req.NativeScope.Roots) != 1 || !req.NativeScope.Roots[0].Writable || req.NativeScope.Roots[0].GrantID != grant.ID || req.CWD != grant.ResolvedRoot {
			return receipt, errors.New("未按任务绑定原生执行范围")
		}
		if err := emit(domain.ProviderEvent{Process: &process}); err != nil {
			return receipt, err
		}
		lease := domain.NativeWorkerLease{ScopeHash: req.NativeScope.Fingerprint(), Worker: domain.NativeWorkerIdentity{
			PID: process.PID + 1, BootID: process.BootID, StartedAt: "probe", PIDNamespace: "123", NetworkNamespace: "456", LandlockABI: 8}}
		if err := emit(domain.ProviderEvent{NativeWorker: &lease}); err != nil {
			return receipt, err
		}
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{NativeSessionID: "prior", AcceptedAt: &at}); err != nil {
			return receipt, err
		}
		owner, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return receipt, err
		}
		bound <- owner
		<-ctx.Done()
		return receipt, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	var id domain.ExecutionIdentity
	select {
	case id = <-bound:
	case <-time.After(8 * time.Second):
		t.Fatal("missing native lease")
	}
	run, err := f.s.AgentRun(f.ctx, id.TurnID)
	if err != nil || !strings.Contains(run.WorkspaceAccess, "物理目录锁") {
		t.Fatalf("missing execution boundary: %q %v", run.WorkspaceAccess, err)
	}
	if _, err = f.s.RevokeGrant(f.ctx, f.scope, grant.ID, key("revoke")); err != nil {
		t.Fatal(err)
	}
	select {
	case token := <-service.stopped:
		if token != id.ClaimToken {
			t.Fatal("stopped unrelated turn")
		}
	default:
		t.Fatal("active worker was not stopped")
	}
	run, err = f.s.AgentRun(f.ctx, id.TurnID)
	if err != nil || run.State != domain.RunCancelRequested {
		t.Fatalf("pending stop: %v %v", run.State, err)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		claims, err := r.Claims(id.TurnID)
		if err == nil && (len(claims) != 1 || claims[0].Key != grant.ResourceKey) {
			return errors.New("取消确认前释放了写锁")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	text := "not allowed"
	_, err = f.s.CallMemberTool(f.ctx, id, domain.MemberCall{Name: domain.ToolWriteWorkspaceFile, PayloadSHA256: key("late").PayloadSHA256, Input: domain.ToolWriteWorkspaceFileInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "late"}, WriteGrantID: grant.ID, Path: "late.txt", Content: text}})
	if err == nil {
		t.Fatal("revoked session could still write")
	}
	if _, err = os.Stat(filepath.Join(root, "late.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("revoked write changed disk")
	}
}

func TestProjectWorkspaceHandoverRequiresExplicitMatchingAccess(t *testing.T) {
	for _, mode := range []string{"transfer", "member left", "revoked", "new read-only restriction"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
			a := f.member(t, "原负责人", domain.Temporary)
			authorizeRoutePolicy(t, f)
			initial := requestProjectWork(t, f, "first", true)
			idx := 0
			if _, err := f.s.AnswerDecision(f.ctx, initial.ID, domain.AnswerInput{Version: initial.Version, OptionIndex: &idx}, key("approve")); err != nil {
				t.Fatal(err)
			}
			tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(tasks.Items) != 1 {
				t.Fatalf("task count %d: %v", len(tasks.Items), err)
			}
			task := tasks.Items[0]
			b := f.member(t, "接手人", domain.Permanent)
			if mode == "member left" {
				if _, err := f.s.LeaveMember(f.ctx, f.scope, a.ID, key("leave")); err != nil {
					t.Fatal(err)
				}
			} else {
				f.routedMessage(t, domain.MessageInput{TaskID: task.ID, Content: "请接手修改并测试", RecipientMemberIDs: []domain.ID{b.ID}}, key("transfer"), fixtureRouteSpec{})
			}
			pending, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(pending.Items) != 1 {
				t.Fatalf("handover proposal %+v: %v", pending.Items, err)
			}
			d := pending.Items[0]
			if len(d.Question.Options) < 2 || d.Question.Options[0].MemberID != b.ID || !strings.Contains(d.Question.Options[0].Label, "仅本任务") {
				t.Fatalf("missing explicit workspace choice: %+v", d.Question.Options)
			}
			before, err := f.s.Grants(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(before.Items) != 1 || before.Items[0].MemberID != a.ID {
				t.Fatalf("access changed before approval: %+v %v", before.Items, err)
			}
			switch mode {
			case "revoked":
				if _, err := f.s.RevokeGrant(f.ctx, f.scope, before.Items[0].ID, key("stop")); err != nil {
					t.Fatal(err)
				}
			case "new read-only restriction":
				if _, err := f.s.SaveGrant(f.ctx, f.scope, "", domain.GrantInput{MemberID: b.ID, Root: root, Scope: domain.ReadOnly}, key("new restriction")); err != nil {
					t.Fatal(err)
				}
			}
			_, approvalErr := f.s.AnswerDecision(f.ctx, d.ID, domain.AnswerInput{Version: d.Version, OptionIndex: &idx}, key("approve transfer"))
			result, err := f.s.Task(f.ctx, f.scope, task.ID)
			if err != nil || result.Mandate == nil {
				t.Fatalf("mandate missing: %v", err)
			}
			if mode == "revoked" || mode == "new read-only restriction" {
				if !errors.Is(approvalErr, domain.PreconditionFailed) || result.Mandate.AssigneeMemberID != a.ID {
					t.Fatalf("stale handover changed owner: %+v %v", result.Mandate, approvalErr)
				}
				return
			}
			if approvalErr != nil || result.Mandate.AssigneeMemberID != b.ID || result.Mandate.AuthorityGeneration != 2 || len(result.Mandate.GrantIDs) != 1 {
				t.Fatalf("handover result: %+v %v", result.Mandate, approvalErr)
			}
			after, err := f.s.Grants(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(after.Items) != 2 || !slices.ContainsFunc(after.Items, func(g domain.WorkspaceGrant) bool {
				return g.ID == result.Mandate.GrantIDs[0] && g.TaskOnly && g.MemberID == b.ID && g.ResourceKey == before.Items[0].ResourceKey
			}) {
				t.Fatalf("new grant does not match: %+v %v", after.Items, err)
			}
		})
	}
}

func TestProjectWorkspaceConcurrentApprovalsSerializeSameRoot(t *testing.T) {
	root := t.TempDir()
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	f.member(t, "项目执行人", domain.Permanent)
	authorizeRoutePolicy(t, f)
	decisions := []domain.Decision{requestProjectWork(t, f, "first task", true), requestProjectWork(t, f, "second task", true)}
	for _, d := range decisions {
		idx := 0
		if _, err := f.s.AnswerDecision(f.ctx, d.ID, domain.AnswerInput{Version: d.Version, OptionIndex: &idx}, key("answer "+string(d.ID))); err != nil {
			t.Fatal(err)
		}
	}
	grants, err := f.s.Grants(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(grants.Items) != 1 || !grants.Items[0].TaskOnly {
		t.Fatalf("resource identity: %+v %v", grants.Items, err)
	}
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 2 {
		t.Fatalf("expected two separately approved tasks: %v %v", len(tasks.Items), err)
	}
	entered := make(chan domain.ExecutionIdentity, 2)
	release := make(chan struct{}, 1)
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
		entered <- id
		select {
		case <-release:
			return receipt, nil
		case <-ctx.Done():
			return receipt, ctx.Err()
		}
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	next := func() domain.ExecutionIdentity {
		t.Helper()
		select {
		case id := <-entered:
			return id
		case <-time.After(8 * time.Second):
			t.Fatal("approved task did not start")
		}
		return domain.ExecutionIdentity{}
	}
	first := next()
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		active, err := r.ActiveTurns()
		if err != nil {
			return err
		}
		if len(active) != 1 || active[0].ID != first.TurnID {
			return errors.New("出现并行写入")
		}
		pending, err := r.WakeupQueue(10, domain.Wakeup{})
		if err != nil {
			return err
		}
		if len(pending) != 1 || pending[0].TaskID == first.TaskID {
			return errors.New("未保留第二项待执行任务")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	release <- struct{}{}
	second := next()
	if second.TaskID == first.TaskID || second.SessionID == first.SessionID {
		t.Fatal("new work reused the previous task session")
	}
}

func TestProjectWorkspaceApprovalDoesNotTransferToOtherWork(t *testing.T) {
	for _, mode := range []string{"delegate", "split", "completed"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
			owner := f.member(t, "负责人", domain.Permanent)
			_, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true, AllowPreparation: true, AllowWorkspaceChanges: true, DiscussionBudget: 4}, key("policy"))
			if err != nil {
				t.Fatal(err)
			}
			decision := requestProjectWork(t, f, "new", true)
			idx := 0
			if _, err := f.s.AnswerDecision(f.ctx, decision.ID, domain.AnswerInput{Version: decision.Version, OptionIndex: &idx}, key("approve")); err != nil {
				t.Fatal(err)
			}
			tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(tasks.Items) != 1 {
				t.Fatalf("task count %d: %v", len(tasks.Items), err)
			}
			task := tasks.Items[0]
			grants, err := f.s.Grants(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(grants.Items) != 1 || !grants.Items[0].TaskOnly {
				t.Fatal("missing task-only project access")
			}
			if mode == "completed" {
				if err := f.s.Start(f.ctx); err != nil {
					t.Fatal(err)
				}
				run := waitProviderRun(t, f, owner.ID, domain.RunSucceeded)
				done, err := f.s.Task(f.ctx, f.scope, task.ID)
				if err != nil || run.TaskID != task.ID || run.Attempt == nil || done.Status != domain.TaskCompleted ||
					done.CompletedAttemptID != run.Attempt.ID || done.Assignment != nil {
					t.Fatalf("task-only work did not close: %+v %v", done.Task, err)
				}
				reopenFixture(t, &f)
				next := requestProjectWork(t, f, "another request", true)
				if next.ID == decision.ID || next.Question.Options[0].GrantID != grants.Items[0].ID {
					t.Fatal("new work did not ask separately for the same project directory")
				}
				all, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
				if err != nil || len(all.Items) != 1 || all.Items[0].ID != task.ID || all.Items[0].Status != domain.TaskCompleted {
					t.Fatalf("unapproved work reused a task or its directory: %+v %v", all.Items, err)
				}
				return
			}
			target := f.member(t, "队友", domain.Permanent)
			run := startOfflineTask(t, f, task.ID)
			call := func(name domain.ToolName, in any) (any, error) {
				return f.s.CallMemberTool(f.ctx, run.identity, domain.MemberCall{Name: name, Input: in, PayloadSHA256: key(string(name)).PayloadSHA256})
			}
			switch mode {
			case "delegate":
				input := domain.DelegationInput{DelegateMemberID: target.ID, Question: "复核结论"}
				binding := &domain.DelegationDirectoryInput{GrantID: grants.Items[0].ID, Path: "."}
				for _, write := range []bool{false, true} {
					input.DirectoryRead = binding
					if write {
						input.DirectoryRead = nil
						input.DirectoryWrite = binding
					}
					_, err := call(domain.ToolDelegateWork, domain.ToolDelegateInput{ToolWrite: domain.ToolWrite{IdempotencyKey: fmt.Sprintf("delegate-%t", write)}, TaskID: task.ID, DelegationInput: input})
					if !errors.Is(err, domain.Forbidden) || !strings.Contains(err.Error(), "仅限本任务负责人") {
						t.Fatalf("delegated project access: %v", err)
					}
				}
				input.DirectoryWrite = nil
				if _, err := call(domain.ToolDelegateWork, domain.ToolDelegateInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "text-only"}, TaskID: task.ID, DelegationInput: input}); err != nil {
					t.Fatalf("text delegation: %v", err)
				}
			case "split":
				result, err := call(domain.ToolCreateTask, domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "split"}, Title: "准备调查提纲", Description: "列出核对点"})
				if err != nil {
					t.Fatal(err)
				}
				child, err := f.s.Task(f.ctx, f.scope, result.(domain.Task).ID)
				if err != nil || child.Mandate == nil || len(child.Mandate.GrantIDs) != 0 || child.WorkspaceWrite {
					t.Fatalf("child inherited access: %+v %v", child.Mandate, err)
				}
			}
		})
	}
}

func TestProjectWorkspaceAccessCannotBeReusedByChatOrTextTask(t *testing.T) {
	for _, chat := range []bool{true, false} {
		t.Run(fmt.Sprintf("chat=%t", chat), func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "sample.txt"), []byte(investigationSample), 0600); err != nil {
				t.Fatal(err)
			}
			f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
			actor := f.member(t, "项目负责人", domain.Permanent)
			authorizeRoutePolicy(t, f)
			d := requestProjectWork(t, f, "workspace", true)
			idx := 0
			if _, err := f.s.AnswerDecision(f.ctx, d.ID, domain.AnswerInput{Version: d.Version, OptionIndex: &idx}, key("approve")); err != nil {
				t.Fatal(err)
			}
			projects, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(projects.Items) != 1 {
				t.Fatalf("expected one workspace task: %v", err)
			}
			if _, err := f.s.CancelTask(f.ctx, f.scope, projects.Items[0].ID, "停止原任务", key("cancel")); err != nil {
				t.Fatal(err)
			}
			granted, err := f.s.Grants(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(granted.Items) != 1 || !granted.Items[0].TaskOnly || granted.Items[0].Status != domain.GrantActive {
				t.Fatalf("expected active task-only binding: %v", err)
			}
			var taskID domain.ID
			if chat {
				f.routedMessage(t, domain.MessageInput{Content: "只讨论检查方案", RecipientMemberIDs: []domain.ID{actor.ID}}, key("chat"), fixtureRouteSpec{Intent: routeproposal.Discuss})
			} else {
				result := f.routedMessage(t, domain.MessageInput{Content: "请整理频道记录"}, key("text"), fixtureRouteSpec{Intent: routeproposal.NewWork})
				if result.Task == nil {
					t.Fatal("expected a text task")
				}
				taskID = result.Task.ID
			}
			run := startOfflineTask(t, f, taskID)
			grant := granted.Items[0]
			if run.request.NativeScope != nil || run.request.CWD == grant.ResolvedRoot || strings.Contains(run.request.Prompt, string(grant.ID)) {
				t.Fatal("unrelated session inherited project workspace")
			}
			api := libraryAPI(t, f)
			read, err := policyMCP[domain.ToolReadWorkspaceFileResult](t, api, run.request.MCPToken, domain.ToolReadWorkspaceFile, domain.ToolReadWorkspaceFileInput{ReadGrantID: grant.ID, Path: "sample.txt"})
			if !errors.Is(err, domain.Forbidden) || read.Text != nil {
				t.Fatalf("read using another task's grant: %v", err)
			}
			body := "unrelated"
			_, err = policyMCP[domain.ToolWriteWorkspaceFileResult](t, api, run.request.MCPToken, domain.ToolWriteWorkspaceFile, domain.ToolWriteWorkspaceFileInput{
				ToolWrite: domain.ToolWrite{IdempotencyKey: "unrelated"}, WriteGrantID: grant.ID, Path: "unrelated.txt", Content: body})
			if !errors.Is(err, domain.Forbidden) {
				t.Fatalf("write using another task's grant: %v", err)
			}
			if _, err := os.Stat(filepath.Join(root, "unrelated.txt")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("unexpected write")
			}
		})
	}
}
