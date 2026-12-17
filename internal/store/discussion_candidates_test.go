package store

import (
	"testing"

	"agentworkspace/internal/domain"
)

func TestDiscussionParticipationOnlyUsesEarlierPublicMainPosts(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	var through int64
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		requireOK(t, tx.SaveTask(domain.Task{ID: "area", ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID,
			TaskInput: domain.TaskInput{Title: "调研", Kind: domain.GeneralTask}, Revision: 1, Status: domain.TaskOpen, CreatedAt: f.at}))
		for _, id := range []domain.ID{"old", "public", "private", "area", "other", "user", "future"} {
			m := f.message(id)
			m.SenderID, m.SourceKind = "worker", domain.SourceMember
			switch id {
			case "public":
				m.Content = "检索示例 token=sample-value"
			case "private":
				m.Background = true
			case "area":
				m.SubareaID = "area"
			case "other":
				m.ChannelID = "c2"
			case "user":
				m.SenderID, m.SourceKind = domain.LocalUser, domain.SourceUser
			}
			saved, err := tx.InsertMessage(m)
			requireOK(t, err)
			if id == "user" {
				through = saved.Sequence
			}
		}
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		recent, err := r.RecentChatContributions(f.scope, through)
		requireOK(t, err)
		if len(recent) != 1 || recent[0].ID != "public" || recent[0].SenderID != "worker" ||
			!recent[0].CreatedAt.Equal(f.at) || recent[0].Content != "检索示例 [已隐藏凭据]" {
			t.Fatalf("候选资料应仅使用本轮可见且已脱敏的最近一次主频道发言，得到 %+v", recent)
		}
		return nil
	}))
}
