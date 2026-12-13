package platform_test

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

func nativeInput(t *testing.T, f collaborationFixture, run taskRun) domain.NativeQuestion {
	t.Helper()
	if run.request.OpenQuestion == nil {
		t.Fatal("已授权成员未获提问入口")
	}
	q := domain.NativeQuestion{Text: sharedGapQuestion, Key: "private-provider-call"}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		session, err := r.Session(run.identity.Scope, run.identity.SessionID)
		q.NativeSessionID = session.NativeSessionID
		return err
	}); err != nil || q.NativeSessionID == "" {
		t.Fatalf("缺少原生会话 %v", err)
	}
	return q
}

func nativePrompt(t *testing.T, f collaborationFixture, run taskRun, q domain.NativeQuestion) (domain.NativePrompt, domain.Decision) {
	t.Helper()
	prompt, err := run.request.OpenQuestion(t.Context(), q)
	if err != nil {
		t.Fatalf("原轮提问失败 %v", err)
	}
	pending := sharedGapInbox(t, f)
	for _, d := range pending {
		if d.AuthorTurnID != run.identity.TurnID || d.Question.Action != domain.NativeReply {
			continue
		}
		if d.Kind != domain.GeneralDecision || d.Scope != run.identity.Scope || d.AuthorMemberID != run.identity.MemberID || d.OwnerMemberID != run.identity.MemberID || d.TaskID != run.identity.TaskID {
			t.Fatal("原轮绑定不符")
		}
		body, _ := json.Marshal(d)
		for _, internal := range []string{q.Key, q.NativeSessionID, run.request.ClaimToken} {
			if strings.Contains(string(body), internal) {
				t.Fatal("向用户暴露内部标识")
			}
		}
		return prompt, d
	}
	t.Fatal("待答问题未送入收件箱")
	return domain.NativePrompt{}, domain.Decision{}
}

func awaitNative(t *testing.T, p domain.NativePrompt) {
	t.Helper()
	select {
	case <-p.Ready:
	case <-time.After(4 * time.Second):
		t.Fatal("等待答案或撤回超时")
	}
}

func noNativeWake(t *testing.T, f collaborationFixture, answer domain.Decision) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+f.databasePath+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	err = db.QueryRow(`SELECT COUNT(*) FROM deliveries WHERE message_id=?`, answer.AnswerMessageID).Scan(&n)
	if err != nil || n != 0 {
		t.Fatalf("原轮答复产生额外投递 %d, %v", n, err)
	}
}

func TestNativeQuestionAnswersOriginalTaskOnce(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	q := nativeInput(t, f, owner)
	if err := json.Unmarshal([]byte(exportQuestions), &q.Items); err != nil {
		t.Fatal(err)
	}
	p, d := nativePrompt(t, f, owner, q)
	defer p.Close()
	if _, err := owner.request.OpenQuestion(t.Context(), q); !errors.Is(err, domain.Conflict) {
		t.Fatal("重复请求未拒绝")
	}
	if _, err := p.Claim(f.ctx); err == nil {
		t.Fatal("未作答时已认领")
	}
	if err := p.Record(f.ctx, domain.NativeReceived); err == nil {
		t.Fatal("未认领时记录了接收")
	}
	path := "/api/v1/me/decisions/" + string(d.ID) + "/answer"
	replies := make(chan *httptest.ResponseRecorder, 2)
	for _, key := range []string{"inbox", "chat"} {
		go func() {
			replies <- f.request(http.MethodPost, path, `{"version":1,"answers":`+exportAnswers+`}`, key, "")
		}()
	}
	receipt := response[domain.Decision](t, <-replies, http.StatusOK)
	other := response[domain.Decision](t, <-replies, http.StatusOK)
	if receipt.AnswerID == "" || receipt.AnswerID != other.AnswerID || receipt.AnswerMessageID != other.AnswerMessageID || receipt.NativeReplyState != "" {
		t.Fatal("并发作答重复或尚未投递就显示接收")
	}
	awaitNative(t, p)
	type claimed struct {
		answer domain.NativeAnswer
		err    error
	}
	claims := make(chan claimed, 2)
	for range 2 {
		go func() { answer, err := p.Claim(f.ctx); claims <- claimed{answer, err} }()
	}
	one, two := <-claims, <-claims
	if one.err != nil {
		one, two = two, one
	}
	if one.err != nil || !errors.Is(two.err, domain.Conflict) || one.answer.Text != receipt.AnswerText || !reflect.DeepEqual(one.answer.Answers, receipt.Answers) {
		t.Fatalf("认领和回执不一致 %v, %v", one.err, two.err)
	}
	if p.Record(f.ctx, domain.NativeResumed) == nil {
		t.Fatal("未收到就显示已继续")
	}
	for _, state := range []domain.NativeReplyState{domain.NativeSending, domain.NativeReceived, domain.NativeResumed} {
		if state != domain.NativeSending {
			if err := p.Record(f.ctx, state); err != nil {
				t.Fatal(err)
			}
		}
		items := response[domain.Page[domain.Decision]](t, f.request(http.MethodGet, scopedDecisionList(f.scope)+"&status=answered", "", "", ""), http.StatusOK).Items
		if !slices.ContainsFunc(items, func(saved domain.Decision) bool { return saved.ID == d.ID && saved.NativeReplyState == state }) {
			t.Fatalf("未持久显示 %s", state)
		}
	}
	p.Close()
	if _, err := owner.request.OpenQuestion(t.Context(), q); !errors.Is(err, domain.Conflict) {
		t.Fatal("原生请求再次出现")
	}
	noNativeWake(t, f, receipt)
	close(owner.release)
	waitFor(t, func() bool {
		run, err := f.s.AgentRun(f.ctx, owner.identity.TurnID)
		return err == nil && run.State == domain.RunSucceeded
	})
	api := reopenDecisionREST(t, f.fixture)
	items := libraryResponse[domain.Page[domain.Decision]](t, libraryRequest(t, api, http.MethodGet, scopedDecisionList(f.scope)+"&status=answered", "", "", nil), http.StatusOK).Items
	if !slices.ContainsFunc(items, func(saved domain.Decision) bool {
		return saved.AnswerID == receipt.AnswerID && saved.NativeReplyState == domain.NativeResumed
	}) {
		t.Fatal("重启丢失接收与继续回执")
	}
}

