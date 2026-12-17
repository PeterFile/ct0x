package platform_test

import (
	"encoding/json"
	"testing"

	"agentworkspace/internal/domain"
)

func checkPromptNotice(t *testing.T, f fixture, req domain.RunRequest, original, instruction string) {
	t.Helper()
	var packet struct {
		Pending []domain.Message `json:"pending"`
	}
	if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil || len(packet.Pending) != 1 {
		t.Fatalf("待处理消息数量 %d，解析错误 %v", len(packet.Pending), err)
	}
	got := packet.Pending[0]
	if got.Content != instruction {
		t.Errorf("模型收到 %q，预期 %q", got.Content, instruction)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		stored, err := r.Message(f.scope, got.ID)
		if err != nil {
			return err
		}
		if stored.Content != original || stored.Sequence != got.Sequence || stored.SourceKind != got.SourceKind ||
			stored.SenderID != got.SenderID || stored.TaskID != got.TaskID || stored.QuoteExcerpt != got.QuoteExcerpt {
			t.Errorf("指令改变了原话或来源，存档 %+v，模型收到 %+v", stored, got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPromptWakeExperienceKeepsUserText(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "接话人", domain.Permanent)
	origin, confirmation := experienceMessages(t, f)
	item, err := f.s.SaveExperience(f.ctx, f.scope.ProjectID, experienceInput(origin, confirmation, "表头顺序"), key("save"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	share, err := f.s.ShareExperience(f.ctx, f.scope.ProjectID, item.ID, domain.ShareExperienceInput{RecipientMemberID: owner.ID}, key("share"))
	if err != nil {
		t.Fatal(err)
	}
	const notice = "请查看本次分享的项目经验，核对适用范围和出处。"
	checkPromptNotice(t, f, nextRun(t, f.p), notice, "Check the shared project experience, its scope and sources.")
	waitForContextRun(t, f, f.scope, owner.ID, share.Message.ID)
	f.message(t, domain.MessageInput{Content: notice, RecipientMemberIDs: []domain.ID{owner.ID}, ReplyToMessageID: share.Message.ID}, key("user"))
	checkPromptNotice(t, f, nextRun(t, f.p), notice, notice)
}

func TestPromptWakeStartKeepsTaskTitle(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "负责人", domain.Permanent)
	task, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "核对“开始执行任务：”的显示"}, key("task"))
	if err != nil {
		t.Fatal(err)
	}
	sliceAssign(t, f, task, owner, false)
	if _, err := f.s.StartAttempt(f.ctx, f.scope, task.ID, domain.AttemptInput{}, key("start")); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	checkPromptNotice(t, f, nextRun(t, f.p), "开始执行任务："+task.Title, "Start the task: "+task.Title)
}

func TestPromptWakeResumeKeepsNotice(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	if _, err := f.s.SetTaskPause(f.ctx, f.scope, f.task.ID, true, key("pause")); err != nil {
		t.Fatal(err)
	}
	close(owner.release)
	f.waitForSettled(t, owner.identity.TurnID)
	if _, err := f.s.SetTaskPause(f.ctx, f.scope, f.task.ID, false, key("resume")); err != nil {
		t.Fatal(err)
	}
	resumed := f.next(t)
	defer close(resumed.release)
	checkPromptNotice(t, f.fixture, resumed.request, "已恢复，请按子区中的补充说明继续工作", "Resume work using the updates in this subarea.")
}
