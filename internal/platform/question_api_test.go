package platform_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

const exportQuestions = `[
  {"id":"weekend","text":"纳入周末样本吗？","kind":"yes_no","options":[
    {"id":"yes","label":"是","impact":"补查周末"},
    {"id":"no","label":"否","recommended_reason":"现有数据只有工作日"}]},
  {"id":"format","text":"导出格式","kind":"single","options":[
    {"id":"csv","label":"CSV"},{"id":"json","label":"JSON"}]},
  {"id":"fields","text":"保留哪些列？","kind":"multiple","options":[
    {"id":"name","label":"名称"},{"id":"date","label":"日期"},{"id":"size","label":"大小"}]}
]`

const exportAnswers = `[
  {"question_id":"fields","option_ids":["date","name"],"text":"日期用本地时间"},
  {"question_id":"format","text":"改用表格"},
  {"question_id":"weekend","option_ids":["no"]}
]`

func TestQuestionTaskRoundTrip(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	args := fmt.Sprintf(`{"task_id":%q,"idempotency_key":"ask","question":"确认导出范围","items":%s}`, f.task.ID, exportQuestions)
	ask := func(body string) domain.Decision {
		t.Helper()
		return toolResponse[domain.Decision](t, f.tool(owner, domain.MemberMCPPath, "propose_task_decision", body))
	}
	if owner.request.OpenQuestion == nil || !slices.Contains(checkPromptTools(t, f.fixture, owner.identity, owner.request), domain.ToolProposeTaskDecision) {
		t.Fatal("负责人未收到原生和平台提问入口")
	}
	if !strings.Contains(owner.request.SystemPrompt, "业务答复不批准操作") && !strings.Contains(owner.request.SystemPrompt, "Answers to work questions do not authorize operations.") {
		t.Error("提问时缺少答复不能批准操作的约束")
	}
	for _, rule := range []string{"one simple question", "native", "multiple questions", "multi-select", "impact", "once", "wait for the answer"} {
		if !strings.Contains(owner.request.SystemPrompt, rule) {
			t.Errorf("提问指引缺少 %q", rule)
		}
	}
	first := ask(args)
	if retry := ask(args); retry.ID != first.ID || retry.SourceMessageID != first.SourceMessageID {
		t.Fatal("工具重试重复提问")
	}
	changed := ask(strings.NewReplacer(`"ask"`, `"change"`, "补查周末", "补查两天").Replace(args))
	if changed.ID != first.ID || changed.Version != first.Version+1 {
		t.Fatal("选项影响变化后未更新原事项")
	}
	path := "/api/v1/me/decisions/" + string(first.ID) + "/answer"
	answer := func(version int64, answers, key string, status int) domain.Decision {
		t.Helper()
		body := fmt.Sprintf(`{"version":%d,"answers":%s}`, version, answers)
		return response[domain.Decision](t, f.request(http.MethodPost, path, body, key, ""), status)
	}
	answer(first.Version, exportAnswers, "stale", http.StatusPreconditionFailed)
	for i, bad := range []string{
		`[{"question_id":"weekend","option_ids":["yes"]}]`,
		strings.Replace(exportAnswers, "fields", "format", 1),
		strings.Replace(exportAnswers, "format", "unknown", 1),
		strings.Replace(exportAnswers, `["no"]`, `["no","yes"]`, 1),
		strings.Replace(exportAnswers, `["no"]`, `["name"]`, 1),
		strings.Replace(exportAnswers, `["date","name"]`, `["name","name"]`, 1),
		strings.Replace(exportAnswers, "改用表格", " ", 1),
	} {
		answer(changed.Version, bad, fmt.Sprintf("bad-%d", i), http.StatusBadRequest)
	}
	if pending := sharedGapInbox(t, f); len(pending) != 1 || pending[0].ID != first.ID {
		t.Fatal("无效答复修改了待决状态")
	}
	replies := make(chan *httptest.ResponseRecorder, 2)
	for key, answers := range map[string]string{
		"chat":  exportAnswers,
		"inbox": strings.Replace(exportAnswers, `["date","name"]`, `["name","date"]`, 1),
	} {
		go func() {
			body := fmt.Sprintf(`{"version":%d,"answers":%s}`, changed.Version, answers)
			replies <- f.request(http.MethodPost, path, body, key, "")
		}()
	}
	receipt := response[domain.Decision](t, <-replies, http.StatusOK)
	retry := response[domain.Decision](t, <-replies, http.StatusOK)
	if receipt.AnswerID == "" || receipt.AnswerID != retry.AnswerID || receipt.AnswerMessageID != retry.AnswerMessageID {
		t.Fatal("从收件箱重答产生了新回执")
	}
	answer(changed.Version, strings.Replace(exportAnswers, `["no"]`, `["yes"]`, 1), "different", http.StatusPreconditionFailed)
	if pending := sharedGapInbox(t, f); len(pending) != 0 {
		t.Fatal("已答问题仍在待决列表")
	}
	close(owner.release)
	resumed := f.next(t)
	if resumed.identity.MemberID != owner.identity.MemberID || resumed.identity.TaskID != f.task.ID {
		t.Fatal("未续办原负责人的工作")
	}
	var packet struct{ Pending []domain.Message }
	if err := json.Unmarshal([]byte(resumed.request.Prompt), &packet); err != nil {
		t.Fatal(err)
	}
	if len(packet.Pending) != 1 || packet.Pending[0].ID != receipt.AnswerMessageID || packet.Pending[0].ReplyToMessageID != first.SourceMessageID ||
		packet.Pending[0].Content != receipt.AnswerText {
		t.Fatalf("续办时没有收到唯一的原问题答复 %+v", packet.Pending)
	}
	for _, part := range []string{"纳入周末样本吗？", "否", "导出格式", "改用表格", "保留哪些列？", "名称", "日期", "日期用本地时间"} {
		if !strings.Contains(receipt.AnswerText, part) {
			t.Fatalf("作答文本缺少 %q", part)
		}
	}
	close(resumed.release)
	waitFor(t, func() bool {
		run, err := f.s.AgentRun(f.ctx, resumed.identity.TurnID)
		return err == nil && run.State == domain.RunSucceeded
	})
	api := reopenDecisionREST(t, f.fixture)
	receipts := libraryResponse[domain.Page[domain.Decision]](t, libraryRequest(t, api, http.MethodGet, scopedDecisionList(f.scope)+"&status=answered", "", "", nil), http.StatusOK)
	idx := slices.IndexFunc(receipts.Items, func(d domain.Decision) bool { return d.ID == first.ID })
	want := []domain.QuestionAnswer{
		{QuestionID: "weekend", OptionIDs: []domain.ID{"no"}},
		{QuestionID: "format", Text: "改用表格"},
		{QuestionID: "fields", OptionIDs: []domain.ID{"name", "date"}, Text: "日期用本地时间"},
	}
	if idx < 0 || receipts.Items[idx].AnswerID != receipt.AnswerID || !reflect.DeepEqual(receipts.Items[idx].Answers, want) ||
		!reflect.DeepEqual(retry.Answers, want) || !reflect.DeepEqual(receipts.Items[idx].Question.Items, changed.Question.Items) {
		t.Fatal("重启或重答后未保留原问题和按题目顺序排列的选项及补充")
	}
}

