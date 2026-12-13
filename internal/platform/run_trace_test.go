package platform_test

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func traceURL(run taskRun) string {
	return "/api/v1/me/agent-runs/" + string(run.identity.TurnID) + "/trace"
}

func getTrace(t *testing.T, f collaborationFixture, run taskRun) domain.RunTrace {
	t.Helper()
	w := f.request(http.MethodGet, traceURL(run), "", "", "")
	for _, private := range []string{"内部样本", "claim_token", "session_id", "process", "wakeup_id", "delivery_id", "receipt", "reason", "question_json", "answer_text", "report_text", "grant_id"} {
		if strings.Contains(w.Body.String(), private) {
			t.Fatalf("追踪返回了私有字段或正文 %q", private)
		}
	}
	got := response[domain.RunTrace](t, w, http.StatusOK)
	if got.RunID != run.identity.TurnID || got.Scope != run.identity.Scope || got.TaskID != run.identity.TaskID || got.Partial {
		t.Fatalf("追踪来源不符 %+v", got)
	}
	for i, entry := range got.Runs {
		if entry.ID == "" || entry.MemberName == "" || entry.MessageID == "" || entry.CreatedAt.IsZero() || (i > 0 && entry.CreatedAt.Before(got.Runs[i-1].CreatedAt)) {
			t.Fatalf("追踪顺序或来源不完整 %+v", entry)
		}
	}
	return got
}

func TestRunTraceDelegationAndReturn(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	other := f.member(t, "交叉复核", domain.Permanent)
	delegate := func(member domain.Member) domain.WorkDelegation {
		args := fmt.Sprintf(`{"delegate_member_id":%q,"question":"核查内部样本"}`, member.ID)
		issue := func() domain.WorkDelegation {
			return response[domain.WorkDelegation](t, f.request("POST", f.path()+"/delegations", args, string(member.ID), ""), http.StatusCreated)
		}
		d := issue()
		if issue().ID != d.ID {
			t.Fatal("重复委派产生了新记录")
		}
		return d
	}
	first := delegate(f.child)
	a := f.next(t)
	second := delegate(other)
	close(owner.release)
	b := f.next(t)
	trace := getTrace(t, f, b)
	if len(trace.Runs) != 3 || len(trace.Links) != 2 || trace.Runs[1].FinishedAt != nil || trace.Runs[2].FinishedAt != nil {
		t.Fatalf("两个并行成员没有各自的运行记录 %+v", trace)
	}
	handback := func(run taskRun, job domain.WorkDelegation) domain.WorkReport {
		args := fmt.Sprintf(`{"idempotency_key":"done","task_id":%q,"delegation_id":%q,"report":"内部样本比对结果"}`, f.task.ID, job.ID)
		report := toolResponse[domain.WorkReport](t, f.tool(run, domain.MemberMCPPath, "handback_work", args))
		close(run.release)
		waitFor(t, func() bool {
			record, err := f.s.AgentRun(f.ctx, run.identity.TurnID)
			return err == nil && record.State == domain.RunSucceeded
		})
		return report
	}
	r1 := handback(a, first)
	chat := teamChat(t, f, "无关的频道提问")
	close(chat.release)
	r2 := handback(b, second)
	resumed := f.next(t)
	close(resumed.release)
	waitFor(t, func() bool {
		record, err := f.s.AgentRun(f.ctx, resumed.identity.TurnID)
		return err == nil && record.State == domain.RunSucceeded
	})
	trace = getTrace(t, f, owner)
	if len(trace.Runs) != 4 || len(trace.Links) != 5 {
		t.Fatalf("交回没有连接到同一汇总轮或混入无关对话 %+v", trace)
	}
	for _, entry := range trace.Runs {
		if entry.ID == chat.identity.TurnID || entry.TaskID != f.task.ID || entry.FinishedAt == nil || entry.AcceptedAt == nil {
			t.Fatalf("任务追踪混入无关内容或缺少时间 %+v", entry)
		}
	}
	want := map[domain.ID]struct {
		kind     domain.TraceLinkKind
		from, to domain.ID
	}{
		first.ID:                {domain.TraceDelegation, owner.identity.TurnID, a.identity.TurnID},
		second.ID:               {domain.TraceDelegation, owner.identity.TurnID, b.identity.TurnID},
		r1.ID:                   {domain.TraceReport, a.identity.TurnID, resumed.identity.TurnID},
		r2.ID:                   {domain.TraceReport, b.identity.TurnID, resumed.identity.TurnID},
		trace.Runs[3].MessageID: {domain.TraceResume, owner.identity.TurnID, resumed.identity.TurnID},
	}
	for _, link := range trace.Links {
		entry, ok := want[link.SourceID]
		if !ok || link.Kind != entry.kind || link.FromRunID != entry.from || link.ToRunID != entry.to ||
			link.FinishedAt == nil || link.FinishedAt.Before(link.CreatedAt) {
			t.Fatalf("交回或委派身份与时间不符 %+v", link)
		}
		delete(want, link.SourceID)
	}
	f.server = reopenDecisionREST(t, f.fixture)
	if restored := getTrace(t, f, owner); !reflect.DeepEqual(trace, restored) {
		t.Fatalf("重启改变追踪 %+v", restored)
	}
}

