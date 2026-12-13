package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
)

func policyProjectDirectory(t *testing.T, f fixture, member domain.ID, name string) domain.WorkspaceGrant {
	t.Helper()
	project, err := f.s.Project(f.ctx, f.scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp(project.RootPath, "policy-directory-")
	if err != nil {
		t.Fatal(err)
	}
	return grantDirectoryForRoute(t, f, member, root, name)
}

func policyDirectoryProposal(grant domain.WorkspaceGrant, need routeproposal.WorkspaceNeed) fixtureRouteSpec {
	return fixtureRouteSpec{Intent: routeproposal.NewWork, Need: need,
		Target: routeproposal.CandidateRoot, RootLabel: filepath.Base(grant.ResolvedRoot)}
}

func TestAuthorizedWritePolicyAdmissionPinsScopedGrant(t *testing.T) {
	f := newFixture(t)
	worker := f.member(t, "写入负责人", domain.Permanent)
	other := f.member(t, "其他成员", domain.Permanent)
	grant := policyProjectDirectory(t, f, worker.ID, "worker grant")
	_ = writeGrant(t, f, other.ID, "other grant")
	for _, test := range []struct {
		name    string
		enabled bool
		write   bool
		tier    domain.PolicyTier
		admit   bool
	}{
		{"disabled", false, true, domain.AuthorizedWrite, false},
		{"no write opt-in", true, false, domain.AuthorizedWrite, false},
		{"read-only tier", true, true, domain.ReadOnlyCollab, false},
		{"enabled write", true, true, domain.AuthorizedWrite, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			p, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: test.tier, Enabled: test.enabled,
				AllowWorkspaceChanges: test.write, AllowedWorkerIDs: []domain.ID{worker.ID}}, key(test.name))
			if err != nil {
				t.Fatal(err)
			}
			in := domain.MessageInput{Content: "请修改文件。"}
			spec := policyDirectoryProposal(grant, routeproposal.WorkspaceWrite)
			r := f.routedMessage(t, in, key("request "+test.name), spec)
			if r.Task == nil || r.Decision != nil {
				if test.admit {
					t.Fatalf("authorized write produced task=%t decision=%t", r.Task != nil, r.Decision != nil)
				}
				if r.Task != nil || r.Decision == nil {
					t.Fatal("out-of-policy write did not produce an authorization preview")
				}
				return
			}
			if !test.admit {
				t.Fatal("out-of-policy write started")
			}
			retry := f.routedMessage(t, in, key("request "+test.name), spec)
			if retry.Task == nil || retry.Task.ID != r.Task.ID || retry.Message.ID != r.Message.ID {
				t.Fatal("chat retry did not return the original admission")
			}
			work, err := f.s.Task(f.ctx, r.Message.Scope, r.Task.ID)
			if err != nil || work.Mandate == nil || work.Assignment == nil {
				t.Fatalf("read admitted task: %v", err)
			}
			if !work.WorkspaceWrite || work.Mandate.AuthorityKind != domain.PolicyAuthority || work.Mandate.PolicyRevision != p.Revision ||
				work.Mandate.OriginMessageID != r.Message.ID || work.Assignment.MemberID != worker.ID ||
				!slices.Equal(work.Mandate.GrantIDs, []domain.ID{grant.ID}) {
				t.Fatal("admission did not pin the source, policy revision, assignee, and scoped grant")
			}
		})
	}
	_ = policyProjectDirectory(t, f, worker.ID, "another worker directory")
	r := f.routedMessage(t, domain.MessageInput{Content: "请修改文件。"}, key("ambiguous directory"),
		fixtureRouteSpec{Intent: routeproposal.Clarify, Need: routeproposal.WorkspaceWrite, Target: routeproposal.UnclearRoot})
	if r.Task != nil || r.Decision == nil || r.Decision.Kind != domain.ClarificationDecision || len(r.Deliveries) != 0 || r.Message.Route == nil ||
		r.Message.Route.Status != domain.MessageRouteClarification {
		t.Fatal("write with multiple eligible directories did not ask for a directory before authorizing")
	}
}

