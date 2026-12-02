package platform_test

import (
	"errors"
	"testing"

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
			_ = writeGrant(t, f, worker.ID, "work directory")
			destination := f.message(t, domain.MessageInput{Content: "新话题：后续工作", Routing: domain.RoutePublic}, key("separate topic"))
			r := f.message(t, domain.MessageInput{Content: "请修改文件。", RecipientMemberIDs: []domain.ID{worker.ID}}, key("original write"))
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
