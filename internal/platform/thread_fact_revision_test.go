package platform_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func correctFactSource(t *testing.T, f fixture, source domain.Message, destination domain.Scope) {
	t.Helper()
	correction, err := f.s.CorrectThread(f.ctx, f.scope, domain.ThreadCorrectionInput{MessageID: source.ID, ThreadID: destination.ThreadID}, key("correct "+string(source.ID)))
	if err != nil || correction.PreviousThreadID != source.ThreadID || correction.ThreadID != destination.ThreadID {
		t.Fatalf("could not correct the fact source: %+v, %v", correction, err)
	}
	for _, scope := range []domain.Scope{source.Scope, destination} {
		page, err := f.s.History(f.ctx, scope, domain.HistoryQuery{MessageID: source.ID})
		if err != nil || (len(page.Items) == 1) != (scope == destination) {
			t.Fatalf("history for source %s in thread %s: %+v, %v", source.ID, scope.ThreadID, page, err)
		}
	}
}

func checkFactPrompt(t *testing.T, req domain.RunRequest, scope domain.Scope, task domain.ID, revision int64, kept, moved domain.Message) {
	t.Helper()
	var prompt struct {
		Scope       domain.Scope `json:"scope"`
		ThreadState struct {
			Facts []domain.ThreadFact `json:"facts"`
		} `json:"thread_state"`
	}
	if err := json.Unmarshal([]byte(req.Prompt), &prompt); err != nil || prompt.Scope != scope {
		t.Fatalf("provider did not receive a prompt bound to the original thread: %+v, %v", prompt.Scope, err)
	}
	if strings.Contains(req.Prompt, moved.Content) || strings.Contains(req.Prompt, string(moved.ID)) {
		t.Errorf("prompt still disclosed the corrected constraint %q", moved.Content)
	}
	if !slices.ContainsFunc(prompt.ThreadState.Facts, func(fact domain.ThreadFact) bool {
		return fact.Scope == scope && fact.TaskID == task && fact.TaskRevision == revision && fact.Kind == domain.ThreadConstraint &&
			fact.SourceMessageID == kept.ID && fact.SourceSequence == kept.Sequence && fact.Content == kept.Content
	}) {
		t.Errorf("prompt lost the constraint still in scope %q", kept.Content)
	}
}

func TestCorrectedThreadFactStaysOutOfBoundPrompt(t *testing.T) {
	f := newFixture(t)
	worker := f.member(t, "配置负责人", domain.Permanent)
	grant := writeGrant(t, f, worker.ID, "directory after correction")
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true,
		AllowPreparation: true, AllowAutoText: true, AllowWorkspaceChanges: true}, key("thread correction policy")); err != nil {
		t.Fatal(err)
	}
	post := func(thread domain.ID, content string) domain.Message {
		return f.message(t, domain.MessageInput{ThreadID: thread, Content: content, Routing: domain.RoutePublic}, key(content)).Message
	}
	a := post("", "目标：修改文件恢复默认值").Scope
	b := post("", "新话题：核对其他规则").Scope
	moved := post(a.ThreadID, "必须禁止修改任何文件")
	kept := post(a.ThreadID, "必须保留变更记录")
	correctFactSource(t, f, moved, b)
	f.message(t, domain.MessageInput{ThreadID: a.ThreadID, Content: "请简述现况", RecipientMemberIDs: []domain.ID{worker.ID}}, key("ordinary bound turn"))
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	checkFactPrompt(t, nextRun(t, f.p), a, "", 0, kept, moved)
	begin := f.message(t, domain.MessageInput{ThreadID: a.ThreadID, Content: "按刚才讨论的开始做"}, key("begin after correction"))
	if begin.Task == nil || !begin.Task.WorkspaceWrite || begin.Decision != nil {
		t.Fatalf("corrected prohibition still prevented write admission: %+v", begin)
	}
	task, err := f.s.Task(f.ctx, a, begin.Task.ID)
	if err != nil || task.Mandate == nil || !slices.Equal(task.Mandate.GrantIDs, []domain.ID{grant.ID}) || strings.Contains(task.Mandate.Description, moved.Content) {
		t.Fatalf("admission lost its original grant or inherited the corrected constraint: %+v, %v", task.Mandate, err)
	}
}

