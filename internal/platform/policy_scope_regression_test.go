package platform_test

import (
	"context"
	"encoding/json"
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

const noWorkspaceWrites = "约束：不要修改文件，只提交方案"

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
			r := readSettledInvestigationChat(t, f, libraryAPI(t, f), f.scope, "chat-investigation", domain.MessageInput{Content: tc.request})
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
	api := libraryAPI(t, f)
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
			r := readSettledInvestigationChat(t, f, api, f.scope, key(tc.request).PayloadSHA256, domain.MessageInput{Content: tc.request})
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
			setChatDefault(t, f, worker.ID, "draft-default")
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
			origin := f.message(t, domain.MessageInput{Content: "先草拟任务。目标：" + tc.goal + "。" + tc.description + "，列出结论",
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
			readSample := func(req domain.RunRequest, grantID domain.ID) (domain.ToolReadWorkspaceFileResult, error) {
				return policyMCP[domain.ToolReadWorkspaceFileResult](t, api, req.MCPToken, domain.ToolReadWorkspaceFile,
					domain.ToolReadWorkspaceFileInput{Path: "sample.txt", ReadGrantID: grantID})
			}
			if _, err := readSample(discussion, grant.ID); !errors.Is(err, domain.Forbidden) {
				t.Fatalf("discussion received workspace access before approval: %v", err)
			}
			proposal := domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "propose"},
				SourceMessageID: origin.ID, Title: tc.goal, RequirementQuote: "列出结论"}
			if tc.read {
				proposal.WorkspaceNeed, proposal.GrantID = domain.ReadOnlyInvestigation, grant.ID
			}
			out, err := policyMCP[domain.MessageResult](t, api, discussion.MCPToken, domain.ToolCreateTask, proposal)
			if err != nil || out.Decision == nil || out.Task != nil {
				t.Fatalf("proposal should await the user: %+v %v", out, err)
			}
			d := *out.Decision
			var wanted domain.ID
			if tc.read {
				wanted = grant.ID
				if d.Question.PolicyOperation != domain.ReadOnlyInvestigation {
					t.Errorf("readonly directory draft offered operation %q", d.Question.PolicyOperation)
				}
			}
			choice := slices.IndexFunc(d.Question.Options, func(o domain.DecisionOption) bool {
				return o.Effect == "authorize" && (o.MemberID == worker.ID || (!tc.read && o.MemberID == "")) && o.GrantID == wanted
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
			tasks, err := f.s.Tasks(f.ctx, origin.Scope, domain.PageQuery{})
			if tc.revoke {
				if answer.Code != http.StatusPreconditionFailed || err != nil || len(tasks.Items) != 0 {
					t.Fatalf("revoked grant was not rejected: HTTP %d, tasks=%d, %v", answer.Code, len(tasks.Items), err)
				}
				return
			}
			approved := libraryResponse[domain.Decision](t, answer, http.StatusOK)
			if err != nil || len(tasks.Items) != 1 {
				t.Fatalf("approved proposal did not create one task: %v", err)
			}
			work, err := f.s.Task(f.ctx, origin.Scope, tasks.Items[0].ID)
			var expected []domain.ID
			if wanted != "" {
				expected = []domain.ID{wanted}
			}
			if err != nil || work.WorkspaceWrite || work.Mandate == nil || work.Mandate.OriginMessageID != approved.AnswerMessageID ||
				!slices.Equal(work.Mandate.GrantIDs, expected) {
				t.Errorf("approved draft did not pin exactly the selected directory: %+v, %v", work.Mandate, err)
			}
			close(finishDiscussion)
			run := nextRun(t, f.p)
			var identity domain.ExecutionIdentity
			waitFor(t, func() bool {
				var err error
				identity, err = f.s.AuthenticateMember(f.ctx, run.MCPToken)
				return err == nil && identity.TaskID == work.ID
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
			if _, err := policyMCP[domain.ToolWriteWorkspaceFileResult](t, api, run.MCPToken, domain.ToolWriteWorkspaceFile,
				domain.ToolWriteWorkspaceFileInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "write-outside-mandate"},
					Content: content, WriteGrantID: other.ID, Path: "changed.txt"}); !errors.Is(err, domain.Forbidden) {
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
