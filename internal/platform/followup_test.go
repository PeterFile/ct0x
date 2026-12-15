package platform_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

type completedExample struct {
	fixture
	owner    domain.Member
	original domain.Message
	reply    domain.ID
	task     domain.TaskDetails
}

func completedWork(t *testing.T, manual bool) completedExample {
	t.Helper()
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), t.TempDir())
	owner := f.member(t, "导出负责人", domain.Permanent)
	authorizeRoutePolicy(t, f)
	d := requestProjectWork(t, f, "first", true)
	index := 0
	if _, err := f.s.AnswerDecision(f.ctx, d.ID, domain.AnswerInput{Version: d.Version, OptionIndex: &index}, key("first approval")); err != nil {
		t.Fatal(err)
	}
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 1 {
		t.Fatalf("original work not created: %+v %v", tasks, err)
	}
	task, err := f.s.Task(f.ctx, f.scope, tasks.Items[0].ID)
	if err != nil || task.Mandate == nil || task.Assignment == nil || len(task.Mandate.GrantIDs) != 1 {
		t.Fatalf("original work not assigned: %+v %v", task, err)
	}
	var started domain.ID
	if manual {
		a, err := f.s.StartAttempt(f.ctx, f.scope, task.ID, domain.AttemptInput{}, key("manual"))
		if err != nil {
			t.Fatal(err)
		}
		started = a.ID
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	var run domain.AgentRun
	waitFor(t, func() bool {
		page, err := f.s.AgentRuns(f.ctx, f.scope, owner.ID, domain.PageQuery{})
		if err != nil {
			return false
		}
		for _, item := range page.Items {
			if item.TaskID == task.ID && item.State == domain.RunSucceeded && item.Attempt != nil && (started == "" || item.Attempt.ID == started) && item.ReplyMessageID != "" {
				run = item
				return true
			}
		}
		return false
	})
	reopenFixture(t, &f)
	closed, err := f.s.Task(f.ctx, f.scope, task.ID)
	if err != nil || closed.Status != domain.TaskCompleted || closed.CompletedAttemptID != run.Attempt.ID || closed.Assignment != nil {
		t.Fatalf("未保留负责人实际完成记录 %v", err)
	}
	history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: d.SourceMessageID})
	if err != nil || len(history.Items) != 1 {
		t.Fatalf("missing original request: %v", err)
	}
	return completedExample{fixture: f, owner: owner, original: history.Items[0], reply: run.ReplyMessageID, task: task}
}

