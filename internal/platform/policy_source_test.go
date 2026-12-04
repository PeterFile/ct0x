package platform_test

import (
	"errors"
	"slices"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestAuthorizationCannotFollowSourceMovedToAnotherTopic(t *testing.T) {
	for _, approved := range []bool{false, true} {
		name := "pending decision"
		if approved {
			name = "approved mandate"
		}
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			worker := f.member(t, "执行成员", domain.Permanent)
			grant := writeGrant(t, f, worker.ID, "work directory")
			destination := f.publicTopicMessage(t, "新话题：后续工作", "后续工作", "separate topic")
			r := f.routedMessage(t, domain.MessageInput{Content: "请修改文件。", RecipientMemberIDs: []domain.ID{worker.ID}}, key("original write"), policyDirectoryProposal(grant, routeproposal.WorkspaceWrite))
			if r.Decision == nil {
				t.Fatal("expected a scoped authorization preview")
			}
			choice := 0
			in := domain.AnswerInput{Version: r.Decision.Version, OptionIndex: &choice}
			var task domain.Task
			if approved {
				if _, err := f.s.AnswerDecision(f.ctx, r.Decision.ID, in, key("approve before correction")); err != nil {
					t.Fatal(err)
				}
				page, err := f.s.Tasks(f.ctx, r.Message.Scope, domain.PageQuery{})
				if err != nil || len(page.Items) != 1 {
					t.Fatalf("expected the original authorized task: %v", err)
				}
				task = page.Items[0]
			}
			_, err := f.s.CorrectThread(f.ctx, f.scope, domain.ThreadCorrectionInput{MessageID: r.Message.ID, ThreadID: destination.Message.ThreadID}, key("move source"))
			if err != nil {
				t.Fatal(err)
			}
			if approved {
				_, err = f.s.StartAttempt(f.ctx, r.Message.Scope, task.ID, domain.AttemptInput{}, key("attempt after correction"))
			} else {
				_, err = f.s.AnswerDecision(f.ctx, r.Decision.ID, in, key("answer after correction"))
			}
			if !errors.Is(err, domain.PreconditionFailed) {
				t.Fatalf("authorization survived moving its source: %v", err)
			}
		})
	}
}

func TestPermanentTopicGrantDependsOnItsOwnCurrentRequest(t *testing.T) {
	const read = "请调查 AUTH-51 的目录样本。"
	const write = "请修改文件 AUTH-51。"
	for _, tc := range []struct {
		moved, current string
		operation      domain.PolicyOperation
	}{
		{read, write, domain.ReadOnlyInvestigation},
		{write, read, domain.WorkspaceWrite},
	} {
		t.Run(string(tc.operation), func(t *testing.T) {
			f := newFixture(t)
			worker, other := f.member(t, "执行成员", domain.Permanent), f.member(t, "经另行确认的成员", domain.Permanent)
			grant, otherGrant := writeGrant(t, f, worker.ID, "topic directory"), writeGrant(t, f, other.ID, "separate directory")
			if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{MaxAdmissions: 8}, key("admission limit")); err != nil {
				t.Fatal(err)
			}
			topic := f.fixtureTopic(t, "AUTH-51", "permanent approvals")
			request := func(text string, recipient domain.ID, idem string) domain.MessageResult {
				t.Helper()
				target := grant
				if recipient == other.ID {
					target = otherGrant
				}
				need := routeproposal.WorkspaceRead
				if text == write {
					need = routeproposal.WorkspaceWrite
				}
				return f.routedMessage(t, domain.MessageInput{Content: text, ThreadID: topic.ThreadID, RecipientMemberIDs: []domain.ID{recipient}}, key(idem), policyDirectoryProposal(target, need))
			}
			answer := func(r domain.MessageResult, effect string, grant domain.WorkspaceGrant, idem string) {
				t.Helper()
				if r.Decision == nil || r.Task != nil {
					t.Fatal("request did not produce an authorization decision")
				}
				i := slices.IndexFunc(r.Decision.Question.Options, func(o domain.DecisionOption) bool {
					return o.Effect == effect && o.MemberID == grant.MemberID && o.GrantID == grant.ID
				})
				if i < 0 {
					t.Fatal("authorization did not offer the exact member and directory")
				}
				if _, err := f.s.AnswerDecision(f.ctx, r.Decision.ID, domain.AnswerInput{Version: r.Decision.Version, OptionIndex: &i}, key(idem)); err != nil {
					t.Fatal(err)
				}
			}
			originalRead := request(read, worker.ID, "read request")
			answer(originalRead, "authorize_permanent", grant, "permanent read")
			originalWrite := request(write, worker.ID, "write request")
			answer(originalWrite, "authorize_permanent", grant, "permanent write")
			original := originalRead
			if tc.moved == write {
				original = originalWrite
			}
			prior := request(tc.moved, worker.ID, "repeat current authorization")
			if prior.Task == nil || prior.Decision != nil || prior.Message.Scope != original.Message.Scope {
				t.Fatal("current authorization did not admit work in its original scope")
			}
			answer(request(tc.moved, other.ID, "separate request"), "authorize", otherGrant, "one-time authorization")
			page, err := f.s.Tasks(f.ctx, original.Message.Scope, domain.PageQuery{})
			i := slices.IndexFunc(page.Items, func(task domain.Task) bool { return task.AssigneeMemberID == other.ID })
			if err != nil || i < 0 {
				t.Fatalf("explicitly authorized task missing: %v", err)
			}
			explicit := page.Items[i]
			destination := f.publicTopicMessage(t, "新话题：另一个请求", "另一个请求", "separate topic")
			if _, err := f.s.CorrectThread(f.ctx, f.scope, domain.ThreadCorrectionInput{MessageID: original.Message.ID,
				ThreadID: destination.Message.ThreadID}, key("move original request")); err != nil {
				t.Fatal(err)
			}
			preview, err := f.s.PreviewPolicy(f.ctx, original.Message.Scope, domain.PolicyPreviewInput{Operation: tc.operation, MemberID: worker.ID})
			if err != nil || preview.Eligible || len(preview.GrantIDs) != 0 {
				t.Errorf("preview reused authorization after its request moved: %+v, %v", preview, err)
			}
			r := request(tc.moved, worker.ID, "repeat moved authorization")
			if r.Task != nil || r.Decision == nil || r.Message.Scope != original.Message.Scope {
				t.Errorf("moved request still authorized fresh work in its old scope: task=%t decision=%t", r.Task != nil, r.Decision != nil)
			}
			if _, err := f.s.StartAttempt(f.ctx, original.Message.Scope, prior.Task.ID, domain.AttemptInput{}, key("restart policy work")); !errors.Is(err, domain.PreconditionFailed) {
				t.Errorf("policy-authorized work could still start with a moved request: %v", err)
			}
			if _, err := f.s.StartAttempt(f.ctx, original.Message.Scope, explicit.ID, domain.AttemptInput{}, key("start explicit work")); err != nil {
				t.Errorf("moving the permanent source invalidated a separate explicit grant: %v", err)
			}
			current := request(tc.current, worker.ID, "repeat unrelated authorization")
			if current.Task == nil || current.Decision != nil || current.Message.Scope != original.Message.Scope {
				t.Error("moving one request invalidated the other permanent grant")
			}
		})
	}
}
