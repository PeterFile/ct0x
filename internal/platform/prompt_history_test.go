package platform

import (
	"strings"
	"testing"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

type taskHistoryFixture struct {
	domain.Reader
	events []domain.TaskMessage
}

func (r taskHistoryFixture) TaskMessages(_ domain.Scope, _ domain.ID, after, through int64) ([]domain.TaskMessage, error) {
	var visible []domain.TaskMessage
	for _, item := range r.events {
		if item.Sequence > after && item.Sequence <= through {
			visible = append(visible, item)
		}
	}
	return visible, nil
}

func TestWorkPromptUsesTaskEventOrderAndRedactsUnlinkedQuote(t *testing.T) {
	scope := domain.Scope{ProjectID: "project", ChannelID: "channel"}
	old := domain.Message{Scope: scope, ID: "legacy-csv", Sequence: 1, SourceKind: domain.SourceUser, Content: "必须兼容旧版 CSV",
		ReplyToMessageID: "unlinked", QuoteExcerpt: "无关讨论原文", QuotedSourceKind: domain.SourceUser}
	trigger := domain.Message{Scope: scope, ID: "trigger", Sequence: 250, SourceKind: domain.SourceUser, Content: "核对 CSV 空表头"}
	late := domain.Message{Scope: scope, ID: "late-link", Sequence: 3, SourceKind: domain.SourceUser, Content: "认领后关联"}
	tx := taskHistoryFixture{events: []domain.TaskMessage{{Sequence: 7, Message: old}, {Sequence: 8, Message: late}}}
	job := run{turn: domain.Turn{Scope: scope, TaskID: "csv", ContextThrough: 7}}
	input := contextpack.Input{Scope: scope, TaskID: job.turn.TaskID, TaskRevision: 2, AfterSequence: 6, Pending: []domain.Message{trigger}, MaxBytes: 4096}
	positions, err := loadRunHistory(tx, job, "assignment", &input)
	if err != nil {
		t.Fatal(err)
	}
	prompt, err := contextpack.Build(input)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(prompt), old.Content) || strings.Contains(string(prompt), old.QuoteExcerpt) ||
		strings.Contains(string(prompt), late.Content) {
		t.Fatalf("task context = %s", prompt)
	}
	confirmed, err := confirmedContextThrough(prompt, input.AfterSequence, positions)
	if err != nil || confirmed != 7 {
		t.Fatalf("confirmed task event position = %d, %v", confirmed, err)
	}
	input.AfterSequence = confirmed
	positions, err = loadRunHistory(tx, job, "assignment", &input)
	if err != nil || len(positions) != 0 || len(input.History) != 0 {
		t.Fatalf("confirmed task material replayed: %+v, %v", input.History, err)
	}
}