func TestRunTraceQuestionResume(t *testing.T) {
	f, author, peer := sharedGapRuns(t)
	question := reportSharedGap(t, f, author, "内部样本", "trace-question")
	open := getTrace(t, f, peer)
	if len(open.Runs) != 2 || len(open.Links) != 1 || open.Links[0].Kind != domain.TraceQuestion ||
		open.Links[0].State != "open" || open.Links[0].FinishedAt != nil || open.Links[0].ToRunID != "" {
		t.Fatalf("尚未回答的等待状态错误 %+v", open)
	}
	close(author.release)
	close(peer.release)
	answer := func() domain.Decision {
		path := "/api/v1/me/decisions/" + string(question.ID) + "/answer"
		args := fmt.Sprintf(`{"version":%d,"text":"内部样本只看工作日"}`, question.Version)
		return response[domain.Decision](t, f.request("POST", path, args, "trace-answer", ""), http.StatusOK)
	}
	receipt := answer()
	if answer().AnswerID != receipt.AnswerID {
		t.Fatal("重复回答产生了新回执")
	}
	next := f.next(t)
	close(next.release)
	for _, run := range []taskRun{next, author, peer} {
		got := getTrace(t, f, run)
		if len(got.Runs) != 3 || len(got.Links) != 1 {
			t.Fatalf("问题和续办轮次关联不完整 %+v", got)
		}
		link := got.Links[0]
		if link.SourceID != question.ID || link.FromRunID != author.identity.TurnID || link.ToRunID != next.identity.TurnID ||
			link.State != "answered" || link.FinishedAt == nil || !link.FinishedAt.Equal(*receipt.AnsweredAt) || !link.CreatedAt.Equal(question.CreatedAt) {
			t.Fatalf("续办缺少真实答复依据 %+v", link)
		}
	}
	waitFor(t, func() bool {
		run, err := f.s.AgentRun(f.ctx, next.identity.TurnID)
		return err == nil && run.State == domain.RunSucceeded
	})
	archived := true
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Archived: &archived}, key("archive-trace")); err != nil {
		t.Fatal(err)
	}
	response[any](t, f.request(http.MethodGet, traceURL(author), "", "", ""), http.StatusNotFound)
}

func TestRunTraceRevokedAccess(t *testing.T) {
	f := collaborationSetup(t, true)
	run := f.next(t)
	close(run.release)
	waitFor(t, func() bool {
		record, err := f.s.AgentRun(f.ctx, run.identity.TurnID)
		return err == nil && record.State == domain.RunSucceeded
	})
	if trace := getTrace(t, f, run); len(trace.Runs) == 0 {
		t.Fatal("授权有效时运行不可见")
	}
	response[any](t, f.request(http.MethodGet, traceURL(run)+"?channel_id=foreign", "", "", ""), http.StatusBadRequest)
	response[any](t, f.request(http.MethodGet, "/api/v1/me/agent-runs/missing/trace", "", "", ""), http.StatusNotFound)
	grants, err := f.s.Grants(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(grants.Items) != 1 {
		t.Fatalf("授权数量 %d, %v", len(grants.Items), err)
	}
	if _, err := f.s.RevokeGrant(f.ctx, f.scope, grants.Items[0].ID, key("revoke-trace")); err != nil {
		t.Fatal(err)
	}
	response[any](t, f.request(http.MethodGet, traceURL(run), "", "", ""), http.StatusNotFound)
}

func TestRunTraceDiscussion(t *testing.T) {
	f := newFixture(t)
	first := f.member(t, "北辰", domain.Permanent)
	second := f.member(t, "白鹭", domain.Permanent)
	setChatDefault(t, f, first.ID, "default")
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	api := collaborationFixture{fixture: f, server: libraryAPI(t, f)}
	user := f.message(t, domain.MessageInput{Content: "让白鹭自己介绍一下"}, key("original"))
	author := takeBudgetedDiscussionRuns(t, ready, f.scope, first)[first.ID]
	post := mustBudgetedDiscussionPost(t, f, author, "invite", "请你本人回答", second.ID)
	author.finish <- ""
	peer := takeBudgetedDiscussionRuns(t, ready, f.scope, second)[second.ID]
	peer.finish <- "内部样本"
	awaitBudgetedDiscussionLedger(t, f, post.Message, 1)
	f.message(t, domain.MessageInput{Content: "另一个问题"}, key("unrelated"))
	unrelated := takeBudgetedDiscussionRuns(t, ready, f.scope, first)[first.ID]
	unrelated.finish <- ""
	trace := getTrace(t, api, taskRun{identity: peer.id})
	if len(trace.Runs) != 2 || len(trace.Links) != 1 || trace.Runs[0].RootMessageID != user.Message.ID || trace.Runs[1].RootMessageID != user.Message.ID {
		t.Fatalf("讨论跨越根消息 %+v", trace)
	}
	link := trace.Links[0]
	if link.Kind != domain.TraceDiscussion || link.SourceID != post.Message.ID || link.FromRunID != author.id.TurnID || link.ToRunID != peer.id.TurnID {
		t.Fatalf("讨论接力来源错误 %+v", link)
	}
	isolated := getTrace(t, api, taskRun{identity: unrelated.id})
	if len(isolated.Runs) != 1 || len(isolated.Links) != 0 {
		t.Fatal("同一频道的独立提问出现他人的接力")
	}
}