func TestNativeQuestionSeparateRequestsAndPlainText(t *testing.T) {
	f, one, two := sharedGapRuns(t)
	defer close(one.release)
	defer close(two.release)
	q1, q2 := nativeInput(t, f, one), nativeInput(t, f, two)
	if _, err := one.request.OpenQuestion(t.Context(), q2); err == nil {
		t.Fatal("跨会话请求生效")
	}
	for _, secret := range []string{one.request.ClaimToken, one.request.MCPToken} {
		bad := q1
		bad.Text += secret
		if _, err := one.request.OpenQuestion(t.Context(), bad); err == nil {
			t.Fatal("内部凭据进入了提问")
		}
	}
	p, d := nativePrompt(t, f, one, q1)
	defer p.Close()
	other, second := nativePrompt(t, f, two, q2)
	defer other.Close()
	if d.ID == second.ID || d.SourceMessageID == second.SourceMessageID {
		t.Fatal("合并了两个独立原生问题")
	}
	ordinary := reportSharedGap(t, f, one, "", "normal")
	if ordinary.ID == d.ID || ordinary.ID == second.ID || len(sharedGapInbox(t, f)) != 3 {
		t.Fatal("普通提问覆盖原生问题")
	}
	path := "/api/v1/me/decisions/" + string(d.ID) + "/answer"
	for i, body := range []string{`{"version":1,"text":"通过","permanent":true}`, `{"version":1,"member_id":"member"}`, `{"version":1,"option_index":0}`} {
		response[any](t, f.request(http.MethodPost, path, body, fmt.Sprintf("bad-%d", i), ""), http.StatusBadRequest)
	}
	receipt := response[domain.Decision](t, f.request(http.MethodPost, path, `{"version":1,"text":"不包含周末"}`, "answer", ""), http.StatusOK)
	awaitNative(t, p)
	if answer, err := p.Claim(f.ctx); err != nil || answer.Text != "不包含周末" || len(answer.Answers) != 0 {
		t.Fatalf("未收到原文 %v", err)
	}
	select {
	case <-other.Ready:
		t.Fatal("作答串到第二位成员")
	default:
	}
	other.Close()
	if _, err := other.Claim(f.ctx); err == nil {
		t.Fatal("撤回后仍可领取")
	}
	noNativeWake(t, f, receipt)
	if pending := sharedGapInbox(t, f); len(pending) != 1 || pending[0].ID != ordinary.ID {
		t.Fatal("普通问题被一并关闭")
	}
}

func TestNativeQuestionStopAndExpiry(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer func() { owner.outcome <- domain.RunAborted }()
	q := nativeInput(t, f, owner)
	expired := time.Now().Add(-time.Second)
	q.ExpiresAt = &expired
	if _, err := owner.request.OpenQuestion(t.Context(), q); err == nil {
		t.Fatal("接纳过期请求")
	}
	end := time.Now().Add(time.Second)
	q.ExpiresAt = &end
	p, d := nativePrompt(t, f, owner, q)
	awaitNative(t, p)
	answer := func(d domain.Decision) {
		t.Helper()
		response[any](t, f.request(http.MethodPost, "/api/v1/me/decisions/"+string(d.ID)+"/answer", `{"version":1,"text":"继续"}`, "late-"+string(d.ID), ""), http.StatusPreconditionFailed)
	}
	answer(d)
	p.Close()
	q.Key, q.ExpiresAt = "second", nil
	p, d = nativePrompt(t, f, owner, q)
	defer p.Close()
	if _, err := f.s.CancelAttempt(f.ctx, f.scope.ProjectID, owner.identity.AttemptID, key("stop")); err != nil {
		t.Fatal(err)
	}
	awaitNative(t, p)
	answer(d)
	if _, err := p.Claim(f.ctx); err == nil {
		t.Fatal("中止后仍可领取")
	}
	p.Close()
	if len(sharedGapInbox(t, f)) != 0 {
		t.Fatal("中止后仍显示待答")
	}
}

