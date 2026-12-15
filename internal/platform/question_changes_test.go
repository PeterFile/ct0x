package platform_test

import (
	"testing"

	"agentworkspace/internal/domain"
)

func TestQuestionChanges(t *testing.T) {
	for _, target := range []string{"question", "message"} {
		t.Run(target, func(t *testing.T) {
			f := collaborationSetup(t, true)
			run := f.next(t)
			grants, err := f.s.Grants(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(grants.Items) != 1 {
				t.Fatalf("授权数量 %d，%v", len(grants.Items), err)
			}
			grant := grants.Items[0]
			_, err = policyMCP[domain.ToolWriteWorkspaceFileResult](t, f.server, run.request.MCPToken, domain.ToolWriteWorkspaceFile,
				domain.ToolWriteWorkspaceFileInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "prepare"}, WriteGrantID: grant.ID, Path: "preview.txt", Content: "样本预览\n"})
			if err != nil {
				t.Fatal(err)
			}
			ask := func(r taskRun, key, text string) domain.Decision {
				t.Helper()
				d, err := policyMCP[domain.Decision](t, f.server, r.request.MCPToken, domain.ToolProposeTaskDecision,
					domain.ToolProposeDecisionInput{ToolWrite: domain.ToolWrite{IdempotencyKey: key}, TaskID: r.identity.TaskID, Question: text})
				if err != nil {
					t.Fatal(err)
				}
				return d
			}
			ask(run, "scope", "要核对样本范围吗？")
			const prompt = "要保留周末的样本吗？"
			question := ask(run, "weekend", prompt)
			want := question.SourceMessageID
			if target == "question" {
				f.message(t, domain.MessageInput{RecipientMemberIDs: []domain.ID{f.child.ID}, Content: "也请核对一下样本范围"}, key("parallel"))
				other := f.next(t)
				parallel := ask(other, "parallel-weekend", prompt)
				close(other.release)
				awaitWorkspaceMCPWriteState(t, f.fixture, other.identity.TurnID, domain.RunSucceeded)
				if parallel.SourceMessageID == want || parallel.AuthorMemberID != f.child.ID {
					t.Fatal("并行同文提问没有独立来源")
				}
			} else {
				message, err := policyMCP[domain.MessageResult](t, f.server, run.request.MCPToken, domain.ToolSendMessage,
					domain.ToolSendMessageInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "notice"}, Content: "已生成预览"})
				if err != nil {
					t.Fatal(err)
				}
				want = message.Message.ID
			}
			close(run.release)
			awaitWorkspaceMCPWriteState(t, f.fixture, run.identity.TurnID, domain.RunSucceeded)
			reopenFixture(t, &f.fixture)
			rows, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{})
			if err != nil || len(rows.Items) != 1 || rows.Items[0].RunID != run.identity.TurnID || rows.Items[0].ReplyMessageID != want {
				t.Fatalf("本轮变更未单独关联到 %s，%+v %v", target, rows.Items, err)
			}
			check := func(scope domain.Scope, count int) {
				t.Helper()
				got, err := f.s.Changes(f.ctx, scope, domain.ChangesQuery{MessageIDs: []domain.ID{question.SourceMessageID}})
				if err != nil || len(got.Items) != count {
					t.Fatalf("问题下有 %d 条变更，预期 %d，%v", len(got.Items), count, err)
				}
			}
			if target == "message" {
				check(f.scope, 0)
				return
			}
			check(f.scope, 1)
			check(domain.Scope{ProjectID: f.scope.ProjectID, ChannelID: "other"}, 0)
			verifyChangesBrowser(t, f.s, "question-changes")
			if _, err := f.s.RevokeGrant(f.ctx, f.scope, grant.ID, key("revoke-preview")); err != nil {
				t.Fatal(err)
			}
			check(f.scope, 0)
		})
	}
}