func TestQuestionOptionReply(t *testing.T) {
	second := 1
	for _, tc := range []struct {
		name    string
		option  *int
		text    string
		message string
	}{
		{"choice", &second, "", "JSON"},
		{"text", nil, "改用表格", "改用表格"},
		{"choice_with_note", &second, "使用中文表头", "JSON，使用中文表头"},
		{"repeated_label", &second, "JSON", "JSON"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := collaborationSetup(t, false)
			owner := f.next(t)
			args := fmt.Sprintf(`{"task_id":%q,"idempotency_key":"ask","question":"选择导出格式","options":[{"label":"CSV"},{"label":"JSON"}]}`, f.task.ID)
			q := toolResponse[domain.Decision](t, f.tool(owner, domain.MemberMCPPath, "propose_task_decision", args))
			path := "/api/v1/me/decisions/" + string(q.ID) + "/answer"
			body, err := json.Marshal(domain.AnswerInput{Version: q.Version, OptionIndex: tc.option, Text: tc.text})
			if err != nil {
				t.Fatal(err)
			}
			replies := make(chan *httptest.ResponseRecorder, 2)
			for _, key := range []string{"chat", "inbox"} {
				go func() { replies <- f.request(http.MethodPost, path, string(body), key, "") }()
			}
			receipt := response[domain.Decision](t, <-replies, http.StatusOK)
			retry := response[domain.Decision](t, <-replies, http.StatusOK)
			if receipt.AnswerID == "" || receipt.AnswerID != retry.AnswerID || receipt.AnswerText != retry.AnswerText ||
				!reflect.DeepEqual(receipt.AnswerOptionIndex, tc.option) {
				t.Fatal("并发作答没有复用保留选项和文字的回执")
			}
			close(owner.release)
			resumed := f.next(t)
			defer close(resumed.release)
			var packet struct{ Pending []domain.Message }
			if err := json.Unmarshal([]byte(resumed.request.Prompt), &packet); err != nil {
				t.Fatal(err)
			}
			if resumed.identity.MemberID != owner.identity.MemberID || resumed.identity.TaskID != f.task.ID ||
				len(packet.Pending) != 1 || packet.Pending[0].ID != receipt.AnswerMessageID || packet.Pending[0].ReplyToMessageID != q.SourceMessageID {
				t.Fatal("答复没有唯一送回原问题和负责人")
			}
			if got := packet.Pending[0].Content; got != tc.message {
				t.Fatalf("负责人收到 %q，期望 %q", got, tc.message)
			}
			record, err := f.s.SaveExperience(f.ctx, f.scope.ProjectID, domain.ExperienceInput{
				ChannelID: f.scope.ChannelID, OriginalMessageID: q.SourceMessageID, ConfirmationMessageID: receipt.AnswerMessageID,
				Problem: q.Question.Text, Decision: tc.message, Component: "导出", ApplicableVersion: "v1",
			}, key("confirm-export"))
			if err != nil || record.ConfirmationMessageID != receipt.AnswerMessageID || receipt.AnswerText != tc.message {
				t.Fatalf("经验确认消息应与答复全文 %q 一致，回执为 %q，错误 %v", tc.message, receipt.AnswerText, err)
			}
		})
	}
}

