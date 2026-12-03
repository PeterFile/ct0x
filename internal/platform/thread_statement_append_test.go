package platform_test

import (
	"cmp"
	"fmt"
	"slices"
	"testing"

	"agentworkspace/internal/domain"
)

func TestThreadConstraintAppendsPreserveRevisionsAndSources(t *testing.T) {
	f := newFixture(t)
	post := func(thread domain.ID, content string) domain.Message {
		t.Helper()
		in := domain.MessageInput{ThreadID: thread, Content: content, Routing: domain.RoutePublic}
		return f.message(t, in, key(content)).Message
	}
	scope := post("", "新话题：核对清单").Scope
	destination := post("", "新话题：其他要求").Scope
	goal := post(scope.ThreadID, "目标：核对配置")
	original := post(scope.ThreadID, "补充约束：保留原始配置")
	moved := post(scope.ThreadID, "补充约束：核对旧配置")
	correctFactSource(t, f, moved, destination)

	before, err := f.s.ThreadState(f.ctx, scope)
	if err != nil || len(before) != 2 || before[0].Revision != 2 || before[0].SourceMessageID != original.ID {
		t.Fatalf("after correcting source of revision 3, got %+v, %v", before, err)
	}

	const count = 8
	type outcome struct {
		message domain.Message
		err     error
	}
	start := make(chan struct{})
	results := make(chan outcome, count)
	for i := range count {
		go func() {
			<-start
			content := fmt.Sprintf("补充约束：核对第 %d 项", i+1)
			in := domain.MessageInput{ThreadID: scope.ThreadID, Content: content, Routing: domain.RoutePublic}
			result, err := f.s.SendMessage(f.ctx, f.scope, in, key(content))
			results <- outcome{result.Message, err}
		}()
	}
	close(start)
	appended := make([]domain.Message, 0, count)
	for range count {
		result := <-results
		if result.err != nil {
			t.Errorf("append failed: %v", result.err)
		}
		appended = append(appended, result.message)
	}
	if t.Failed() {
		return
	}
	slices.SortFunc(appended, func(a, b domain.Message) int { return cmp.Compare(a.Sequence, b.Sequence) })

	reopenFixture(t, &f)
	replay := post(scope.ThreadID, original.Content)
	if replay.ID != original.ID || replay.Sequence != original.Sequence {
		t.Fatalf("retry after reopening returned %+v, want original message %s at sequence %d", replay, original.ID, original.Sequence)
	}
	facts, err := f.s.ThreadState(f.ctx, scope)
	if err != nil || len(facts) != count+2 {
		t.Fatalf("got %d facts after %d concurrent appends, want %d: %v", len(facts), count, count+2, err)
	}
	checkFact := func(fact domain.ThreadFact, source domain.Message, revision int64, kind domain.ThreadFactKind) {
		t.Helper()
		if fact.Scope != scope || fact.TaskID != "" || fact.TaskRevision != 0 || fact.Revision != revision || fact.Kind != kind ||
			fact.SourceMessageID != source.ID || fact.SourceSequence != source.Sequence || fact.Content != source.Content ||
			!fact.ConfirmedAt.Equal(source.CreatedAt) {
			t.Errorf("got fact %+v, want %s revision %d with source %+v", fact, kind, revision, source)
		}
	}
	for i, source := range slices.Backward(appended) {
		checkFact(facts[count-1-i], source, int64(i)+4, domain.ThreadConstraint)
	}
	checkFact(facts[count], original, 2, domain.ThreadConstraint)
	checkFact(facts[count+1], goal, 1, domain.ThreadGoal)
}
