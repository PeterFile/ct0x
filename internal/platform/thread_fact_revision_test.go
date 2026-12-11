package platform_test

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
)

func taskContextFacts(t *testing.T, f fixture, scope domain.Scope, task domain.ID) []domain.ContextFact {
	t.Helper()
	var facts []domain.ContextFact
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		var err error
		facts, err = r.ContextFacts(scope, task)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return facts
}

func TestTaskConstraintAppendsPersistEachFactOnce(t *testing.T) {
	f := newFixture(t)
	scope, task, _ := ordinaryChatWriteTask(t, f, libraryAPI(t, f))
	const count = 100
	sources := make(map[domain.ID]string, count)
	for i := range count {
		content := fmt.Sprintf("补充约束：核对第 %03d 项", i+1)
		input, err := f.s.AddWorkInput(f.ctx, scope, task.ID, domain.WorkInput{Content: content, Constraint: content}, key(content))
		if err != nil || input.TaskRevision != task.Revision+int64(i)+1 || input.Constraint != content || input.SourceMessageID == "" {
			t.Fatalf("append %d failed: %+v, %v", i+1, input, err)
		}
		sources[input.SourceMessageID] = content
	}
	reopenFixture(t, &f)
	taskFacts := taskContextFacts(t, f, scope, task.ID)
	if len(taskFacts) != count+1 {
		t.Fatalf("expected %d constraints and one goal, got %d facts", count, len(taskFacts))
	}
	for _, fact := range taskFacts {
		if fact.TaskID != task.ID || fact.TaskRevision != task.Revision+count || fact.Scope != scope || fact.SourceSequence == 0 {
			t.Fatalf("fact lost current task version or source: %+v", fact)
		}
		if fact.Kind == domain.FactGoal && fact.Content == task.Title {
			continue
		}
		if fact.Kind != domain.FactConstraint || sources[fact.SourceMessageID] != fact.Content {
			t.Fatalf("constraint lost its full content or original message: %+v", fact)
		}
		delete(sources, fact.SourceMessageID)
	}
	if len(sources) != 0 {
		t.Fatalf("lost %d constraint sources", len(sources))
	}
	project, err := f.s.Project(f.ctx, scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(project.RootPath, "workspace.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var rows int
	if err := db.QueryRow(`SELECT count(*) FROM context_facts WHERE project_id=? AND channel_id=? AND task_id=? AND kind='constraint'`,
		scope.ProjectID, scope.ChannelID, task.ID).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d successful appends; %d active constraints; %d persisted constraint rows", count, len(taskFacts)-1, rows)
	if rows != count {
		t.Errorf("persisted %d constraint rows for %d appends", rows, count)
	}
}
