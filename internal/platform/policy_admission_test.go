package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
)

func TestAuthorizedWritePolicyAdmissionPinsScopedGrant(t *testing.T) {
	f := newFixture(t)
	worker := f.member(t, "写入负责人", domain.Permanent)
	other := f.member(t, "其他成员", domain.Permanent)
	grant := writeGrant(t, f, worker.ID, "worker grant")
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
			in := domain.MessageInput{Content: "请修改文件。", RecipientMemberIDs: []domain.ID{worker.ID}}
			r := f.message(t, in, key("request "+test.name))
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
			retry := f.message(t, in, key("request "+test.name))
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
	_ = writeGrant(t, f, worker.ID, "another worker directory")
	r := f.message(t, domain.MessageInput{Content: "请修改文件。", RecipientMemberIDs: []domain.ID{worker.ID}}, key("ambiguous directory"))
	if r.Task != nil || r.Decision == nil {
		t.Fatal("write with multiple eligible directories did not ask for a directory")
	}
}

func TestWriteMentionsWithoutADirectiveDoNotRequestWriteAuthority(t *testing.T) {
	f := newFixture(t)
	worker := f.member(t, "调查负责人", domain.Permanent)
	_ = writeGrant(t, f, worker.ID, "directory")
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true, AllowPreparation: true,
		AllowWorkspaceChanges: true, AllowAutoText: true}, key("enable scoped operations")); err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{
		"请分析这句说明：“修改文件”。",
		"请调查目录中的样本。不要修改文件。",
		"请调查是谁修改文件。",
	} {
		r := f.message(t, domain.MessageInput{Content: content, RecipientMemberIDs: []domain.ID{worker.ID}}, key(content))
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
	g := writeGrant(t, f, worker.ID, "incident directory")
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
			r := f.message(t, domain.MessageInput{Content: tc.content}, key(tc.name))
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
		write         bool
	}{
		{"incident", "请只读调查目录中的异常。修改文件失败了。", false},
		{"reported instruction", "请调查目录中的异常。值班人说，请修改文件恢复默认值。", false},
		{"reported instruction with colon", "请调查目录中的异常。值班人称：先检查当前配置，请修改文件恢复默认值。", false},
		{"quoted instruction", "请调查目录中的异常。值班人说：“请修改文件恢复默认值。”", false},
		{"current instruction after quoted speech", "请调查目录中的异常。值班人说：“只读检查”，请修改文件恢复默认值。", true},
		{"independent instruction after report", "请调查目录中的异常。值班人说，禁止修改文件。请修改文件名称。", true},
		{"read then write", "请只读调查目录中的异常，修改文件恢复默认值。", true},
		{"read then write in separate sentences", "请只读调查目录中的异常。修改文件恢复默认值。", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			api := libraryAPI(t, f)
			worker := f.member(t, "事故调查负责人", domain.Permanent)
			grant := writeGrant(t, f, worker.ID, "incident directory")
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
			post := libraryRequest(t, api, http.MethodPost, channel+"/messages", "incident-chat", "", domain.MessageInput{Content: tc.content})
			sent := libraryResponse[domain.MessageResult](t, post, http.StatusCreated)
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

func TestChatStartHonorsCurrentPersistedWriteConstraint(t *testing.T) {
	const constraint = "约束：不要修改文件，只提交方案"
	const replacement = "约束：保留原版配置作为对照"
	for _, tc := range []struct {
		name, instruction, retained     string
		noise                           int
		replace, correct, direct, write bool
	}{
		{name: "recent constraint", retained: constraint},
		{name: "constraint beyond recent history", retained: constraint, noise: 13},
		{name: "current instruction", instruction: "按刚才讨论的开始做。不要修改文件，只提交方案。"},
		{name: "current attention limits inherited goal", instruction: "按刚才讨论的开始做。注意：本次不要写入文件。"},
		{name: "quoted attention leaves inherited goal", instruction: "按刚才讨论的开始做。‘注意：不要写入文件’是旧例。", write: true},
		{name: "superseded constraint", retained: replacement, replace: true, write: true},
		{name: "constraint moved away", correct: true, write: true},
		{name: "affirmative inherited goal", write: true},
		{name: "affirmative inherited goal after report", instruction: "按刚才讨论的开始做，值班人说，请先检查权限", write: true},
		{name: "direct request with durable constraint", retained: constraint, noise: 13, direct: true},
		{name: "direct request with read-only constraint", retained: "约束：保持只读", direct: true},
		{name: "direct request after constraint replacement", retained: replacement, replace: true, direct: true, write: true},
		{name: "direct request after constraint moved away", correct: true, direct: true, write: true},
		{name: "fresh direct write instruction", direct: true, write: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			worker := f.member(t, "配置负责人", domain.Permanent)
			grant := writeGrant(t, f, worker.ID, "configuration directory")
			p, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true, AllowPreparation: true,
				AllowAutoText: true, AllowWorkspaceChanges: true}, key("configuration policy"))
			if err != nil {
				t.Fatal(err)
			}
			goal := f.message(t, domain.MessageInput{Content: "目标：修改文件配置", Routing: domain.RoutePublic}, key("goal")).Message
			if tc.retained != "" || tc.correct {
				content := tc.retained
				if tc.replace || tc.correct {
					content = constraint
				}
				saved := f.message(t, domain.MessageInput{ThreadID: goal.ThreadID, Content: content, Routing: domain.RoutePublic}, key("constraint"))
				if tc.correct {
					other := f.message(t, domain.MessageInput{Content: "新话题：独立方案", Routing: domain.RoutePublic}, key("other topic")).Message
					if _, err := f.s.CorrectThread(f.ctx, f.scope, domain.ThreadCorrectionInput{MessageID: saved.Message.ID,
						ThreadID: other.ThreadID}, key("move constraint")); err != nil {
						t.Fatal(err)
					}
				}
			}
			if tc.replace {
				f.message(t, domain.MessageInput{ThreadID: goal.ThreadID, Content: replacement, Routing: domain.RoutePublic}, key("replace constraint"))
			}
			for i := range tc.noise {
				noise := fmt.Sprintf("闲聊 %d", i)
				f.message(t, domain.MessageInput{ThreadID: goal.ThreadID, Content: noise, Routing: domain.RoutePublic}, key(noise))
			}
			instruction := tc.instruction
			if tc.direct {
				instruction = "请修改文件配置。"
			} else if instruction == "" {
				instruction = "按刚才讨论的开始做。"
			}
			r := f.message(t, domain.MessageInput{ThreadID: goal.ThreadID, Content: instruction}, key("start from discussion"))
			if r.Task == nil || r.Decision != nil {
				t.Fatalf("expected admitted work, task=%t decision=%t", r.Task != nil, r.Decision != nil)
			}
			work, err := f.s.Task(f.ctx, goal.Scope, r.Task.ID)
			if err != nil || work.Mandate == nil || work.Mandate.PolicyRevision != p.Revision || work.Mandate.OriginMessageID != r.Message.ID {
				t.Fatalf("task lost its policy or instruction: %v", err)
			}
			var grants []domain.ID
			if tc.write {
				grants = []domain.ID{grant.ID}
			}
			if work.WorkspaceWrite != tc.write || !slices.Equal(work.Mandate.GrantIDs, grants) {
				t.Errorf("workspace_write = %t, grants = %v, want %t and %v", work.WorkspaceWrite, work.Mandate.GrantIDs, tc.write, grants)
			}
			if tc.instruction != "" {
				facts, err := f.s.ThreadState(f.ctx, goal.Scope)
				if err != nil {
					t.Fatal(err)
				}
				if slices.ContainsFunc(facts, func(fact domain.ThreadFact) bool {
					return fact.Kind == domain.ThreadConstraint && fact.SourceMessageID == r.Message.ID
				}) {
					t.Error("the start message was persisted as an ongoing thread constraint")
				}
			}
			if (!tc.direct && !strings.Contains(work.Mandate.Description, goal.Content)) || !strings.Contains(work.Mandate.Description, tc.retained) ||
				strings.Contains(work.Mandate.Description, constraint) != (tc.retained == constraint) {
				t.Errorf("mandate description lost the current goal or constraint: %q", work.Mandate.Description)
			}
		})
	}
}