func TestWriteMentionsWithoutADirectiveDoNotRequestWriteAuthority(t *testing.T) {
	f := newFixture(t)
	worker := f.member(t, "调查负责人", domain.Permanent)
	grant := policyProjectDirectory(t, f, worker.ID, "directory")
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true, AllowPreparation: true,
		AllowWorkspaceChanges: true, AllowAutoText: true}, key("enable scoped operations")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		content string
		read    bool
	}{
		{"请分析这句说明：“修改文件”。", false},
		{"请调查目录中的样本。不要修改文件。", true},
		{"请调查是谁修改文件。", false},
	} {
		spec := fixtureRouteSpec{Intent: routeproposal.NewWork}
		if tc.read {
			spec = policyDirectoryProposal(grant, routeproposal.WorkspaceRead)
			spec.Limit = routeproposal.ReadOnly
		}
		r := f.routedMessage(t, domain.MessageInput{Content: tc.content}, key(tc.content), spec)
		if r.Decision != nil && r.Decision.Question.RequestedTask != nil && r.Decision.Question.RequestedTask.WorkspaceWrite {
			t.Error("quoted, prohibited, or reported write created a write authorization preview")
		}
		if r.Task == nil || r.Task.WorkspaceWrite {
			t.Error("quoted, prohibited, or reported write should admit only non-writing work")
		}
	}
}

func TestInvestigationWriteIntentRequiresCurrentDirective(t *testing.T) {
	f := newFixture(t)
	worker := f.member(t, "事故调查负责人", domain.Permanent)
	g := policyProjectDirectory(t, f, worker.ID, "incident directory")
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true, AllowPreparation: true,
		AllowWorkspaceChanges: true, MaxAdmissions: 8}, key("incident policy")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, content string
		write         bool
	}{
		{"reported complement", "请调查这次事故的原因，修改文件的是谁一直没有查明。", false},
		{"reported in a separate sentence", "请调查这次事故的原因。修改文件的是谁一直没有查明。", false},
		{"reported chronology", "请调查这次事故的原因。修改文件后才出现告警。", false},
		{"reported status", "请调查这次事故的原因。修改文件已经完成。", false},
		{"reported instruction", "请调查这次事故的原因，值班人当时说，修改文件。", false},
		{"current instruction in a clause", "请调查这次事故的原因，请修改文件恢复配置。", true},
		{"current instruction with file attribute", "请调查这次事故的原因，请修改文件的编码。", true},
		{"current standalone instruction", "请调查这次事故的原因。修改文件恢复配置。", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			need := routeproposal.WorkspaceRead
			if tc.write {
				need = routeproposal.WorkspaceWrite
			}
			r := f.routedMessage(t, domain.MessageInput{Content: tc.content}, key(tc.name), policyDirectoryProposal(g, need))
			if r.Task == nil || r.Decision != nil {
				t.Fatalf("expected admitted work, task=%t decision=%t", r.Task != nil, r.Decision != nil)
			}
			work, err := f.s.Task(f.ctx, r.Message.Scope, r.Task.ID)
			if err != nil || work.Mandate == nil || !slices.Equal(work.Mandate.GrantIDs, []domain.ID{g.ID}) {
				t.Fatalf("work did not pin its directory: %v", err)
			}
			if work.WorkspaceWrite != tc.write {
				t.Fatalf("workspace_write = %t, want %t", work.WorkspaceWrite, tc.write)
			}
		})
	}
}

