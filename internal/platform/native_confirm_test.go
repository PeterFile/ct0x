package platform_test

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"agentworkspace/internal/domain"
)

func TestNativeConfirmRejectsBusinessAnswer(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	q := nativeInput(t, f, owner)
	q.Text = "执行 cp source.txt result.txt"
	q.Permission = true
	p, d := nativePrompt(t, f, owner, q)
	defer p.Close()
	if !d.Question.Permission || d.Question.Facts != q.Text {
		t.Fatal("未展示本次 CLI 操作")
	}
	page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: d.SourceMessageID})
	if err != nil || len(page.Items) != 1 || page.Items[0].Content != "CLI 请求确认本次操作" {
		t.Fatal("操作详情不应保存为共享原话", err)
	}
	if _, err := owner.request.OpenQuestion(t.Context(), q); !errors.Is(err, domain.Conflict) {
		t.Fatal("重复确认请求没有拒绝", err)
	}
	path := "/api/v1/me/decisions/" + string(d.ID) + "/answer"
	for i, body := range []string{
		`{"version":1,"text":"允许本次"}`,
		`{"version":1,"option_index":1}`,
		`{"version":1,"permission":"allow_always"}`,
		`{"version":1,"permission":"allow_once","text":"允许"}`,
		`{"version":1,"permission":"allow_once","option_index":1}`,
		`{"version":1,"permission":"allow_once","permanent":true}`,
		`{"version":1,"permission":"allow_once","chat_source":{}}`,
		`{"version":1,"permission":"allow_once","direct_source":{"direct_chat_id":"x","message_id":"y"}}`,
		`{"version":1,"permission":"allow_once","direct_source":null}`,
	} {
		if w := f.request(http.MethodPost, path, body, fmt.Sprintf("business-%d", i), ""); w.Code != http.StatusBadRequest {
			t.Fatalf("普通答复不能送入原生确认，第 %d 项收到 HTTP %d", i, w.Code)
		}
	}
	select {
	case <-p.Ready:
		t.Fatal("尚未确认就开始接续")
	default:
	}
	const allow = `{"version":1,"permission":"allow_once"}`
	receipt := response[domain.Decision](t, f.request(http.MethodPost, path, allow, "first", ""), http.StatusOK)
	again := response[domain.Decision](t, f.request(http.MethodPost, path, allow, "second", ""), http.StatusOK)
	if receipt.AnswerID == "" || receipt.AnswerID != again.AnswerID || receipt.Question.Facts != "" || receipt.AnswerText != "仅允许本次" {
		t.Fatal("重复确认或回执保留了命令详情")
	}
	if _, err := f.s.AnswerDecision(f.ctx, d.ID, domain.AnswerInput{Version: 1, Permission: domain.DenyOnce}, key("opposite")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatal("已保存的确认被修改", err)
	}
	awaitNative(t, p)
	answer, err := p.Claim(f.ctx)
	if err != nil || answer.Permission != domain.AllowOnce || answer.Text != "" || len(answer.Answers) > 0 {
		t.Fatal("未收到独立的单次原生确认", err)
	}
	if _, err = p.Claim(f.ctx); !errors.Is(err, domain.Conflict) {
		t.Fatal("重复领取原生确认", err)
	}
	noNativeWake(t, f, receipt)
}

func TestNativeConfirmDenyAndExpired(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	q := nativeInput(t, f, owner)
	q.Permission = true
	p, d := nativePrompt(t, f, owner, q)
	p.Close()
	if _, err := f.s.AnswerDecision(f.ctx, d.ID, domain.AnswerInput{Version: 1, Permission: domain.AllowOnce}, key("stale")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatal("撤回后仍可批准", err)
	}
	q.Key = "second"
	next, item := nativePrompt(t, f, owner, q)
	defer next.Close()
	if _, err := f.s.AnswerDecision(f.ctx, item.ID, domain.AnswerInput{Version: 1, Permission: domain.DenyOnce}, key("deny")); err != nil {
		t.Fatal(err)
	}
	awaitNative(t, next)
	if answer, err := next.Claim(f.ctx); err != nil || answer.Permission != domain.DenyOnce {
		t.Fatal("拒绝未回到原请求", err)
	}
	next.Close()
	q.Permission = false
	q.Key = "normal"
	ordinary, business := nativePrompt(t, f, owner, q)
	defer ordinary.Close()
	if _, err := f.s.AnswerDecision(f.ctx, business.ID, domain.AnswerInput{Version: 1, Permission: domain.AllowOnce}, key("wrong-kind")); !errors.Is(err, domain.Invalid) {
		t.Fatal("普通问题接受了原生授权", err)
	}
}
