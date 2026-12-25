package platform

import (
	"fmt"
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

type historyChangesFixture struct {
	domain.Reader
	history   []domain.Message
	byMessage map[domain.ID][]domain.FileChange
	batches   []int
}

func (r *historyChangesFixture) History(domain.Scope, domain.HistoryQuery) (domain.Page[domain.Message], error) {
	return domain.Page[domain.Message]{Items: r.history}, nil
}

func (r *historyChangesFixture) Changes(_ domain.Scope, q domain.ChangesQuery) (domain.Page[domain.RunChanges], error) {
	r.batches = append(r.batches, len(q.MessageIDs))
	var items []domain.RunChanges
	for _, id := range q.MessageIDs {
		if files := r.byMessage[id]; len(files) > 0 {
			items = append(items, domain.RunChanges{ReplyMessageID: id, Files: files})
		}
	}
	return domain.Page[domain.RunChanges]{Items: items}, nil
}

func TestLoadRunHistoryPopulatesChangedFilesBatchedAndCapped(t *testing.T) {
	scope := domain.Scope{ProjectID: "p", ChannelID: "c"}
	var history []domain.Message
	byMsg := make(map[domain.ID][]domain.FileChange)
	for i := 1; i <= 55; i++ {
		id := domain.ID(fmt.Sprintf("m-%d", i))
		history = append(history, domain.Message{
			ID: id, Scope: scope, Sequence: int64(i), SourceKind: domain.SourceMember, Content: "完成",
		})
	}
	var many []domain.FileChange
	for i := range 40 {
		many = append(many, domain.FileChange{
			WorktreeDiffFile: domain.WorktreeDiffFile{Key: fmt.Sprintf("k-%d", i), Path: fmt.Sprintf("f-%d.go", i), Type: "modify"},
			Additions:        1,
		})
	}
	byMsg["m-1"] = many
	byMsg["m-55"] = []domain.FileChange{
		{WorktreeDiffFile: domain.WorktreeDiffFile{Key: "k-last", Path: "last.go", Type: "add"}, Additions: 7},
	}

	tx := &historyChangesFixture{history: history, byMessage: byMsg}
	trigger := domain.Message{ID: "trigger", Scope: scope, Sequence: 56, SourceKind: domain.SourceUser, Content: "继续"}
	job := run{turn: domain.Turn{Scope: scope, ContextThrough: 56}}
	input := contextpack.Input{Scope: scope, Pending: []domain.Message{trigger}, MaxBytes: 65536}

	if _, err := loadRunHistory(tx, job, "", &input); err != nil {
		t.Fatal(err)
	}
	if len(tx.batches) != 2 || tx.batches[0] != 50 || tx.batches[1] != 5 {
		t.Fatalf("expected 50+5 batching, got %v", tx.batches)
	}
	if len(input.MessageChanges["m-1"]) != maxHistoryChangedFiles {
		t.Fatalf("expected cap %d, got %d", maxHistoryChangedFiles, len(input.MessageChanges["m-1"]))
	}
	if len(input.MessageChanges["m-55"]) != 1 || input.MessageChanges["m-55"][0].Path != "last.go" || input.MessageChanges["m-55"][0].Additions != 7 {
		t.Fatalf("missing second-batch message changes: %+v", input.MessageChanges["m-55"])
	}
}
