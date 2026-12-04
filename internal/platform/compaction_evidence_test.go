package platform

import (
	"encoding/json"
	"slices"
	"testing"

	"agentworkspace/internal/domain"
)

func TestCompactionEvidenceUsesOnlyBoundTaskInput(t *testing.T) {
	scope := domain.Scope{ProjectID: "project", ChannelID: "channel", ThreadID: "thread"}
	job := run{turn: domain.Turn{Scope: scope, SessionID: "session"},
		session: domain.Session{ID: "session"}, member: domain.Member{ID: "member"}}
	history := domain.Message{Scope: scope, ID: "unbound-history", Sequence: 2, Content: "同话题的其他历史"}
	pending := domain.Message{Scope: scope, ID: "bound-task-input", Sequence: 3, Content: "本轮工作输入"}
	moved := domain.Message{Scope: scope, ID: "moved", Sequence: 4, EffectiveThreadID: "other", Content: "已移出"}
	encoded, err := json.Marshal(struct {
		History []domain.Message `json:"history"`
		Pending []domain.Message `json:"pending"`
	}{[]domain.Message{history}, []domain.Message{pending, moved}})
	if err != nil {
		t.Fatal(err)
	}
	work, err := describeDeliveredContext(encoded, job, "task", 7, "assignment")
	if err != nil || work.TaskID != "task" || work.TaskRevision != 7 || work.AssignmentID != "assignment" ||
		len(work.Sources) != 1 || work.Sources[0].ID != pending.ID {
		t.Fatalf("bound task delivery proof = %+v, %v", work, err)
	}
	chat, err := describeDeliveredContext(encoded, job, "", 0, "")
	if err != nil || len(chat.Sources) != 2 || !slices.Equal([]domain.ID{chat.Sources[0].ID, chat.Sources[1].ID}, []domain.ID{history.ID, pending.ID}) {
		t.Fatalf("chat delivery proof = %+v, %v", chat, err)
	}
}
