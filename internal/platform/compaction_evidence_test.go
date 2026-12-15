package platform

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

func TestCompactionEvidenceUsesOnlyBoundTaskInput(t *testing.T) {
	scope := domain.Scope{ProjectID: "project", ChannelID: "channel"}
	job := run{turn: domain.Turn{Scope: scope, SessionID: "session"},
		session: domain.Session{ID: "session"}, member: domain.Member{ID: "member"}}
	history := domain.Message{Scope: scope, ID: "unbound-history", Sequence: 2, Content: "同频道未关联的历史"}
	pending := domain.Message{Scope: scope, ID: "bound-task-input", Sequence: 3, Content: "本轮工作输入"}
	moved := domain.Message{Scope: scope, ID: "moved", Sequence: 4, Content: "其他频道"}
	moved.ChannelID = "other"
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

func TestTeamPreviewIsNotAFullDelivery(t *testing.T) {
	scope := domain.Scope{ProjectID: "project", ChannelID: "channel"}
	job := run{turn: domain.Turn{Scope: scope, SessionID: "session"}, session: domain.Session{ID: "session"}, member: domain.Member{ID: "member"}}
	pending := domain.Message{Scope: scope, ID: "pending", TaskID: "work", Sequence: 5, Content: strings.Repeat("用户", 300), SourceKind: domain.SourceUser, ReplyToMessageID: "quoted"}
	history := []domain.Message{
		{Scope: scope, ID: "long", Sequence: 1, Content: strings.Repeat("背景", 300) + "历史末尾", SourceKind: domain.SourceMember},
		{Scope: scope, ID: "quoted", Sequence: 2, Content: strings.Repeat("引用", 300) + "引用末尾", SourceKind: domain.SourceMember},
		{Scope: scope, ID: "user", Sequence: 3, Content: strings.Repeat("原话", 300) + "用户末尾", SourceKind: domain.SourceUser},
		{Scope: scope, ID: "other-source", Sequence: 4, TaskID: "another", SubareaID: "another", SourceKind: domain.SourceMember, Content: "无关任务摘要"},
	}
	data, err := contextpack.Build(contextpack.Input{Scope: scope, Responsibility: "协调", History: history, Pending: []domain.Message{pending}, MaxBytes: 64 << 10})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "无关任务摘要") || strings.Contains(string(data), "other-source") || strings.Contains(string(data), "历史末尾") || !strings.Contains(string(data), `"excerpt_only":true`) || !strings.Contains(string(data), pending.Content) || !strings.Contains(string(data), "用户末尾") || !strings.Contains(string(data), "引用末尾") {
		t.Fatal("长文本短摘丢失了用户原话或引用")
	}
	proof, err := describeDeliveredContext(data, job, "", 0, "")
	if err != nil || len(proof.Sources) != 3 || proof.Sources[0].ID != "quoted" || proof.Sources[2].ID != "pending" {
		t.Fatalf("短摘进入原文压缩证据 %+v %v", proof.Sources, err)
	}
}
