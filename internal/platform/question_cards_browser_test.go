package platform_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/webassets"
)

func TestQuestionCardsBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_QUESTION_E2E") != "1" {
		t.Skip("设置 AW_RUN_QUESTION_E2E=1 运行浏览器验收")
	}
	f := collaborationSetupWithWait(t, false, "", time.Minute)
	owner := f.next(t)
	args := fmt.Sprintf(`{"task_id":%q,"idempotency_key":"question","question":"确认导出范围","items":%s}`, f.task.ID, exportQuestions)
	d := toolResponse[domain.Decision](t, f.tool(owner, domain.MemberMCPPath, "propose_task_decision", args))
	var resumed taskRun
	receipt := runQuestionCardsBrowser(t, f, d, func(stage domain.AnswerProgress) {
		if stage == domain.AnswerReceived {
			close(owner.release)
			resumed = f.next(t)
		} else {
			close(resumed.release)
			f.waitForSettled(t, resumed.identity.TurnID)
		}
	})
	var packet struct{ Pending []domain.Message }
	if err := json.Unmarshal([]byte(resumed.request.Prompt), &packet); err != nil {
		t.Fatal(err)
	}
	if resumed.identity.TaskID != f.task.ID || resumed.identity.MemberID != owner.identity.MemberID || len(packet.Pending) != 1 ||
		packet.Pending[0].SubareaID != f.task.ID || packet.Pending[0].ID != receipt.AnswerMessageID || packet.Pending[0].ReplyToMessageID != d.SourceMessageID {
		t.Fatal("续办轮次没有收到原任务与唯一答复")
	}
}

func TestNativeQuestionCardsBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_QUESTION_E2E") != "1" {
		t.Skip("设置 AW_RUN_QUESTION_E2E=1 运行浏览器验收")
	}
	f := collaborationSetupWithWait(t, false, "", time.Minute)
	owner := f.next(t)
	defer close(owner.release)
	question := nativeInput(t, f, owner)
	question.Text = "确认导出范围"
	if err := json.Unmarshal([]byte(exportQuestions), &question.Items); err != nil {
		t.Fatal(err)
	}
	prompt, d := nativePrompt(t, f, owner, question)
	defer prompt.Close()
	var answer domain.NativeAnswer
	receipt := runQuestionCardsBrowser(t, f, d, func(stage domain.AnswerProgress) {
		state := domain.NativeResumed
		if stage == domain.AnswerReceived {
			awaitNative(t, prompt)
			var err error
			answer, err = prompt.Claim(f.ctx)
			if err != nil {
				t.Fatal(err)
			}
			if answerFor(t, f.server, f.scope, d.ID).AnswerProgress != domain.AnswerSaved {
				t.Fatal("仅领取答复不能显示运行器已接收")
			}
			state = domain.NativeReceived
		}
		if err := prompt.Record(f.ctx, state); err != nil {
			t.Fatal(err)
		}
	})
	if answer.Text != receipt.AnswerText || !reflect.DeepEqual(answer.Answers, receipt.Answers) {
		t.Fatal("原轮领取的答复与回执不符")
	}
	if _, err := prompt.Claim(f.ctx); !errors.Is(err, domain.Conflict) {
		t.Fatalf("同一原轮重复领取答复 %v", err)
	}
	if err := prompt.Record(f.ctx, domain.NativeReceived); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("迟到的接收回执没有被拒绝 %v", err)
	}
	if answerFor(t, f.server, f.scope, d.ID).AnswerProgress != domain.AnswerResumed {
		t.Fatal("迟到回执使进度回退")
	}
	noNativeWake(t, f, receipt)
}

func runQuestionCardsBrowser(t *testing.T, f collaborationFixture, d domain.Decision, advance func(domain.AnswerProgress)) domain.Decision {
	t.Helper()
	f.fixtureChannel(t, "其他频道", "other discussion")
	assets, err := webassets.Open("../../web/dist")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = assets.Close() })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: listener.Addr().String()}, f.s, assets)
	if err != nil {
		t.Fatal(err)
	}
	type stageRequest struct {
		progress domain.AnswerProgress
		done     chan struct{}
	}
	stages := make(chan stageRequest)
	mux := http.NewServeMux()
	mux.Handle("/", server.Handler)
	mountBrowserReconnect(t, mux, server.Handler)
	mux.HandleFunc("POST /__fixture/{stage}", func(w http.ResponseWriter, r *http.Request) {
		request := stageRequest{progress: domain.AnswerProgress(r.PathValue("stage")), done: make(chan struct{})}
		select {
		case stages <- request:
		case <-r.Context().Done():
			return
		}
		select {
		case <-request.done:
			w.WriteHeader(http.StatusNoContent)
		case <-r.Context().Done():
		}
	})
	server.Handler = mux
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	root, err := filepath.Abs("../../web/e2e")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "bash", filepath.Join(root, "live-chat.sh"), "http://"+listener.Addr().String(), root, "question-cards")
	cmd.Dir = os.Getenv("AW_QUESTION_EVIDENCE")
	if cmd.Dir == "" {
		cmd.Dir = t.TempDir()
	}
	if d.Question.Action == domain.NativeReply {
		cmd.Dir = filepath.Join(cmd.Dir, "native")
	}
	if err := os.MkdirAll(cmd.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	previous := domain.AnswerSaved
	for _, stage := range []domain.AnswerProgress{domain.AnswerReceived, domain.AnswerResumed} {
		select {
		case requested := <-stages:
			if requested.progress != stage || answerFor(t, f.server, f.scope, d.ID).AnswerProgress != previous {
				t.Fatalf("答复进度与运行凭据不符，期望从 %s 推进到 %s", previous, stage)
			}
			t.Logf("子区、任务详情和收件箱已核对 %s", previous)
			advance(stage)
			if answerFor(t, f.server, f.scope, d.ID).AnswerProgress != stage {
				t.Fatalf("运行器回执未推进至 %s", stage)
			}
			close(requested.done)
			previous = stage
		case err := <-done:
			t.Fatalf("浏览器未完成 %s 阶段 %v\n%s", previous, err, output.String())
		}
	}
	if err := <-done; err != nil {
		t.Fatalf("浏览器验证失败 %v\n%s", err, output.String())
	}
	t.Log("子区、任务详情和收件箱已核对 resumed")
	receipts, err := f.s.DecisionReceipts(f.ctx, f.scope, domain.PageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	var saved domain.Decision
	for _, receipt := range receipts.Items {
		if receipt.ID == d.ID {
			if saved.ID != "" {
				t.Fatal("同一事项出现多条回执")
			}
			saved = receipt
		}
	}
	if saved.SubareaID != f.task.ID || saved.AnswerProgress != domain.AnswerResumed || saved.AnswerID == "" || saved.AnswerMessageID == "" || len(saved.Answers) != 3 || saved.Answers[2].Text != "日期用本地时间" {
		t.Fatal("多题答复与回执不一致")
	}
	late := domain.AnswerInput{Version: d.Version, Text: "改成 JSON"}
	if _, err := f.s.AnswerDecision(f.ctx, d.ID, late, key("late conflicting answer")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("迟到的不同答复未被拒绝 %v", err)
	}
	want := 2
	if d.Question.Action == domain.NativeReply {
		want = 1
	}
	runs, err := f.s.AgentRuns(f.ctx, f.scope, f.owner.ID, domain.PageQuery{})
	if err != nil || len(runs.Items) != want {
		t.Fatalf("负责人运行次数 %d，期望 %d，错误 %v", len(runs.Items), want, err)
	}
	t.Logf("负责人运行 %d 次，迟到答复已拒绝", want)
	return saved
}