func TestCompletedWorkFollowup(t *testing.T) {
	for _, via := range []string{"reply", "task", "original", "manual"} {
		t.Run(via, func(t *testing.T) {
			f := completedWork(t, via == "manual")
			completed, err := f.s.Task(f.ctx, f.scope, f.task.ID)
			if err != nil {
				t.Fatal(err)
			}
			setChatDefault(t, f.fixture, f.owner.ID, "set default")
			in := domain.MessageInput{Content: "继续修改导出字段，给日期列加上时区"}
			switch via {
			case "reply", "manual":
				in.ReplyToMessageID = f.reply
				in.Content = "请继续修改 preview 的导出字段"
			case "task":
				in.TaskID = f.task.ID
			case "original":
				in.ReplyToMessageID = f.original.ID
			}
			api := routeFixtureAPI(f.fixture, libraryAPI(t, f.fixture), consoleProjectRootRoute(routeproposal.WorkspaceWrite))
			request := readSettledInvestigationChat(t, f.fixture, api, f.scope, "more", in)
			if request.Decision == nil || request.Decision.Kind != domain.AuthorizationDecision || request.Decision.SourceMessageID != request.Message.ID || request.Decision.TaskID != "" || request.Task != nil || len(request.Deliveries) != 0 {
				t.Fatalf("fresh request expected, got route=%+v task=%v decision=%v deliveries=%d", request.Message.Route, request.Task != nil, request.Decision != nil, len(request.Deliveries))
			}
			again := readSettledInvestigationChat(t, f.fixture, api, f.scope, "more", in)
			if again.Message.ID != request.Message.ID || again.Decision == nil || again.Decision.ID != request.Decision.ID {
				t.Fatal("fresh work or question on replay")
			}
			d := request.Decision
			choice := slices.IndexFunc(d.Question.Options, func(option domain.DecisionOption) bool {
				return option.Effect == "authorize_project" && option.MemberID == f.owner.ID
			})
			if choice < 0 {
				t.Fatalf("new project approval missing: %+v", d.Question.Options)
			}
			path := "/api/v1/me/decisions/" + string(d.ID) + "/answer"
			approve := domain.AnswerInput{Version: d.Version, OptionIndex: &choice}
			answer := libraryResponse[domain.Decision](t, libraryRequest(t, api, "POST", path, "approve", "", approve), http.StatusOK)
			replay := libraryResponse[domain.Decision](t, libraryRequest(t, api, "POST", path, "approve-again", "", approve), http.StatusOK)
			if replay.AnswerID != answer.AnswerID {
				t.Fatal("duplicate approval")
			}
			tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(tasks.Items) != 2 {
				t.Fatalf("tasks=%d, err=%v", len(tasks.Items), err)
			}
			for _, item := range tasks.Items {
				detail, err := f.s.Task(f.ctx, f.scope, item.ID)
				if err != nil {
					t.Fatal(err)
				}
				if item.ID == f.task.ID {
					if detail.Status != domain.TaskCompleted || detail.Assignment != nil {
						t.Fatal("old task reopened")
					}
					inputs, err := f.s.WorkInputs(f.ctx, f.scope, item.ID, domain.PageQuery{})
					if err != nil || len(inputs.Items) != 0 || detail.CompletedAttemptID != completed.CompletedAttemptID {
						t.Fatalf("引用旧任务时改变了完成记录或追加了输入，输入数 %d，错误 %v", len(inputs.Items), err)
					}
					continue
				}
				if detail.Mandate == nil || detail.Assignment == nil || detail.Mandate.ID == f.task.Mandate.ID || detail.Assignment.ID == f.task.Assignment.ID || detail.Mandate.OriginMessageID != answer.AnswerMessageID || item.Title != in.Content || !strings.Contains(item.Description, in.Content) || !strings.Contains(item.Description, f.original.Content) {
					t.Fatalf("wrong context or authority: %+v", detail)
				}
				if err := f.db.View(f.ctx, func(r domain.Reader) error {
					src, err := r.TaskTextOrigin(f.scope, item.ID)
					if err == nil && (src.MessageID != request.Message.ID || src.PriorRequestID != f.original.ID || src.ObjectiveMessageID != "") {
						t.Fatalf("wrong source: %+v", src)
					}
					return err
				}); err != nil {
					t.Fatal(err)
				}
			}
			oldRun := nextRun(t, f.p)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			run := nextRun(t, f.p)
			if run.SessionID == oldRun.SessionID || !strings.Contains(run.Prompt, in.Content) || !strings.Contains(run.Prompt, f.original.Content) {
				t.Fatalf("wrong prompt: new session=%t change=%t context=%t", run.SessionID != oldRun.SessionID, strings.Contains(run.Prompt, in.Content), strings.Contains(run.Prompt, f.original.Content))
			}
		})
	}
}

func TestCompletedWorkDiscussion(t *testing.T) {
	f := completedWork(t, false)
	teammate := f.member(t, "同事", domain.Permanent)
	setChatDefault(t, f.fixture, teammate.ID, "discuss")
	for _, item := range []struct {
		text    string
		mention bool
	}{
		{"请问进展怎么样了？", false},
		{"先讨论怎么继续修改这份表", false},
		{"如果继续修改，能解决什么问题？", false},
		{"@同事 Review 一下刚才的修改", true},
		{"“继续修改导出字段”只是个示例", false},
		{"不要继续修改导出字段", false},
		{"继续看看", false},
	} {
		in := domain.MessageInput{ReplyToMessageID: f.reply, Content: item.text}
		member := f.owner.ID
		if item.mention {
			member = teammate.ID
			in.RecipientMemberIDs = []domain.ID{member}
		}
		msg := f.routedMessage(t, in, key("discuss "+item.text), consoleProjectRootRoute(routeproposal.WorkspaceWrite))
		if msg.Decision != nil || msg.Task != nil || len(msg.Deliveries) != 1 || msg.Deliveries[0].RecipientMemberID != member {
			t.Fatalf("expected discussion for %q: %+v", item.text, msg.Message.Route)
		}
	}
	closed, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(closed.Items) != 1 || closed.Items[0].Status != domain.TaskCompleted {
		t.Fatalf("discussion changed the task: %+v, %v", closed, err)
	}
}

