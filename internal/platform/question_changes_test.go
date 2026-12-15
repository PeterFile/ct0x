package platform_test

import (
	"os"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
)

func TestQuestionChanges(t *testing.T) {
	for _, target := range []string{"question", "message"} {
		t.Run(target, func(t *testing.T) {
			root := t.TempDir()
			f := collaborationFixture{fixture: newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root), running: make(chan taskRun, 8)}
			f.owner = f.member(t, "任务负责人", domain.Permanent)
			f.child = f.member(t, "协作成员", domain.Permanent)
			f.executor = &projectProbeProvider{testProvider: f.p, stopped: make(chan string, 1)}
			reopenFixture(t, &f.fixture)
			f.server = libraryAPI(t, f.fixture)
			_, grant := f.authorizeWrite(t, f.owner, root)
			f.startCollaborationRuns(t)
			run := f.next(t)
			if run.request.NativeScope == nil || run.request.CWD != grant.ResolvedRoot {
				t.Fatal("原生执行未获得项目目录")
			}
			err := os.WriteFile(filepath.Join(run.request.CWD, "preview.txt"), []byte("样本预览\n"), 0600)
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