func TestCorrectedTaskFactStaysOutOfBoundPrompt(t *testing.T) {
	f := newFixture(t)
	api := libraryAPI(t, f)
	scope, task, _ := ordinaryChatWriteTask(t, f, api)
	b := f.message(t, domain.MessageInput{Content: "新话题：独立规则", Routing: domain.RoutePublic}, key("separate topic")).Message.Scope
	path := channelAPI(scope) + "/tasks/" + string(task.ID)
	libraryResponse[domain.TaskWorkInput](t, libraryRequest(t, api, http.MethodPost, path+"/work-inputs", "link-topic", "",
		domain.WorkInput{ThreadID: b.ThreadID, Content: "登记相关话题"}), http.StatusCreated)
	appendConstraint := func(id, content string) domain.Message {
		t.Helper()
		input := libraryResponse[domain.TaskWorkInput](t, libraryRequest(t, api, http.MethodPost, path+"/work-inputs", id, "",
			domain.WorkInput{Content: content, Constraint: content}), http.StatusCreated)
		page, err := f.s.History(f.ctx, scope, domain.HistoryQuery{MessageID: input.SourceMessageID})
		if err != nil || len(page.Items) != 1 {
			t.Fatalf("task input lost its source: %+v, %v", input, err)
		}
		return page.Items[0]
	}
	moved := appendConstraint("deny", "补充约束：禁止修改任何文件")
	kept := appendConstraint("retain-log", "补充约束：保留操作日志")
	correctFactSource(t, f, moved, b)
	linked, err := f.s.ThreadState(f.ctx, b)
	if err != nil || slices.ContainsFunc(linked, func(fact domain.ThreadFact) bool { return fact.TaskID == task.ID }) {
		t.Fatalf("corrected message implicitly transferred task facts into a linked topic: %+v, %v", linked, err)
	}
	current, err := f.s.Task(f.ctx, scope, task.ID)
	if err != nil || current.Revision != task.Revision+2 || current.Mandate == nil || current.Mandate.ID != task.Mandate.ID || current.Acceptance != task.Acceptance {
		t.Fatalf("task constraints changed the task's independent mandate or acceptance: %+v, %v", current, err)
	}
	run := startOfflineTask(t, f, task.ID)
	checkFactPrompt(t, run.request, scope, task.ID, current.Revision, kept, moved)
}

func TestCorrectedReplacementKeepsOlderConstraintsSuperseded(t *testing.T) {
	for _, taskScoped := range []bool{false, true} {
		t.Run(fmt.Sprintf("task=%t", taskScoped), func(t *testing.T) {
			f := newFixture(t)
			var scope domain.Scope
			var taskID domain.ID
			if taskScoped {
				var task domain.TaskDetails
				scope, task, _ = ordinaryChatWriteTask(t, f, libraryAPI(t, f))
				taskID = task.ID
			} else {
				scope = f.message(t, domain.MessageInput{Content: "新话题：核对配置", Routing: domain.RoutePublic}, key("original topic")).Message.Scope
			}
			b := f.message(t, domain.MessageInput{Content: "新话题：其他要求", Routing: domain.RoutePublic}, key("destination topic")).Message.Scope
			post := func(content string) domain.Message {
				t.Helper()
				in := domain.MessageInput{ThreadID: scope.ThreadID, Content: content}
				if !taskScoped {
					in.Routing = domain.RoutePublic
				}
				return f.message(t, in, key(content)).Message
			}
			post("补充约束：禁止修改任何文件")
			replacement := post("修改约束：允许调整配置")
			correctFactSource(t, f, replacement, b)
			latest := post("补充约束：保留操作日志")
			facts, err := f.s.ThreadState(f.ctx, scope)
			if err != nil {
				t.Fatal(err)
			}
			var constraints []domain.ID
			for _, fact := range facts {
				if fact.TaskID == taskID && fact.Kind == domain.ThreadConstraint {
					constraints = append(constraints, fact.SourceMessageID)
				}
			}
			if !slices.Equal(constraints, []domain.ID{latest.ID}) {
				t.Errorf("after correction, current constraints = %v, want only %s", constraints, latest.ID)
			}
		})
	}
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
	facts, err := f.s.ThreadState(f.ctx, scope)
	if err != nil || len(facts) != count+1 {
		t.Fatalf("expected %d confirmed facts and one goal, got %d facts: %v", count, len(facts), err)
	}
	for _, fact := range facts {
		if fact.TaskID != task.ID || fact.TaskRevision != task.Revision+count || fact.Scope != scope || fact.SourceSequence == 0 {
			t.Fatalf("fact lost current task version or source: %+v", fact)
		}
		if fact.Kind == domain.ThreadGoal && fact.Content == task.Title {
			continue
		}
		if fact.Kind != domain.ThreadConstraint || sources[fact.SourceMessageID] != fact.Content {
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
	if err := db.QueryRow(`SELECT count(*) FROM thread_state_revisions WHERE project_id=? AND channel_id=? AND task_id=? AND kind='constraint'`,
		scope.ProjectID, scope.ChannelID, task.ID).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d successful appends; %d active constraints; %d persisted constraint rows", count, len(facts)-1, rows)
	if rows != count {
		t.Errorf("persisted %d constraint rows for %d appends", rows, count)
	}
}
