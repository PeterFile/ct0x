package platform

import (
	"encoding/json"
	"testing"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

type streamSummaryReader struct {
	domain.Reader
	message domain.Message
}

func (r streamSummaryReader) Message(domain.Scope, domain.ID) (domain.Message, error) {
	return r.message, nil
}

func TestChatSummaryBoundToSubarea(t *testing.T) {
	scope := domain.Scope{ProjectID: "p", ChannelID: "c"}
	old := domain.Message{Scope: scope, ID: "old", Sequence: 1, SubareaID: "csv", SourceKind: domain.SourceUser, Content: "仅供本区的原话"}
	summary, err := contextpack.Summarize(scope, nil, []domain.Message{old})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(summary)
	if err != nil {
		t.Fatal(err)
	}
	session := domain.Session{Scope: scope, CompactionSummaryJSON: string(raw), CompactedThroughSequence: 1, CompactedThroughMessageID: "old"}
	for _, area := range []domain.ID{"", "other", "csv"} {
		input := contextpack.Input{Scope: scope, SubareaID: area}
		if err := loadSessionSummary(streamSummaryReader{message: old}, session, "", &input); err != nil {
			t.Fatal(err)
		}
		if (input.Summary != nil) != (area == old.SubareaID) {
			t.Fatalf("area %q received wrong summary", area)
		}
	}
}

type subareaResultReader struct {
	domain.Reader
	result domain.Message
	latest domain.Message
}

func (r subareaResultReader) TaskView(scope domain.Scope, id domain.ID) (domain.TaskDetails, error) {
	return domain.TaskDetails{Task: domain.Task{ID: id, Status: domain.TaskCompleted, CompletedAttemptID: "done", TaskInput: domain.TaskInput{Title: "修复导出", AssigneeMemberID: "owner"}}}, nil
}

func (r subareaResultReader) Attempt(project, id domain.ID) (domain.Attempt, error) {
	return domain.Attempt{ID: id, ProjectID: project, ChannelID: r.result.ChannelID, TaskID: r.result.SubareaID, TurnID: "run"}, nil
}

func (r subareaResultReader) Turn(id domain.ID) (domain.Turn, error) {
	return domain.Turn{ID: id, Scope: r.result.Scope, TaskID: r.result.SubareaID, State: domain.RunSucceeded, ReplyMessageID: r.result.ID}, nil
}

func (r subareaResultReader) Message(scope domain.Scope, id domain.ID) (domain.Message, error) {
	if id == r.result.ID && scope == r.result.Scope {
		return r.result, nil
	}
	return domain.Message{}, domain.NotFound
}

func (r subareaResultReader) History(scope domain.Scope, q domain.HistoryQuery) (domain.Page[domain.Message], error) {
	if q.SubareaID == nil || *q.SubareaID != r.latest.SubareaID {
		return domain.Page[domain.Message]{}, domain.Invalid
	}
	return domain.Page[domain.Message]{Items: []domain.Message{r.latest}}, nil
}

func (r subareaResultReader) Changes(domain.Scope, domain.ChangesQuery) (domain.Page[domain.RunChanges], error) {
	return domain.Page[domain.RunChanges]{}, nil
}

func TestSubareaQuestionRetainsPreviousResultBeyondRecentHistory(t *testing.T) {
	scope := domain.Scope{ProjectID: "p", ChannelID: "c"}
	result := domain.Message{ID: "old", Scope: scope, Sequence: 1, SubareaID: "a", SourceKind: domain.SourceMember, Content: "导出支持空表头"}
	latest := domain.Message{ID: "latest", Scope: scope, Sequence: 25, SubareaID: "a", SourceKind: domain.SourceUser, Content: "之前支持哪些场景？"}
	r := subareaResultReader{result: result, latest: latest}
	card, err := subareaCard(r, scope, "a")
	if err != nil {
		t.Fatal(err)
	}
	in := contextpack.Input{Scope: scope, SubareaID: "a", RecentChat: true, TaskBoard: []contextpack.TaskCard{card}, Pending: []domain.Message{latest}, Responsibility: "负责人", MaxBytes: 4096}
	job := run{turn: domain.Turn{Scope: scope, ContextThrough: latest.Sequence}}
	if _, err := loadRunHistory(r, job, "", &in); err != nil {
		t.Fatal(err)
	}
	raw, err := contextpack.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	var packet struct {
		History []domain.Message
		Pending []domain.Message
	}
	if err := json.Unmarshal(raw, &packet); err != nil {
		t.Fatal(err)
	}
	if len(packet.History) != 1 || packet.History[0].Content != result.Content || len(packet.Pending) != 1 || packet.Pending[0].Content != latest.Content {
		t.Fatal("追问缺少原结果或当前问题")
	}
}

func TestSubareaResultChecksAttemptSource(t *testing.T) {
	scope := domain.Scope{ProjectID: "p", ChannelID: "c"}
	for _, other := range []domain.Message{
		{Scope: scope, SubareaID: "different"},
		{Scope: domain.Scope{ProjectID: scope.ProjectID, ChannelID: "other"}, SubareaID: "a"},
	} {
		if _, err := subareaCard(subareaResultReader{result: other}, scope, "a"); err != domain.PreconditionFailed {
			t.Fatalf("未拒绝来自其他位置的完成记录 %v", err)
		}
	}
}
