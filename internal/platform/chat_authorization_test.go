package platform_test

import (
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestChatStartRequiresTheUsersAffirmativeInstruction(t *testing.T) {
	cases := []struct {
		name         string
		message      string
		goal         bool
		task         bool
		decision     domain.DecisionKind
		noDiscussion bool
	}{
		{"deferred", "开工日期还没定，先不要执行。", true, false, "", true},
		{"deferred after command", "按刚才讨论的开始做？暂时别动手。", true, false, "", true},
		{"hypothetical", "如果今天能开工，按刚才讨论的开始做。", true, false, "", false},
		{"date", "开工时间还需要跟负责人确认。", true, false, "", false},
		{"status report", "开工了。", true, false, "", false},
		{"quoted across a line", "负责人刚才说：\n开始做。", true, false, "", false},
		{"quoted", "负责人刚才说：“按刚才讨论的开始做。” 我转述一下。", true, false, "", false},
		{"reported without quotes", "负责人刚才说，按刚才讨论的开始做。", true, false, "", false},
		{"accept plan", "就按这个方案办吧，现在交给你做。", true, true, "", false},
		{"resume discussion", "按刚才讨论的开始做。", true, true, "", false},
		{"synonym", "那就照约定落实吧。", true, true, "", false},
		{"missing objective", "按刚才讨论的开始做。", false, false, domain.ClarificationDecision, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			owner := f.member(t, "负责人", domain.Permanent)
			setup := "新话题：导出检查"
			if tc.goal {
				setup = "目标：核对旧版 CSV"
			}
			first := f.message(t, domain.MessageInput{Content: setup, Routing: domain.RoutePublic}, key("setup"))
			res := f.message(t, domain.MessageInput{Content: tc.message, ThreadID: first.Message.ThreadID}, key("instruction"))
			viewErr := f.db.View(f.ctx, func(r domain.Reader) error {
				tasks, err := r.ThreadTasks(first.Message.Scope)
				if err != nil {
					return err
				}
				for _, task := range tasks {
					persisted, err := r.Task(first.Message.Scope, task.ID)
					if err != nil {
						return err
					}
					if !tc.task || persisted.Mandate == nil || persisted.Assignment == nil {
						t.Errorf("persisted task %s, mandate=%t, assignment=%t", persisted.ID, persisted.Mandate != nil, persisted.Assignment != nil)
						continue
					}
					if persisted.Mandate.OriginMessageID != res.Message.ID || persisted.Mandate.AuthorityKind != domain.ExplicitAuthority ||
						persisted.Assignment.MemberID != owner.ID || !strings.Contains(persisted.Description, "核对旧版 CSV") {
						t.Errorf("authority or objective lost: %+v", persisted)
					}
				}
				if tc.task && len(tasks) != 1 {
					t.Errorf("persisted tasks=%d, want task=%t", len(tasks), tc.task)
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
					if d.Kind != tc.decision || d.SourceMessageID != res.Message.ID || d.Question.RequestedTask != nil {
						t.Errorf("persisted decision kind=%s, can authorize undefined work=%t", d.Kind, d.Question.RequestedTask != nil)
					}
				} else if tc.decision != "" {
					t.Errorf("missing decision %s", tc.decision)
				}
				return nil
			})
			if viewErr != nil {
				t.Fatal(viewErr)
			}
		})
	}
}