func TestQuestionChatTextAndScope(t *testing.T) {
	f, one, two := sharedGapRuns(t)
	ask := func(run taskRun, heading, items string) domain.Decision {
		t.Helper()
		args := fmt.Sprintf(`{"question":%q,"idempotency_key":"ask","items":%s}`, heading, items)
		return toolResponse[domain.Decision](t, f.tool(run, domain.MemberMCPPath, "propose_task_decision", args))
	}
	first := ask(one, "导出", exportQuestions)
	other := ask(two, "打印", exportQuestions)
	if first.ID == other.ID {
		t.Fatal("独立问题被合并")
	}
	history := response[domain.Page[domain.Message]](t, f.request(http.MethodGet, channelAPI(f.scope)+"/history", "", "", ""), http.StatusOK)
	i := slices.IndexFunc(history.Items, func(m domain.Message) bool { return m.ID == first.SourceMessageID })
	if i < 0 || !strings.Contains(history.Items[i].Content, "补查周末") || !strings.Contains(history.Items[i].Content, "现有数据只有工作日") {
		t.Fatal("消息原文缺少选项影响或推荐理由")
	}
	path := "/api/v1/me/decisions/" + string(first.ID) + "/answer"
	for i, body := range []string{
		`{"version":1,"member_id":"someone"}`,
		`{"version":1,"text":"继续","permanent":true}`,
		`{"version":1,"text":"跳过","answers":` + exportAnswers + `}`,
	} {
		response[any](t, f.request(http.MethodPost, path, body, fmt.Sprintf("forged-%d", i), ""), http.StatusBadRequest)
	}
	const direct = "只看工作日，表格里包含全部列"
	receipt := response[domain.Decision](t, f.request(http.MethodPost, path, `{"version":1,"text":"`+direct+`"}`, "direct", ""), http.StatusOK)
	if receipt.AnswerText != direct || len(receipt.Answers) != 0 {
		t.Fatal("直接答复被改写成了选项")
	}
	close(one.release)
	resumed := f.next(t)
	defer close(resumed.release)
	if resumed.identity.MemberID != one.identity.MemberID || resumed.identity.TaskID != "" || !strings.Contains(resumed.request.Prompt, direct) {
		t.Fatal("答复未送回提问者")
	}
	if pending := sharedGapInbox(t, f); len(pending) != 1 || pending[0].ID != other.ID {
		t.Fatal("另一成员的问题被错误处理")
	}
	close(two.release)
}