func TestOrdinaryChatDistinguishesWriteDirectiveFromIncident(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, tc := range []struct {
		name, content string
		write, block  bool
	}{
		{"incident", "请只读调查目录中的异常。修改文件失败了。", false, false},
		{"reported instruction", "请调查目录中的异常。值班人说，请修改文件恢复默认值。", false, false},
		{"reported instruction with colon", "请调查目录中的异常。值班人称：先检查当前配置，请修改文件恢复默认值。", false, false},
		{"quoted instruction", "请调查目录中的异常。值班人说：“请修改文件恢复默认值。”", false, false},
		{"current instruction after quoted speech", "请调查目录中的异常。值班人说：“只读检查”，请修改文件恢复默认值。", true, false},
		{"independent instruction after report", "请调查目录中的异常。值班人说，禁止修改文件。请修改文件名称。", true, false},
		{"read then write", "请只读调查目录中的异常，修改文件恢复默认值。", true, false},
		{"read then write in separate sentences", "请只读调查目录中的异常。修改文件恢复默认值。", true, false},
		{"whole workspace remains read-only", "工作区只读。请只读调查目录中的异常，修改文件恢复默认值。", false, true},
		{"writing still requires approval", "请只读调查目录中的异常，等我确认后才可修改文件以恢复默认值。", false, true},
		{"current prohibition after a parenthetical example", "请修改代码（旧例。不要写入文件。提醒一下：本轮禁止修改文件）。", false, true},
		{"reported write does not authorize changes", "请只读调查目录中的异常。值班人说，请修改文件恢复默认值。", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			api := libraryAPI(t, f)
			worker := f.member(t, "事故调查负责人", domain.Permanent)
			grant := policyProjectDirectory(t, f, worker.ID, "incident directory")
			p, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true,
				AllowPreparation: true, AllowWorkspaceChanges: true}, key("incident policy"))
			if err != nil {
				t.Fatal(err)
			}
			const path, original = "settings.txt", "当前配置"
			file := filepath.Join(grant.Root, path)
			if err := os.WriteFile(file, []byte(original), 0600); err != nil {
				t.Fatal(err)
			}
			channel := channelAPI(f.scope)
			need := routeproposal.WorkspaceRead
			if tc.write || tc.block {
				need = routeproposal.WorkspaceWrite
			}
			post := libraryRequest(t, routeFixtureAPI(f, api, policyDirectoryProposal(grant, need)), http.MethodPost, channel+"/messages", "incident-chat", "", domain.MessageInput{Content: tc.content})
			sent := libraryResponse[domain.MessageResult](t, post, http.StatusCreated)
			if tc.block {
				if sent.Task != nil || sent.Decision == nil || len(sent.Decision.Question.Options) != 1 ||
					sent.Decision.Question.Options[0].Effect != "dismiss" || sent.Decision.Question.Options[0].GrantID != "" {
					t.Fatalf("source text without current write permission was admitted: %s", post.Body.String())
				}
				if disk, err := os.ReadFile(file); err != nil || string(disk) != original {
					t.Fatalf("blocked write changed the file: %q, %v", disk, err)
				}
				return
			}
			if sent.Task == nil || sent.Decision != nil || sent.Message.Content != tc.content {
				t.Fatalf("ordinary chat did not admit the requested work: %s", post.Body.String())
			}
			work := libraryResponse[domain.TaskDetails](t, libraryRequest(t, api, http.MethodGet, channel+"/tasks/"+string(sent.Task.ID), "", "", nil), http.StatusOK)
			if work.Mandate == nil || work.Mandate.AuthorityKind != domain.PolicyAuthority || work.Mandate.PolicyRevision != p.Revision ||
				work.Mandate.OriginMessageID != sent.Message.ID || !slices.Equal(work.Mandate.GrantIDs, []domain.ID{grant.ID}) ||
				work.Assignment == nil || work.Assignment.MemberID != worker.ID {
				t.Fatal("task did not bind the chat source, policy, member, and directory")
			}
			t.Logf("POST /messages HTTP %d, response workspace_write=%t, persisted workspace_write=%t, mandate grants=%d",
				post.Code, sent.Task.WorkspaceWrite, work.WorkspaceWrite, len(work.Mandate.GrantIDs))
			if sent.Task.WorkspaceWrite != tc.write || work.WorkspaceWrite != tc.write {
				t.Errorf("workspace_write = %t in chat and %t in task detail, want %t", sent.Task.WorkspaceWrite, work.WorkspaceWrite, tc.write)
			}

			finish := make(chan struct{})
			f.p.run = func(ctx context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				at := time.Now().UTC()
				if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
					return domain.ExecutionReceipt{}, err
				}
				select {
				case <-finish:
				case <-ctx.Done():
					return domain.ExecutionReceipt{}, ctx.Err()
				}
				finished := time.Now().UTC()
				return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &finished}, nil
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			req := nextRun(t, f.p)
			var identity domain.ExecutionIdentity
			waitFor(t, func() bool {
				var err error
				identity, err = f.s.AuthenticateMember(f.ctx, req.MCPToken)
				return err == nil && identity.TaskID == work.ID
			})
			read, err := policyMCP[domain.ToolReadArtifactResult](t, api, req.MCPToken, domain.ToolReadArtifact,
				domain.ToolReadArtifactInput{ReadGrantID: grant.ID, Path: path})
			if err != nil || read.Text == nil || *read.Text != original {
				t.Fatalf("workspace read did not return the fixture contents: %v", err)
			}
			updated := "默认配置"
			publication, writeErr := policyMCP[domain.ArtifactVersion](t, api, req.MCPToken, domain.ToolPublishArtifact,
				domain.ToolPublishInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "fixture-write"},
					PublishInput: domain.PublishInput{Name: path, Content: &updated, WriteGrantID: grant.ID, WritePath: path,
						ExpectedHash: key(original).PayloadSHA256}})
			close(finish)
			waitProviderRun(t, f, worker.ID, domain.RunSucceeded)
			run := libraryResponse[domain.AgentRun](t, libraryRequest(t, api, http.MethodGet, "/api/v1/me/agent-runs/"+string(identity.TurnID), "", "", nil), http.StatusOK)
			disk, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("publish_artifact error=%v, workspace operations=%d, file=%q", writeErr, len(run.Operations), disk)
			if tc.write {
				if writeErr != nil || len(run.Operations) != 1 || run.Operations[0].Outcome != domain.OperationDone ||
					publication.SourceOperationID != run.Operations[0].ID || string(disk) != updated {
					t.Fatal("explicit write directive did not complete an authorized write")
				}
			} else if !errors.Is(writeErr, domain.Forbidden) || len(run.Operations) != 0 || string(disk) != original {
				t.Fatal("incident report received workspace write access")
			}
		})
	}
}