func TestCompletedWorkReviewDoesNotAuthorizeChange(t *testing.T) {
	f := completedWork(t, false)
	teammate := f.member(t, "同事", domain.Permanent)
	api := libraryAPI(t, f.fixture)
	msg := f.routedMessage(t, domain.MessageInput{
		Content: "@同事 请 Review 一下刚才的修改", ReplyToMessageID: f.reply, RecipientMemberIDs: []domain.ID{teammate.ID},
	}, key("review"), consoleProjectRootRoute(routeproposal.WorkspaceWrite))
	run := startOfflineTask(t, f.fixture, "")
	if run.identity.MemberID != teammate.ID {
		t.Fatal("wrong reviewer")
	}
	_, err := policyMCP[domain.MessageResult](t, api, run.request.MCPToken, domain.ToolCreateTask, domain.ToolCreateTaskInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "review-write"}, SourceMessageID: msg.Message.ID,
		Title: "修改字段", WorkspaceNeed: domain.WorkspaceWrite,
	})
	if !errors.Is(err, domain.Forbidden) {
		t.Fatalf("review triggered change request: %v", err)
	}
}

func TestCompletedWorkDirectoryIsolation(t *testing.T) {
	f := completedWork(t, false)
	another := grantDirectoryForRoute(t, f.fixture, f.owner.ID, t.TempDir(), "secondary")
	spec := fixtureDirectoryRoute(routeproposal.NewWork, routeproposal.WorkspaceWrite, another)
	in := domain.MessageInput{Content: "请继续修改另一个目录里的导出器", ReplyToMessageID: f.reply}
	api := routeFixtureAPI(f.fixture, libraryAPI(t, f.fixture), spec)
	msg := readSettledInvestigationChat(t, f.fixture, api, f.scope, "changed-root", in)
	if msg.Task != nil || msg.Decision == nil || len(msg.Deliveries) != 0 {
		t.Fatalf("new directory bypassed approval: %+v", msg.Message.Route)
	}
	d := msg.Decision
	index := grantDecisionChoice(t, d, another)
	for _, option := range d.Question.Options {
		if option.GrantID != "" && option.GrantID != another.ID {
			t.Fatal("old authority offered for a new directory")
		}
	}
	if _, err := f.s.RevokeGrant(f.ctx, f.scope, another.ID, key("revoke")); err != nil {
		t.Fatal(err)
	}
	res := libraryRequest(t, api, "POST", "/api/v1/me/decisions/"+string(d.ID)+"/answer", "late", "", domain.AnswerInput{Version: d.Version, OptionIndex: &index})
	if res.Code != http.StatusPreconditionFailed {
		t.Fatalf("revoked grant accepted: %d", res.Code)
	}
	foreign := sliceChannel(t, f.fixture, true)
	if _, err := f.s.SendMessage(f.ctx, foreign.scope, in, key("foreign")); !errors.Is(err, domain.NotFound) {
		t.Fatalf("cross-project quote: %v", err)
	}
}

func TestCompletedWorkFreshOwnerAndTextOnly(t *testing.T) {
	f := completedWork(t, false)
	other := f.member(t, "接话人", domain.Permanent)
	setChatDefault(t, f.fixture, other.ID, "new default")
	if _, err := f.s.LeaveMember(f.ctx, f.scope, f.owner.ID, key("left")); err != nil {
		t.Fatal(err)
	}
	grantDirectoryForRoute(t, f.fixture, other.ID, t.TempDir(), "unrelated")
	in := domain.MessageInput{Content: "把导出说明改为一段文字", ReplyToMessageID: f.reply}
	api := routeFixtureAPI(f.fixture, libraryAPI(t, f.fixture), fixtureRouteSpec{Intent: routeproposal.NewWork})
	msg := readSettledInvestigationChat(t, f.fixture, api, f.scope, "old-owner", in)
	if msg.Message.Route.Status != domain.MessageRouteUnavailable || msg.Decision != nil || msg.Task != nil {
		t.Fatalf("unavailable owner silently replaced: %+v", msg.Message.Route)
	}
	in.RecipientMemberIDs = []domain.ID{other.ID}
	text := readSettledInvestigationChat(t, f.fixture, api, f.scope, "next-owner", in)
	if text.Task == nil || text.Task.WorkspaceWrite || text.Task.AssigneeMemberID != other.ID {
		t.Fatalf("text work inherited writing or failed: %+v %+v", text.Message.Route, text.Decision)
	}
	detail, err := f.s.Task(f.ctx, f.scope, text.Task.ID)
	if err != nil || detail.Mandate == nil || len(detail.Mandate.GrantIDs) != 0 || detail.Mandate.OriginMessageID != text.Message.ID {
		t.Fatalf("unexpected text mandate: %+v %v", detail.Mandate, err)
	}
}