func TestChineseResultWriteDirectiveRequiresScopedWrite(t *testing.T) {
	f := newFixture(t)
	worker := f.member(t, "文件写入成员", domain.Permanent)
	grant := writeGrant(t, f, worker.ID, "output directory")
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
			r := f.message(t, domain.MessageInput{Content: tc.content, RecipientMemberIDs: []domain.ID{worker.ID}}, key(tc.content))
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
	grant := writeGrant(t, f, worker.ID, "readable directory")
	if err := os.WriteFile(filepath.Join(grant.Root, "sample.txt"), []byte("调查样本"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true, AllowPreparation: true,
		AllowWorkspaceChanges: true}, key("read-only policy"))
	if err != nil {
		t.Fatal(err)
	}
	r := f.message(t, domain.MessageInput{Content: "请调查目录里的导出样本。", RecipientMemberIDs: []domain.ID{worker.ID}}, key("investigate directory"))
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
	r := f.message(t, domain.MessageInput{Content: "请修改文件。", RecipientMemberIDs: []domain.ID{worker.ID}}, key("initial request"))
	if r.Decision == nil || r.Task != nil {
		t.Fatal("write did not produce an authorization preview")
	}
	if _, err := f.s.RevokeGrant(f.ctx, f.scope, g.ID, key("revoke original grant")); err != nil {
		t.Fatal(err)
	}
	_ = writeGrant(t, f, worker.ID, "replacement grant")
	i := slices.IndexFunc(r.Decision.Question.Options, func(o domain.DecisionOption) bool { return o.Effect == "authorize" })
	_, err := f.s.AnswerDecision(f.ctx, r.Decision.ID, domain.AnswerInput{Version: r.Decision.Version, OptionIndex: &i}, key("stale override"))
	if !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("stale write override returned %v, want precondition failure", err)
	}
	page, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(page.Items) != 0 {
		t.Fatal("stale write override created a task")
	}
}