func TestChineseResultWriteDirectiveRequiresScopedWrite(t *testing.T) {
	f := newFixture(t)
	worker := f.member(t, "文件写入成员", domain.Permanent)
	grant := policyProjectDirectory(t, f, worker.ID, "output directory")
	p, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true, AllowPreparation: true,
		AllowWorkspaceChanges: true, AllowAutoText: true, MaxAdmissions: 8}, key("enable writing"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		content string
		write   bool
	}{
		{"请帮我把结果写入文件", true},
		{"请帮我把结果写入文件。先不要把结果写入文件。", false},
		{"请帮我把结果写入文件。先不要修改文件。", false},
		{"请帮我不要把结果写入文件。", false},
		{"请分析这句说明：‘请帮我把结果写入文件’。", false},
	} {
		t.Run(tc.content, func(t *testing.T) {
			spec := fixtureRouteSpec{Intent: routeproposal.NewWork}
			if tc.write {
				spec = policyDirectoryProposal(grant, routeproposal.WorkspaceWrite)
			}
			r := f.routedMessage(t, domain.MessageInput{Content: tc.content}, key(tc.content), spec)
			if r.Task == nil || r.Decision != nil {
				t.Fatalf("request did not admit the configured work: task=%t decision=%t", r.Task != nil, r.Decision != nil)
			}
			work, err := f.s.Task(f.ctx, r.Message.Scope, r.Task.ID)
			if err != nil || work.Mandate == nil || work.Assignment == nil || work.Assignment.MemberID != worker.ID || work.Mandate.PolicyRevision != p.Revision {
				t.Fatalf("request lost its member or policy binding: %v", err)
			}
			var grants []domain.ID
			if tc.write {
				grants = []domain.ID{grant.ID}
			}
			if work.WorkspaceWrite != tc.write || !slices.Equal(work.Mandate.GrantIDs, grants) {
				t.Errorf("write=%t, grants=%v, want write=%t and grants=%v", work.WorkspaceWrite, work.Mandate.GrantIDs, tc.write, grants)
			}
		})
	}
}

func TestReadOnlyCollabAdmitsAndEnforcesReadOnlyAttempt(t *testing.T) {
	f := newFixture(t)
	worker := f.member(t, "调查负责人", domain.Permanent)
	grant := policyProjectDirectory(t, f, worker.ID, "readable directory")
	if err := os.WriteFile(filepath.Join(grant.Root, "sample.txt"), []byte("调查样本"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true, AllowPreparation: true,
		AllowWorkspaceChanges: true}, key("read-only policy"))
	if err != nil {
		t.Fatal(err)
	}
	r := f.routedMessage(t, domain.MessageInput{Content: "请调查目录里的导出样本。"}, key("investigate directory"), policyDirectoryProposal(grant, routeproposal.WorkspaceRead))
	if r.Task == nil || r.Decision != nil {
		t.Fatalf("read-only investigation produced task=%t decision=%t", r.Task != nil, r.Decision != nil)
	}
	work, err := f.s.Task(f.ctx, r.Message.Scope, r.Task.ID)
	if err != nil || work.WorkspaceWrite || work.Mandate == nil || work.Mandate.PolicyRevision != p.Revision ||
		work.Mandate.AuthorityKind != domain.PolicyAuthority || !slices.Equal(work.Mandate.GrantIDs, []domain.ID{grant.ID}) {
		t.Fatalf("read-only admission did not pin the scoped grant and policy: %v", err)
	}
	result := make(chan error, 1)
	f.p.run = func(ctx context.Context, req domain.RunRequest, events func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		check := func() error {
			if err := events(domain.ProviderEvent{Process: &process}); err != nil {
				return err
			}
			id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
			if err != nil {
				return err
			}
			value, err := f.s.CallMemberTool(ctx, id, domain.MemberCall{Name: domain.ToolReadArtifact,
				Input: domain.ToolReadArtifactInput{ReadGrantID: grant.ID, Path: "sample.txt"}})
			read, ok := value.(domain.ToolReadArtifactResult)
			if err != nil || !ok || read.Text == nil || *read.Text != "调查样本" {
				return errors.New("approved investigation could not read its sample")
			}
			content := "越权写入"
			m := key("investigation write")
			_, err = f.s.CallMemberTool(ctx, id, domain.MemberCall{Name: domain.ToolPublishArtifact, PayloadSHA256: m.PayloadSHA256,
				Input: domain.ToolPublishInput{ToolWrite: domain.ToolWrite{IdempotencyKey: m.Key},
					PublishInput: domain.PublishInput{Name: "调查", Content: &content, WriteGrantID: grant.ID, WritePath: "sample.txt"}}})
			if !errors.Is(err, domain.Forbidden) {
				return errors.New("investigation gained write access")
			}
			return nil
		}
		result <- check()
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("read-only investigation did not reach the offline provider")
	}
	text, err := os.ReadFile(filepath.Join(grant.Root, "sample.txt"))
	if err != nil || string(text) != "调查样本" {
		t.Fatal("investigation changed the workspace file")
	}
}