type changedRequestStore struct {
	domain.Store
	id        domain.ID
	withdrawn bool
}

type changedRequestTx struct {
	domain.Transaction
	store changedRequestStore
}

func (db changedRequestStore) Update(ctx context.Context, fn func(domain.Transaction) error) error {
	return db.Store.Update(ctx, func(tx domain.Transaction) error { return fn(changedRequestTx{Transaction: tx, store: db}) })
}

func (tx changedRequestTx) Message(scope domain.Scope, id domain.ID) (domain.Message, error) {
	m, err := tx.Transaction.Message(scope, id)
	if err == nil && id == tx.store.id {
		if tx.store.withdrawn {
			return domain.Message{}, domain.NotFound
		}
		m.Content = "请改写其他目录里的文件"
	}
	return m, err
}

func TestCompletedWorkStaleSource(t *testing.T) {
	f := completedWork(t, false)
	in := domain.MessageInput{ReplyToMessageID: f.reply, Content: "请继续修改导出说明"}
	api := routeFixtureAPI(f.fixture, libraryAPI(t, f.fixture), consoleProjectRootRoute(routeproposal.WorkspaceWrite))
	request := readSettledInvestigationChat(t, f.fixture, api, f.scope, "pending", in)
	d := request.Decision
	if d == nil || d.Kind != domain.AuthorizationDecision {
		t.Fatalf("fresh approval missing: %+v", request.Message.Route)
	}
	for _, withdrawn := range []bool{false, true} {
		service, err := platform.New(f.serviceConfig, changedRequestStore{Store: f.db, id: f.original.ID, withdrawn: withdrawn}, f.executor)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = service.ReprobeProviders(f.ctx); err != nil {
			t.Fatal(err)
		}
		index := 0
		_, err = service.AnswerDecision(f.ctx, d.ID, domain.AnswerInput{Version: d.Version, OptionIndex: &index}, key("changed request"))
		if !errors.Is(err, domain.PreconditionFailed) {
			t.Fatalf("changed or withdrawn source accepted: %v", err)
		}
		if err = service.Close(); err != nil {
			t.Fatal(err)
		}
	}
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 1 {
		t.Fatalf("stale approval changed work: %+v, %v", tasks, err)
	}
}

func TestCompletedWorkAmbiguousReferences(t *testing.T) {
	f := completedWork(t, false)
	another := f.member(t, "同事", domain.Permanent)
	api := routeFixtureAPI(f.fixture, libraryAPI(t, f.fixture), consoleProjectRootRoute(routeproposal.WorkspaceWrite))
	for _, in := range []domain.MessageInput{
		{Content: "继续看看", ReplyToMessageID: f.original.ID},
		{Content: "改完了吗？", ReplyToMessageID: f.original.ID},
		{Content: "上次说，继续修改日期列", ReplyToMessageID: f.original.ID},
		{Content: "请先讨论下要怎么调整", TaskID: f.task.ID},
	} {
		reply := f.routedMessage(t, in, key(in.Content), consoleProjectRootRoute(routeproposal.WorkspaceWrite))
		if reply.Task != nil || reply.Decision != nil {
			t.Fatalf("ambiguous request dispatched: %+v", reply.Message.Route)
		}
	}
	in := domain.MessageInput{Content: "继续修改导出字段", ReplyToMessageID: f.reply, RecipientMemberIDs: []domain.ID{f.owner.ID, another.ID}}
	ambiguous := readSettledInvestigationChat(t, f.fixture, api, f.scope, "ambiguous", in)
	if ambiguous.Task != nil || ambiguous.Decision == nil || ambiguous.Decision.Kind != domain.ClarificationDecision {
		t.Fatalf("ambiguous recipient silently selected: %+v", ambiguous.Message.Route)
	}
	conflict, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "不相关的工作"}, key("other task"))
	if err != nil {
		t.Fatal(err)
	}
	in.RecipientMemberIDs = nil
	in.TaskID = conflict.ID
	other := readSettledInvestigationChat(t, f.fixture, api, f.scope, "mixed", in)
	if other.Task != nil || other.Decision != nil || other.Message.Route.Status != domain.MessageRouteUnavailable {
		t.Fatalf("conflicting references dispatched: %+v", other.Message.Route)
	}
}
