package platform_test

import (
	"slices"
	"testing"

	"agentworkspace/internal/domain"
)

func TestTaskConstraintReplacementKeepsOriginalSources(t *testing.T) {
	f := newFixture(t)
	scope, task, _ := ordinaryChatWriteTask(t, f, libraryAPI(t, f))
	add := func(text string, mode domain.WorkConstraintMode) domain.TaskWorkInput {
		t.Helper()
		input, err := f.s.AddWorkInput(f.ctx, scope, task.ID, domain.WorkInput{
			Content: text, Constraint: text, ConstraintMode: mode, DirectoryLimit: domain.WorkDirectoryUnchanged,
		}, key(text))
		if err != nil {
			t.Fatal(err)
		}
		return input
	}
	old := add("临时切换旧导出器", domain.AppendWorkConstraint)
	replaced := add("停用旧导出器，保留列顺序", domain.ReplaceWorkConstraint)
	added := add("兼容旧版 CSV", domain.AppendWorkConstraint)
	reopenFixture(t, &f)
	facts := taskContextFacts(t, f, scope, task.ID)
	if slices.ContainsFunc(facts, func(fact domain.ContextFact) bool { return fact.SourceMessageID == old.SourceMessageID }) {
		t.Fatalf("replaced source remains an active constraint: %+v", facts)
	}
	for _, input := range []domain.TaskWorkInput{replaced, added} {
		if !slices.ContainsFunc(facts, func(fact domain.ContextFact) bool {
			return fact.Kind == domain.FactConstraint && fact.TaskID == task.ID && fact.TaskRevision == added.TaskRevision &&
				fact.SourceMessageID == input.SourceMessageID && fact.Content == input.Constraint
		}) {
			t.Errorf("current constraint lost its source or revision: %+v", input)
		}
	}
	original, err := f.s.History(f.ctx, scope, domain.HistoryQuery{MessageID: old.SourceMessageID})
	if err != nil || len(original.Items) != 1 || original.Items[0].Content != old.Content {
		t.Fatalf("replaced requirement lost its historical message: %+v, %v", original, err)
	}
}
