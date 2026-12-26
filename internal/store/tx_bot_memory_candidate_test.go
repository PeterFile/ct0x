package store

import (
	"errors"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestBotMemoryCandidateReview(t *testing.T) {
	f := newChatChanges(t)
	c := domain.MemoryCandidate{
		MemorySource: domain.MemorySource{
			CandidateID: "a", MemberID: "owner", TurnID: "turn", ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID,
			MessageID: "source", Source: "处理记录第 3 页", CreatedAt: f.at,
		},
		BotID: "bot", Content: "备选内容", Status: domain.MemoryCandidatePending,
	}
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		requireOK(t, tx.SaveBot(domain.Bot{ID: c.BotID, Name: "助手", WorkspaceID: defaultWorkspaceID, CreatedAt: f.at, UpdatedAt: f.at}))
		member, err := tx.Member(f.scope, c.MemberID)
		requireOK(t, err)
		member.BotID, member.BotOverrides, member.Avatar = c.BotID, &domain.BotOverrides{}, &domain.BotAvatar{}
		requireOK(t, tx.SaveMember(member))
		requireOK(t, tx.InsertTurn(domain.Turn{
			ID: c.TurnID, Scope: f.scope, MemberID: c.MemberID, SessionID: "session", DeliveryID: "delivery", WakeupID: "wake",
			ClaimToken: "fixture", State: domain.RunRunning, CreatedAt: f.at, UpdatedAt: f.at,
		}))
		for _, invalid := range []func(*domain.MemoryCandidate){
			func(m *domain.MemoryCandidate) { m.BotID = "other" },
			func(m *domain.MemoryCandidate) { m.MemberID = "worker" },
			func(m *domain.MemoryCandidate) { m.ChannelID = "c2" },
			func(m *domain.MemoryCandidate) { m.MessageID = "other" },
			func(m *domain.MemoryCandidate) { m.TurnID = "other" },
			func(m *domain.MemoryCandidate) { m.Status = domain.MemoryCandidateApproved },
			func(m *domain.MemoryCandidate) { m.Source = " " },
			func(m *domain.MemoryCandidate) { m.Source = "https://example.invalid/article?query=test" },
			func(m *domain.MemoryCandidate) { m.Content = "密码：测试" },
			func(m *domain.MemoryCandidate) { m.Content = "\x00" },
			func(m *domain.MemoryCandidate) { m.Source = strings.Repeat("a", domain.MaxMemorySourceBytes+1) },
			func(m *domain.MemoryCandidate) { m.Content = strings.Repeat("a", domain.MaxMemoryCandidateBytes+1) },
		} {
			bad := c
			invalid(&bad)
			if err := tx.InsertMemoryCandidate(bad); !errors.Is(err, domain.Invalid) {
				t.Fatalf("错误来源或内容获准入库，返回 %v", err)
			}
		}
		requireOK(t, tx.InsertMemoryCandidate(c))
		other := c
		other.CandidateID, other.MessageID = "b", ""
		requireOK(t, tx.InsertMemoryCandidate(other))
		if err := tx.InsertMemoryCandidate(c); !errors.Is(err, domain.Conflict) {
			t.Fatalf("重复提交返回 %v", err)
		}
		return nil
	}))
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		if _, err := tx.MemoryCandidate("other", "a"); !errors.Is(err, domain.NotFound) {
			t.Fatalf("其他 Bot 读取返回 %v", err)
		}
		page, err := tx.MemoryCandidates("bot", "pending", domain.PageQuery{Limit: 1})
		requireOK(t, err)
		if page.PendingCount != 2 || len(page.Items) != 1 || page.Items[0].CandidateID != "b" || page.Items[0].MessageID != "" || page.NextCursor == "" {
			t.Fatalf("第一页 %+v", page)
		}
		requireOK(t, tx.ReviewMemoryCandidate("bot", "b", "", f.at.Add(time.Second)))
		next, err := tx.MemoryCandidates("bot", "pending", domain.PageQuery{Limit: 1, Before: page.NextCursor})
		requireOK(t, err)
		if next.PendingCount != 1 || len(next.Items) != 1 || next.Items[0] != c || next.NextCursor != "" {
			t.Fatalf("第二页 %+v", next)
		}
		requireOK(t, tx.ReviewMemoryCandidate("bot", "a", "approved-item", f.at.Add(time.Second)))
		for _, id := range []domain.ID{"a", "b"} {
			if err := tx.ReviewMemoryCandidate("bot", id, "different", f.at); !errors.Is(err, domain.Conflict) {
				t.Fatalf("重复审核返回 %v", err)
			}
		}
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		for status, memory := range map[string]domain.ID{"approved": "approved-item", "rejected": ""} {
			page, err := r.MemoryCandidates("bot", status, domain.PageQuery{})
			requireOK(t, err)
			if page.PendingCount != 0 || len(page.Items) != 1 || page.Items[0].Status != status || page.Items[0].MemoryID != memory ||
				page.Items[0].ReviewedAt == nil || !page.Items[0].ReviewedAt.Equal(f.at.Add(time.Second)) || page.Items[0].Source != c.Source {
				t.Fatalf("审核记录 %+v", page)
			}
		}
		return nil
	}))
}