func TestReadOnlyOverridePinsGrantAndStaysInTopic(t *testing.T) {
	f := newFixture(t)
	worker := f.member(t, "调查负责人", domain.Permanent)
	first := writeGrant(t, f, worker.ID, "first investigation directory")
	second := writeGrant(t, f, worker.ID, "second investigation directory")
	in := domain.MessageInput{Content: "请调查 INV-310 的目录样本。", RecipientMemberIDs: []domain.ID{worker.ID}}
	request := f.message(t, in, key("investigation requiring approval"))
	if request.Task != nil || request.Decision == nil {
		t.Fatal("out-of-policy investigation did not produce an authorization preview")
	}
	for _, effect := range []string{"authorize", "authorize_permanent"} {
		r := request
		if effect == "authorize_permanent" {
			r = f.message(t, in, key("permanent investigation request"))
		}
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
	r := f.message(t, in, key("repeat in approved topic"))
	if r.Task == nil || r.Decision != nil {
		t.Fatal("ongoing investigation authorization did not apply to its topic")
	}
	work, err := f.s.Task(f.ctx, r.Message.Scope, r.Task.ID)
	if err != nil || work.Mandate == nil || !slices.Equal(work.Mandate.GrantIDs, []domain.ID{first.ID}) {
		t.Fatalf("topic investigation switched to directory %s: %v", second.ID, err)
	}
	in.Content = "请调查 INV-311 的目录样本。"
	r = f.message(t, in, key("different topic"))
	if r.Task != nil || r.Decision == nil {
		t.Fatal("ongoing investigation authorization crossed into another topic")
	}
}

func TestPermanentReadAuthorizationUsesBoundMemberWithoutMention(t *testing.T) {
	for _, tc := range []string{"no coordinator", "other member coordinates"} {
		t.Run(tc, func(t *testing.T) {
			f := newFixture(t)
			a, b := f.member(t, "甲", domain.Permanent), f.member(t, "乙", domain.Permanent)
			_ = writeGrant(t, f, a.ID, "first member directory")
			grant := writeGrant(t, f, b.ID, "approved member directory")
			in := domain.PolicyInput{MaxAdmissions: 8}
			if tc == "other member coordinates" {
				in.CoordinatorMemberID = a.ID
			}
			if _, err := f.s.SavePolicy(f.ctx, f.scope, in, key("channel policy")); err != nil {
				t.Fatal(err)
			}
			const content = "请调查 INV-312 的目录样本。"
			first := f.message(t, domain.MessageInput{Content: content, RecipientMemberIDs: []domain.ID{b.ID}}, key("first investigation"))
			if first.Decision == nil || first.Task != nil {
				t.Fatal("initial investigation should request authorization")
			}
			i := slices.IndexFunc(first.Decision.Question.Options, func(o domain.DecisionOption) bool {
				return o.Effect == "authorize_permanent" && o.MemberID == b.ID && o.GrantID == grant.ID
			})
			if i < 0 {
				t.Fatal("missing permanent read option for the requested member and directory")
			}
			if _, err := f.s.AnswerDecision(f.ctx, first.Decision.ID, domain.AnswerInput{Version: first.Decision.Version, OptionIndex: &i},
				key("approve second member's directory")); err != nil {
				t.Fatal(err)
			}
			scope := first.Message.Scope
			preview, err := f.s.PreviewPolicy(f.ctx, scope, domain.PolicyPreviewInput{Operation: domain.ReadOnlyInvestigation})
			if err != nil || !preview.Eligible || preview.MemberID != b.ID || !slices.Equal(preview.GrantIDs, []domain.ID{grant.ID}) {
				t.Errorf("preview lost the approved member or directory: %+v, %v", preview, err)
			}
			next := f.message(t, domain.MessageInput{Content: content}, key("unaddressed investigation"))
			if next.Task == nil || next.Decision != nil || next.Message.Scope != scope {
				t.Errorf("same topic did not reuse permanent read authorization: task=%t decision=%t", next.Task != nil, next.Decision != nil)
			} else {
				task, err := f.s.Task(f.ctx, scope, next.Task.ID)
				if err != nil || task.WorkspaceWrite || task.Assignment == nil || task.Assignment.MemberID != b.ID ||
					task.Mandate == nil || !slices.Equal(task.Mandate.GrantIDs, []domain.ID{grant.ID}) {
					t.Errorf("admission changed the approved member, directory, or access type: %v", err)
				}
			}
			direct := f.message(t, domain.MessageInput{Content: content, RecipientMemberIDs: []domain.ID{a.ID}}, key("direct to unapproved member"))
			if direct.Task != nil || direct.Decision == nil {
				t.Error("a different explicit recipient reused the permanent approval")
			}
			if _, err := f.s.LeaveMember(f.ctx, f.scope, b.ID, key("approved member left")); err != nil {
				t.Fatal(err)
			}
			after := f.message(t, domain.MessageInput{Content: content}, key("investigation after member left"))
			if after.Task != nil || after.Decision == nil {
				t.Error("unaddressed request switched to a different member")
			}
		})
	}
}

func TestStalePolicyMandateCannotReserveAttempt(t *testing.T) {
	f := newFixture(t)
	f.member(t, "文档负责人", domain.Permanent)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.ChatOnly, Enabled: true,
		AllowPreparation: true, AllowAutoText: true}, key("enable text")); err != nil {
		t.Fatal(err)
	}
	r := f.message(t, domain.MessageInput{Content: "请写调查记录。"}, key("text request"))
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