func TestOneTimeWriteOverrideCannotSwitchRevokedGrant(t *testing.T) {
	f := newFixture(t)
	worker := f.member(t, "写入负责人", domain.Permanent)
	g := writeGrant(t, f, worker.ID, "original grant")
	r := f.routedMessage(t, domain.MessageInput{Content: "请修改文件。"}, key("initial request"), policyDirectoryProposal(g, routeproposal.WorkspaceWrite))
	if r.Decision == nil || r.Task != nil {
		t.Fatal("write did not produce an authorization preview")
	}
	i := grantDecisionChoice(t, r.Decision, g)
	if _, err := f.s.RevokeGrant(f.ctx, f.scope, g.ID, key("revoke original grant")); err != nil {
		t.Fatal(err)
	}
	_ = writeGrant(t, f, worker.ID, "replacement grant")
	_, err := f.s.AnswerDecision(f.ctx, r.Decision.ID, domain.AnswerInput{Version: r.Decision.Version, OptionIndex: &i}, key("stale override"))
	if !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("stale write override returned %v, want precondition failure", err)
	}
	page, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(page.Items) != 0 {
		t.Fatal("stale write override created a task")
	}
}

func TestReadOnlyOverridePinsGrantForThisTask(t *testing.T) {
	f := newFixture(t)
	worker := f.member(t, "调查负责人", domain.Permanent)
	first := writeGrant(t, f, worker.ID, "first investigation directory")
	_ = writeGrant(t, f, worker.ID, "second investigation directory")
	in := domain.MessageInput{Content: "请调查 INV-310 的目录样本。"}
	spec := policyDirectoryProposal(first, routeproposal.WorkspaceRead)
	request := f.routedMessage(t, in, key("investigation requiring approval"), spec)
	if request.Task != nil || request.Decision == nil {
		t.Fatal("out-of-policy investigation did not produce an authorization preview")
	}
	for _, effect := range []string{"authorize"} {
		r := request
		i := slices.IndexFunc(r.Decision.Question.Options, func(o domain.DecisionOption) bool {
			return o.Effect == effect && o.MemberID == worker.ID && o.GrantID == first.ID
		})
		if i < 0 {
			t.Fatalf("%s did not show the exact investigation directory", effect)
		}
		answer, err := f.s.AnswerDecision(f.ctx, r.Decision.ID, domain.AnswerInput{Version: r.Decision.Version, OptionIndex: &i}, key(effect))
		if err != nil {
			t.Fatal(err)
		}
		tasks, err := f.s.Tasks(f.ctx, r.Message.Scope, domain.PageQuery{})
		if err != nil || len(tasks.Items) == 0 {
			t.Fatalf("approved investigation missing: %v", err)
		}
		task, err := f.s.Task(f.ctx, r.Message.Scope, tasks.Items[0].ID)
		if err != nil || task.WorkspaceWrite || task.Mandate == nil || task.Mandate.OriginMessageID != answer.AnswerMessageID ||
			!slices.Equal(task.Mandate.GrantIDs, []domain.ID{first.ID}) {
			t.Fatalf("approved investigation lost its reply or gained a different directory: %v", err)
		}
	}
}

