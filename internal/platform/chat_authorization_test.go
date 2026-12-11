package platform_test

import (
	"strings"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestChatStartRequiresTheUsersAffirmativeInstruction(t *testing.T) {
	cases := []struct {
		name         string
		message      string
		intent       routeproposal.Intent
		goal         bool
		authorize    bool
		decision     domain.DecisionKind
		noDiscussion bool
	}{
		{"deferred", "开工日期还没定，先不要执行。", routeproposal.Discuss, true, false, "", false},
		{"deferred after command", "按刚才讨论的开始做？暂时别动手。", routeproposal.Discuss, true, false, "", false},
		{"hypothetical", "如果今天能开工，按刚才讨论的开始做。", routeproposal.Discuss, true, false, "", false},
		{"date", "开工时间还需要跟负责人确认。", routeproposal.Discuss, true, false, "", false},
		{"status report", "开工了。", routeproposal.Discuss, true, false, "", false},
		{"quoted across a line", "负责人刚才说：\n开始做。", routeproposal.Discuss, true, false, "", false},
		{"quoted", "负责人刚才说：“按刚才讨论的开始做。” 我转述一下。", routeproposal.Discuss, true, false, "", false},
		{"reported without quotes", "负责人刚才说，按刚才讨论的开始做。", routeproposal.Discuss, true, false, "", false},
		{"accept plan", "就按这个方案办吧，现在交给你做。", routeproposal.NewWork, true, true, domain.AuthorizationDecision, true},
		{"resume discussion", "按刚才讨论的开始做。", routeproposal.NewWork, true, true, domain.AuthorizationDecision, true},
		{"synonym", "那就照约定落实吧。", routeproposal.NewWork, true, true, domain.AuthorizationDecision, true},
		{"missing objective", "按刚才讨论的开始做。", routeproposal.Clarify, false, false, domain.ClarificationDecision, true},
		{"discussion only", "只讨论旧版 CSV 的原因，先别开工。", routeproposal.NewWork, true, false, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			owner := f.member(t, "负责人", domain.Permanent)
			in := domain.MessageInput{Content: tc.message}
			spec := fixtureRouteSpec{Intent: tc.intent}
			if tc.goal {
				first := f.message(t, domain.MessageInput{Content: "核对旧版 CSV"}, key("setup"))
				in.ReplyToMessageID = first.Message.ID
				if tc.intent == routeproposal.NewWork {
					spec.ObjectiveText = first.Message.Content
				}
			}
			res := f.routedMessage(t, in, key("instruction"), spec)
			if res.Task != nil {
				t.Fatalf("model proposal itself admitted a task: %+v", res.Task)
			}
			if err := f.db.View(f.ctx, func(r domain.Reader) error {
				tasks, err := r.Tasks(f.scope, domain.PageQuery{})
				if err != nil {
					return err
				}
				if len(tasks.Items) != 0 {
					t.Errorf("model proposal persisted tasks before authorization: %+v", tasks)
				}
				if tc.noDiscussion {
					dispatches, err := r.DispatchQueue(20, 0)
					if err != nil {
						return err
					}
					wakeups, err := r.WakeupQueue(20, domain.Wakeup{})
					if err != nil {
						return err
					}
					if len(dispatches)+len(wakeups) != 0 {
						t.Errorf("queued dispatches=%d, wakeups=%d", len(dispatches), len(wakeups))
					}
				}
				if res.Decision != nil {
					d, err := r.Decision(res.Decision.ID)
					if err != nil {
						return err
					}
					if d.Kind != tc.decision || d.SourceMessageID != res.Message.ID || (d.Question.RequestedTask != nil) != tc.authorize {
						t.Errorf("persisted decision kind=%s, has a concrete authorization target=%t", d.Kind, d.Question.RequestedTask != nil)
					}
				} else if tc.decision != "" {
					t.Errorf("missing decision %s", tc.decision)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if tc.authorize {
				choice := 0
				answer, err := f.s.AnswerDecision(f.ctx, res.Decision.ID, domain.AnswerInput{Version: res.Decision.Version, OptionIndex: &choice}, key("authorize"))
				if err != nil {
					t.Fatal(err)
				}
				if err := f.db.View(f.ctx, func(r domain.Reader) error {
					tasks, err := r.Tasks(f.scope, domain.PageQuery{})
					if err != nil {
						return err
					}
					if len(tasks.Items) != 1 {
						t.Fatalf("persisted authorized tasks=%d, want 1", len(tasks.Items))
					}
					persisted, err := r.Task(f.scope, tasks.Items[0].ID)
					if err != nil {
						return err
					}
					if persisted.Mandate == nil || persisted.Assignment == nil ||
						persisted.Mandate.OriginMessageID != answer.AnswerMessageID || persisted.Mandate.AuthorityKind != domain.ExplicitAuthority ||
						persisted.Assignment.MemberID != owner.ID || !strings.Contains(persisted.Description, "核对旧版 CSV") {
						t.Errorf("human authority or objective lost: %+v", persisted)
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