func TestPolicyPreviewRESTIsScopedAndReadOnly(t *testing.T) {
	f := newFixture(t)
	worker := f.member(t, "写入负责人", domain.Permanent)
	g := writeGrant(t, f, worker.ID, "preview grant")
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
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown thread preview status = %d, want 404", w.Code)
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

func TestPolicyPreviewWithoutThreadUsesMainTopicOverride(t *testing.T) {
	f := newFixture(t)
	worker := f.member(t, "写入负责人", domain.Permanent)
	grant := writeGrant(t, f, worker.ID, "preview directory")
	p, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true,
		AllowWorkspaceChanges: true}, key("channel write policy"))
	if err != nil {
		t.Fatal(err)
	}
	main := f.message(t, domain.MessageInput{Content: "群聊讨论", Routing: domain.RoutePublic}, key("main topic")).Message
	other := f.message(t, domain.MessageInput{Content: "新话题：目录维护", Routing: domain.RoutePublic}, key("other topic")).Message
	override, err := f.s.SavePolicy(f.ctx, main.Scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true,
		AllowPreparation: true}, key("main read-only policy"))
	if err != nil {
		t.Fatal(err)
	}
	r := f.message(t, domain.MessageInput{Content: "请修改文件。"}, key("main write request"))
	if r.Message.Scope != main.Scope || r.Task != nil || r.Decision == nil ||
		r.Decision.Question.PolicyOperation != domain.WorkspaceWrite || r.Decision.Question.PolicyRevision != override.Revision {
		t.Fatal("main topic admission did not honor its scoped override")
	}
	for _, tc := range []struct {
		name, query string
		revision    int64
		grants      []domain.ID
	}{
		{"default main topic", "", r.Decision.Question.PolicyRevision, nil},
		{"explicit main topic", "?thread_id=" + string(main.ThreadID), override.Revision, nil},
		{"other topic", "?thread_id=" + string(other.ThreadID), p.Revision, []domain.ID{grant.ID}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"operation":"workspace_write"}`
			w := policyRequest(t, f, http.MethodPost, "/policy/preview"+tc.query, body)
			var out domain.PolicyPreview
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
				t.Fatalf("policy preview status = %d: %v", w.Code, err)
			}
			if out.Eligible != (len(tc.grants) != 0) || out.PolicyRevision != tc.revision || !slices.Equal(out.GrantIDs, tc.grants) {
				t.Fatalf("preview = %+v, want revision %d and grants %v", out, tc.revision, tc.grants)
			}
		})
	}
}