func TestStalePolicyMandateCannotReserveAttempt(t *testing.T) {
	f := newFixture(t)
	f.member(t, "文档负责人", domain.Permanent)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.ChatOnly, Enabled: true,
		AllowPreparation: true, AllowAutoText: true}, key("enable text")); err != nil {
		t.Fatal(err)
	}
	r := f.routedMessage(t, domain.MessageInput{Content: "请写调查记录。"}, key("text request"), fixtureRouteSpec{Intent: routeproposal.NewWork})
	if r.Task == nil {
		t.Fatal("test setup did not admit text work")
	}
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.ChatOnly}, key("disable text")); err != nil {
		t.Fatal(err)
	}
	_, err := f.s.StartAttempt(f.ctx, r.Message.Scope, r.Task.ID, domain.AttemptInput{}, key("stale start"))
	if !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("stale mandate attempt returned %v, want precondition failure", err)
	}
}

func policyRequest(t *testing.T, f fixture, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: httpapi.DefaultAddress}, f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	prefix := "/api/v1/projects/" + string(f.scope.ProjectID) + "/channels/" + string(f.scope.ChannelID)
	r := httptest.NewRequest(method, "http://"+server.Addr+prefix+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if method == http.MethodPut {
		r.Header.Set("Idempotency-Key", key(method+" "+path+" "+body).PayloadSHA256)
	}
	w := httptest.NewRecorder()
	server.Handler.ServeHTTP(w, r)
	return w
}

func TestPolicyCannotScheduleAutomaticVerification(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "协作成员", domain.Permanent)
	body := `{"tier":"read_only_collab","enabled":true,"allow_preparation":true}`
	policy := response[domain.Policy](t, policyRequest(t, f, http.MethodPut, "/policy", body), http.StatusOK)
	withVerifier := strings.TrimSuffix(body, "}") + `,"auto_verifier_member_id":"` + string(member.ID) + `"}`
	if w := policyRequest(t, f, http.MethodPut, "/policy", withVerifier); w.Code != http.StatusBadRequest {
		t.Fatalf("policy with automatic verification returned HTTP %d", w.Code)
	}
	current := response[domain.Policy](t, policyRequest(t, f, http.MethodGet, "/policy", ""), http.StatusOK)
	if current.ID != policy.ID || current.Revision != policy.Revision || !current.AllowPreparation {
		t.Fatal("rejected automatic verification changed the active policy")
	}
}

func TestPolicyPreviewRESTIsScopedAndReadOnly(t *testing.T) {
	root := t.TempDir()
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	worker := f.member(t, "写入负责人", domain.Permanent)
	g := grantDirectoryForRoute(t, f, worker.ID, root, "preview grant")
	p, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true,
		AllowWorkspaceChanges: true}, key("preview policy"))
	if err != nil {
		t.Fatal(err)
	}
	body := `{"operation":"workspace_write","member_id":"` + string(worker.ID) + `"}`
	for range 2 {
		w := policyRequest(t, f, http.MethodPost, "/policy/preview", body)
		if w.Code != http.StatusOK {
			t.Fatalf("dry policy preview HTTP status = %d, want 200", w.Code)
		}
		var result struct {
			Eligible       bool        `json:"eligible"`
			PolicyRevision int64       `json:"policy_revision"`
			MemberID       domain.ID   `json:"member_id"`
			GrantIDs       []domain.ID `json:"grant_ids"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || !result.Eligible || result.PolicyRevision != p.Revision ||
			result.MemberID != worker.ID || !slices.Equal(result.GrantIDs, []domain.ID{g.ID}) {
			t.Fatalf("preview did not return the applicable policy and grant: %v", err)
		}
	}
	w := policyRequest(t, f, http.MethodPost, "/policy/preview?thread_id=outside", body)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("obsolete preview filter returned %d, want 400", w.Code)
	}
	tasks, taskErr := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	inbox, inboxErr := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
	history, historyErr := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	current, policyErr := f.s.Policy(f.ctx, f.scope)
	if err := errors.Join(taskErr, inboxErr, historyErr, policyErr); err != nil {
		t.Fatal(err)
	}
	if len(tasks.Items)+len(inbox.Items)+len(history.Items) != 0 || current.ID != p.ID {
		t.Fatal("dry preview changed visible workspace state")
	}
}