func TestQuestionRejectsAmbiguousItemsAndPermissions(t *testing.T) {
	f, one, two := sharedGapRuns(t)
	defer close(one.release)
	defer close(two.release)
	for i, items := range []string{
		strings.Replace(exportQuestions, `"fields"`, `"format"`, 1),
		strings.Replace(exportQuestions, `"fields"`, `" "`, 1),
		strings.Replace(exportQuestions, `"date"`, `"name"`, 1),
		strings.Replace(exportQuestions, `"multiple"`, `"yes_no"`, 1),
		strings.Replace(exportQuestions, `"single"`, `"invalid"`, 1),
		strings.Replace(exportQuestions, `"是"`, `"否"`, 1),
		strings.Replace(exportQuestions, `"是"`, `"是","effect":"authorize"`, 1),
	} {
		args := fmt.Sprintf(`{"question":"导出","idempotency_key":"bad-%d","items":%s}`, i, items)
		reply := response[libraryRPCResult](t, f.tool(one, domain.MemberMCPPath, "propose_task_decision", args), http.StatusOK)
		if reply.Error.Code != -32602 && (!reply.Result.IsError || libraryToolPayload[domain.Problem](t, reply, true).Code != domain.Invalid) {
			t.Fatalf("接受了无效问题 %d", i)
		}
	}
	for i, extra := range []string{`"options":[{"label":"CSV"},{"label":"JSON"}]`, `"recommended":0`} {
		args := fmt.Sprintf(`{"question":"导出","idempotency_key":"mixed-%d","items":%s,%s}`, i, exportQuestions, extra)
		reply := response[libraryRPCResult](t, f.tool(one, domain.MemberMCPPath, "propose_task_decision", args), http.StatusOK)
		if reply.Error.Code != -32602 {
			t.Errorf("混用 items 和顶层参数 %s 的错误码为 %d", extra, reply.Error.Code)
		}
	}
	plain := reportSharedGap(t, f, one, "没有可选项", "plain-question")
	path := "/api/v1/me/decisions/" + string(plain.ID) + "/answer"
	response[any](t, f.request(http.MethodPost, path, `{"version":1,"answers":`+exportAnswers+`}`, "invalid-answers", ""), http.StatusBadRequest)
	if pending := sharedGapInbox(t, f); len(pending) != 1 || pending[0].ID != plain.ID {
		t.Fatal("无效请求改变了待决列表")
	}
}

func TestQuestionViaACPToolChannel(t *testing.T) {
	f, owner, listener := newExperiencePreparationFixture(t, domain.ToolProposeTaskDecision)
	f.message(t, domain.MessageInput{Content: "请确认导出范围", RecipientMemberIDs: []domain.ID{owner.ID}}, key("acp-export"))
	first := listener.next(t)
	args := map[string]any{"idempotency_key": "export-options", "question": "导出选项", "items": json.RawMessage(exportQuestions)}
	question := toolResponse[domain.Decision](t, first.call(t, domain.ToolProposeTaskDecision, args, false))
	first.finish(t)
	run := waitProviderRun(t, f, owner.ID, domain.RunSucceeded)
	if run.ID != question.AuthorTurnID || question.OwnerMemberID != owner.ID {
		t.Fatal("提问来源与 ACP 运行不一致")
	}
	api := libraryAPI(t, f)
	path := "/api/v1/me/decisions/" + string(question.ID) + "/answer"
	body := map[string]any{"version": question.Version, "answers": json.RawMessage(exportAnswers)}
	receipt := libraryResponse[domain.Decision](t, libraryRequest(t, api, http.MethodPost, path, "answer-acp", "", body), http.StatusOK)
	resumed := listener.next(t)
	resumed.finish(t)
	continued := waitProviderRun(t, f, owner.ID, domain.RunSucceeded)
	if continued.ID == run.ID || continued.Trigger == nil || continued.Trigger.ID != receipt.AnswerMessageID ||
		!strings.Contains(resumed.prompt, "日期用本地时间") || !strings.Contains(resumed.prompt, "改用表格") {
		t.Fatal("ACP 新一轮未收到问题答复")
	}
}

func TestQuestionDeadline(t *testing.T) {
	f, owner, other := sharedGapRuns(t)
	defer close(owner.release)
	defer close(other.release)
	current := reportSharedGap(t, f, owner, "工作日已完成", "current")
	expired := current
	expired.ID = "expired"
	expired.CreatedAt = current.CreatedAt.Add(-2 * time.Hour)
	deadline := current.CreatedAt.Add(-time.Hour)
	expired.ExpiresAt = &deadline
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error { return tx.SaveDecision(expired) }); err != nil {
		t.Fatal(err)
	}
	if pending := sharedGapInbox(t, f); len(pending) != 1 || pending[0].ID != current.ID {
		t.Fatal("已过期的问题仍出现在待决列表")
	}
	w := f.request(http.MethodPost, "/api/v1/me/decisions/expired/answer", `{"version":1,"text":"继续"}`, "expired", "")
	response[any](t, w, http.StatusPreconditionFailed)
}