func TestNativeQuestionRestartDoesNotResend(t *testing.T) {
	f, one, two := sharedGapRuns(t)
	input := nativeInput(t, f, one)
	if err := json.Unmarshal([]byte(exportQuestions), &input.Items); err != nil {
		t.Fatal(err)
	}
	p, d := nativePrompt(t, f, one, input)
	_, other := nativePrompt(t, f, two, nativeInput(t, f, two))
	const direct = "使用表格，仅统计工作日，附带日期原文。"
	receipt, err := f.s.AnswerDecision(f.ctx, d.ID, domain.AnswerInput{Version: 1, Text: direct}, key("answer"))
	if err != nil {
		t.Fatal(err)
	}
	awaitNative(t, p)
	if answer, err := p.Claim(f.ctx); err != nil || answer.Text != direct || len(answer.Answers) != 0 || receipt.AnswerText != direct || len(receipt.Answers) != 0 {
		t.Fatalf("整段直答丢失或被解释成逐题选择 %v", err)
	}
	close(one.release)
	close(two.release)
	if err := errors.Join(f.s.Close(), f.db.Close()); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(f.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	restarted, err := platform.New(f.serviceConfig, db, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if err := restarted.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.View(f.ctx, func(r domain.Reader) error {
		old, err := r.Decision(other.ID)
		if err != nil {
			return err
		}
		if old.Status != domain.DecisionWithdrawn {
			t.Fatal("重启后旧提问仍可作答")
		}
		saved, err := r.Decision(receipt.ID)
		if err != nil {
			return err
		}
		if saved.NativeReplyState != domain.NativeSending || saved.AnswerID != receipt.AnswerID {
			t.Fatal("发送结果不明却显示接收或丢失已存答案")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	noNativeWake(t, f, receipt)
}

func TestNativeQuestionProjectAndGenerationFence(t *testing.T) {
	f, one, two := sharedGapRuns(t)
	defer close(one.release)
	close(two.release)
	oneInput := nativeInput(t, f, one)
	p, d := nativePrompt(t, f, one, oneInput)
	defer p.Close()
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "另一个项目", RootPath: t.TempDir()}, key("other-project"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := f.s.CreateChannel(f.ctx, project.ID, domain.ChannelInput{Name: "群"}, key("other-channel"))
	if err != nil {
		t.Fatal(err)
	}
	other := f
	other.scope = domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
	member := other.member(t, "另一个成员", domain.Permanent)
	other.message(t, domain.MessageInput{RecipientMemberIDs: []domain.ID{member.ID}, Content: "同样的问题"}, key("other-question"))
	run := other.next(t)
	defer close(run.release)
	if _, err := run.request.OpenQuestion(t.Context(), oneInput); err == nil {
		t.Fatal("跨项目复用原生请求")
	}
	another, otherDecision := nativePrompt(t, other, run, nativeInput(t, other, run))
	defer another.Close()
	res := response[domain.Page[domain.Decision]](t, other.request(http.MethodGet, scopedDecisionList(other.scope), "", "", ""), http.StatusOK)
	if len(res.Items) != 1 || res.Items[0].ID != otherDecision.ID {
		t.Fatal("其他项目看见了原项目的问题")
	}
	receipt, err := f.s.AnswerDecision(f.ctx, d.ID, domain.AnswerInput{Version: 1, Text: "仅工作日"}, key("answer"))
	if err != nil {
		t.Fatal(err)
	}
	awaitNative(t, p)
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, worker := range []taskRun{one, run} {
			session, err := tx.Session(worker.identity.Scope, worker.identity.SessionID)
			if err != nil {
				return err
			}
			session.ID, session.ResumedFromID, session.Generation = "replacement-"+session.ID, session.ID, session.Generation+1
			if err := tx.SaveSession(session); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Claim(f.ctx); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("更换会话后仍可领取 %v", err)
	}
	if _, err := f.s.AnswerDecision(f.ctx, otherDecision.ID, domain.AnswerInput{Version: 1, Text: "继续"}, key("expired")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("更换会话后仍可作答 %v", err)
	}
	noNativeWake(t, f, receipt)
}
