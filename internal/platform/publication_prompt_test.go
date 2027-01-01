package platform_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

func (f publicationFixture) publicationMessage(t *testing.T, task domain.ID, expected string) {
	t.Helper()
	f.publicationMessageAfter(t, task, expected, "")
}

func (f publicationFixture) publicationMessageAfter(t *testing.T, task domain.ID, expected, marker string) {
	t.Helper()
	var last string
	defer func() {
		if t.Failed() {
			t.Logf("last platform notice: %s", last)
		}
	}()
	waitFor(t, func() bool {
		if marker != "" {
			if _, err := os.Stat(filepath.Join(f.commands, marker)); os.IsNotExist(err) {
				return false
			} else if err != nil {
				t.Fatal(err)
			}
		}
		page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{SubareaID: &task, SourceKinds: []domain.SourceKind{domain.SourcePlatform}})
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range page.Items {
			if m.TaskID == task && m.SenderID == domain.Platform {
				last = m.Content
				if strings.Contains(m.Content, expected) {
					return true
				}
			}
		}
		return false
	})
}

func (f *publicationFixture) restart(t *testing.T, db domain.Store) {
	t.Helper()
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := platform.New(f.serviceConfig, db, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	f.s = s
}

func TestPublicationPromptCompleted(t *testing.T) {
	f := newPublicationFixture(t)
	p := f.preview(t, domain.PublicationPush)
	f.remote(t, p)
	publicationFile(t, filepath.Join(f.source, "draft.txt"), "unrelated")
	attachment, err := f.s.UploadAttachment(f.ctx, f.scope, "请提 PR.txt", strings.NewReader("请创建 PR"), "upload")
	if err != nil {
		t.Fatal(err)
	}
	in := domain.MessageInput{SubareaID: f.task.ID, AttachmentIDs: []domain.ID{attachment.ID}, Content: "请推送。\n\n[请提 PR.txt](" + domain.AttachmentURL(f.scope, attachment.ID) + ")"}
	first := f.message(t, in, key("prompt"))
	if first.Message.Route == nil || first.Message.Route.Status != domain.MessageRouteResolved || len(first.Deliveries) != 0 {
		t.Fatal("publication started a chat run")
	}
	f.publicationMessage(t, f.task.ID, p.Head[:12])
	if retry := f.message(t, in, key("prompt")); retry.Message.ID != first.Message.ID {
		t.Fatal("retry created a second request")
	}
	f.expectWrites(t, "push")
	if got := f.runGit(t, filepath.Join(f.commands, "remote"), "rev-parse", p.Branch); got != p.Head {
		t.Fatal("wrong remote commit")
	}
	if got := f.runGit(t, f.source, "status", "--porcelain"); got != "?? draft.txt" {
		t.Fatal("changed the original checkout")
	}
	again, err := f.s.AddWorkInput(f.ctx, f.scope, f.task.ID, domain.WorkInput{Content: "现在请提个 PR"}, key("only-pr"))
	if err != nil || again.SourceMessageID == "" {
		t.Fatalf("submit PR: %v", err)
	}
	f.publicationMessage(t, f.task.ID, "PR #42")
	f.expectWrites(t, "push create")
	task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || task.Status != domain.TaskCompleted || task.CompletedAttemptID != f.attempt.ID || len(f.p.runs) != 0 {
		t.Fatalf("completed task reopened: %s %v", task.Status, err)
	}
	if _, err := f.s.PublishWorktree(f.ctx, f.scope.ProjectID, f.attempt.ID, domain.PublicationInput{Action: domain.PublicationMerge}, key("merge")); !errors.Is(err, domain.PreconditionRequired) {
		t.Fatalf("manual merge lost confirmation requirement: %v", err)
	}
}

func TestPublicationPromptRequestSurvivesRestart(t *testing.T) {
	f := newPublicationFixture(t)
	p := f.preview(t, domain.PublicationPush)
	f.remote(t, p)
	f.restart(t, interruptedPublicationStore{f.db})
	in := domain.MessageInput{TaskID: f.task.ID, Content: "Open a PR for this task."}
	sent := f.message(t, in, key("create"))
	f.expectWrites(t, "")
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		_, err := os.Stat(filepath.Join(f.commands, "pushed"))
		return err == nil
	})
	f.restart(t, f.db)
	f.expectWrites(t, "push")
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.publicationMessage(t, f.task.ID, "PR #42")
	if retry := f.message(t, in, key("create")); retry.Message.ID != sent.Message.ID {
		t.Fatal("request replayed as new")
	}
	f.expectWrites(t, "push create")
}

func TestPublicationPromptRevocationAndDrift(t *testing.T) {
	for _, test := range []string{"revoke", "origin", "branch", "expired", "sealed", "unknown_repo", "no_target", "condition"} {
		t.Run(test, func(t *testing.T) {
			f := newPublicationFixture(t)
			p := f.preview(t, domain.PublicationPush)
			f.remote(t, p)
			f.restart(t, f.db)
			in := domain.MessageInput{SubareaID: f.task.ID, Content: "请推送并创建 PR。"}
			expect := "已变化"
			switch test {
			case "unknown_repo":
				in.Content = "给不存在的仓库建 PR"
				expect = "指定的仓库"
			case "no_target":
				in.SubareaID = ""
				expect = "无法确定"
			case "condition":
				in.Content = "如果测试通过再推送。"
				expect = "条件尚未核实"
			}
			sent := f.message(t, in, key("request"))
			switch test {
			case "revoke":
				f.message(t, domain.MessageInput{SubareaID: f.task.ID, Content: "先别推送，也不要创建 PR。"}, key("cancel"))
				expect = "已撤销"
			case "origin":
				f.runGit(t, f.source, "remote", "set-url", "origin", "https://github.com/fixture/other.git")
			case "branch":
				f.runGit(t, f.source, "switch", "-c", "changed")
			case "expired":
				if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
					q, err := tx.PublicationRequest(f.scope, sent.Message.ID)
					if err != nil {
						return err
					}
					q.ExpiresAt = time.Now().UTC().Add(-time.Minute)
					q.Version++
					return tx.SavePublicationRequest(q)
				}); err != nil {
					t.Fatal(err)
				}
				expect = "已超过 10 分钟"
			case "sealed":
				publicationFile(t, filepath.Join(f.worktree, "work.txt"), "unapproved")
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			f.publicationMessage(t, in.SubareaID, expect)
			if err := f.s.Close(); err != nil {
				t.Fatal(err)
			}
			f.expectWrites(t, "")
			if len(f.p.runs) != 0 {
				t.Fatal("started a model for a publication-only message")
			}
		})
	}
}

func TestPublicationPromptUncertainReceipt(t *testing.T) {
	for _, mode := range []string{"offline", "stale"} {
		t.Run(mode, func(t *testing.T) {
			f := newPublicationFixture(t)
			p := f.preview(t, domain.PublicationPush)
			f.remote(t, p)
			f.write(t, "lose-receipt", "")
			if mode == "stale" {
				f.write(t, "stale.json", publicationRepository(p, "", "", true))
			}
			f.restart(t, offlinePublicationStore{f.db})
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			in := domain.MessageInput{TaskID: f.task.ID, Content: "请直接建 PR"}
			send := func(id string) domain.ID {
				t.Helper()
				msg := f.message(t, in, key(id)).Message
				if err := f.s.RunPublicationRequestForTest(f.ctx, f.scope, msg.ID); err != nil {
					t.Fatal(err)
				}
				return msg.ID
			}
			first := send("request")
			f.publicationMessage(t, f.task.ID, "已确认推送，未确认创建 PR。")
			if got := f.preview(t, ""); got.Status != "uncertain" || got.Action != domain.PublicationCreate || got.PublishedHead != p.Head || got.PullRequest != 0 {
				t.Error("unverified PR presented as confirmed")
			}
			if replay := f.message(t, in, key("request")); replay.Message.ID != first {
				t.Fatal("same key created another request")
			}
			f.expectWrites(t, "push create")
			if got := f.perform(t, domain.PublicationRefresh, "", "unconfirmed"); got.Status != "uncertain" || got.Action != domain.PublicationRefresh {
				t.Error("refresh cleared an unverified PR")
			}
			if got := f.preview(t, ""); got.Status != "uncertain" || got.Action != domain.PublicationCreate {
				t.Error("refresh lost the original operation")
			}
			if send("retry") == first {
				t.Fatal("fresh request reused original message")
			}
			f.expectWrites(t, "push create")
			f.publicationMessage(t, f.task.ID, "上次发布")
			if err := os.Remove(filepath.Join(f.commands, "fail")); err != nil {
				t.Fatal(err)
			}
			verified := f.perform(t, domain.PublicationRefresh, "", "verified")
			if verified.Status != "succeeded" || verified.PullRequest != 42 || verified.PublishedHead != p.Head {
				t.Fatal("refresh did not verify the existing PR")
			}
			send("after-refresh")
			f.publicationMessage(t, f.task.ID, "PR #42")
			f.expectWrites(t, "push create")
		})
	}
}

type offlinePublicationStore struct{ domain.Store }
type offlinePublicationReader struct{ domain.Reader }

func (s offlinePublicationStore) View(ctx context.Context, fn func(domain.Reader) error) error {
	return s.Store.View(ctx, func(r domain.Reader) error { return fn(offlinePublicationReader{r}) })
}
func (offlinePublicationReader) ReadyPublicationRequests(domain.ID) ([]domain.PublicationRequest, error) {
	return nil, nil
}

func checkPublicationGuidance(t *testing.T, run domain.RunRequest, action domain.PublicationAction) {
	t.Helper()
	instructions := readTurn(t, run).Instructions
	if !strings.Contains(instructions, "Do not push, open or merge pull requests yourself.") {
		t.Fatal("负责人缺少禁止自行发布的提示")
	}
	push := strings.Contains(instructions, "The workspace handles the requested push")
	create := strings.Contains(instructions, "The workspace handles pull request creation")
	if push != (action == domain.PublicationPush) || create != (action == domain.PublicationCreate) {
		t.Fatalf("本轮发布提示与用户授权 %q 不符", action)
	}
}

func TestPublicationPromptAdmission(t *testing.T) {
	for _, path := range []string{"chat", "task", "subarea", "owner_choice"} {
		t.Run(path, func(t *testing.T) {
			f := newPublicationFixture(t)
			f.remote(t, f.preview(t, domain.PublicationPush))
			f.restart(t, offlinePublicationStore{f.db})
			owner := f.task.AssigneeMemberID
			var task domain.Task
			var err error
			switch path {
			case "task":
				task, err = f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "修复溢出", Description: "更新表格", Requirement: "完成后请推送并创建 PR", AssigneeMemberID: owner}, key("task"))
			case "subarea":
				task, err = f.s.CreateSubarea(f.ctx, f.scope, domain.SubareaInput{TaskInput: domain.TaskInput{Title: "修复后推送并建 PR", AssigneeMemberID: owner}}, key("subarea"))
			case "owner_choice":
				peer := f.member(t, "审阅", domain.Permanent)
				got := f.message(t, domain.MessageInput{Content: "Fix the build and open a PR.", RecipientMemberIDs: []domain.ID{owner, peer.ID}}, key("choose"))
				if got.Task != nil || got.Decision == nil || got.Decision.Question.Action != domain.ChooseOwner {
					t.Fatal("ambiguous request skipped owner selection")
				}
				option := 0
				if _, err := f.s.AnswerDecision(f.ctx, got.Decision.ID, domain.AnswerInput{Version: got.Decision.Version, OptionIndex: &option}, key("assign")); err != nil {
					t.Fatal(err)
				}
				all, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
				if err != nil || len(all.Items) != 2 {
					t.Fatalf("expected one new task: %v", err)
				}
				for _, item := range all.Items {
					if item.ID != f.task.ID {
						task = item
					}
				}
			case "chat":
				got := f.message(t, domain.MessageInput{Content: "修复按钮溢出，然后推送并创建 PR。", RecipientMemberIDs: []domain.ID{owner}}, key("channel"))
				if got.Task == nil || len(got.Deliveries) != 0 {
					t.Fatal("explicit channel request did not select one task")
				}
				task = *got.Task
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			run := nextRun(t, f.p)
			checkPublicationGuidance(t, run, domain.PublicationCreate)
			if !strings.Contains(run.CWD, "/worktrees/") {
				t.Fatal("ran in the source checkout")
			}
			var completed domain.ID
			waitFor(t, func() bool {
				detail, err := f.s.Task(f.ctx, f.scope, task.ID)
				completed = detail.CompletedAttemptID
				return err == nil && completed != ""
			})
			f.expectWrites(t, "")
			plan, err := f.s.WorktreePublication(f.ctx, f.scope.ProjectID, completed, domain.PublicationPush)
			if err != nil {
				t.Fatal(err)
			}
			f.remote(t, plan)
			f.restart(t, f.db)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			f.publicationMessageAfter(t, task.ID, "PR #42", "created")
			f.expectWrites(t, "push create")
			if got := f.runGit(t, filepath.Join(f.commands, "remote"), "rev-parse", plan.Branch); got != plan.Head {
				t.Fatal("published a different task")
			}
		})
	}
}

func TestPublicationPromptFollowupBindsOwnerInput(t *testing.T) {
	for _, mode := range []string{"queue", "input", "constraint", "rejected", "accepted", "unknown", "sync", "revoked"} {
		t.Run(mode, func(t *testing.T) {
			f := newPublicationFixture(t)
			f.remote(t, f.preview(t, domain.PublicationPush))
			driver := &steerFixtureProvider{testProvider: f.p, inbox: make(chan domain.SteerRequest, 1), receipt: domain.SteerReceipt{Outcome: domain.SteerRejected}}
			switch mode {
			case "accepted":
				driver.receipt = domain.SteerReceipt{Outcome: domain.SteerAccepted, NativeTurnID: fixtureSteerTarget.NativeTurnID}
			case "unknown":
				driver.receipt = domain.SteerReceipt{Outcome: domain.SteerUnknown}
			}
			f.executor = driver
			f.restart(t, offlinePublicationStore{f.db})
			ready := budgetedDiscussionProvider(f.fixture)
			next := func() budgetedDiscussionRun {
				t.Helper()
				waitFor(t, func() bool { return len(ready) > 0 })
				return <-ready
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			title := "修复中文显示"
			if mode == "revoked" {
				title += "后推送"
			}
			task, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: title, AssigneeMemberID: f.task.AssigneeMemberID}, key("initial"))
			if err != nil {
				t.Fatal(err)
			}
			first := next()
			if mode == "revoked" {
				checkPublicationGuidance(t, first.request, domain.PublicationPush)
			} else {
				checkPublicationGuidance(t, first.request, "")
			}
			publicationFile(t, filepath.Join(first.request.CWD, "first.txt"), "previous")
			command := "请推送"
			switch mode {
			case "queue":
				f.message(t, domain.MessageInput{QueueTurnID: first.id.TurnID, Content: command}, key("queue"))
			case "constraint":
				if _, err := f.s.AddWorkInput(f.ctx, f.scope, task.ID, domain.WorkInput{Content: "改用大写", Constraint: command}, key("constraint")); err != nil {
					t.Fatal(err)
				}
			case "input":
				if _, err := f.s.AddWorkInput(f.ctx, f.scope, task.ID, domain.WorkInput{Content: command}, key("input")); err != nil {
					t.Fatal(err)
				}
			case "sync":
				message := f.message(t, domain.MessageInput{Content: command}, key("unbound"))
				if _, err := f.s.SyncMessage(f.ctx, f.scope, message.Message.ID, domain.SyncMessageInput{TaskID: task.ID}, key("sync")); err != nil {
					t.Fatal(err)
				}
			case "revoked":
				f.message(t, domain.MessageInput{SubareaID: task.ID, Content: "先别推送。"}, key("cancel"))
			default:
				driver.active.Store(&first.request)
				sent := f.message(t, domain.MessageInput{Content: command, SteerTurnID: first.id.TurnID}, key("steer"))
				waitFor(t, func() bool {
					done := false
					if err := f.db.View(f.ctx, func(r domain.Reader) error {
						receipt, err := r.MessageSteer(sent.Message.ID)
						done = receipt.State == domain.SteerState(mode)
						return err
					}); err != nil {
						t.Fatal(err)
					}
					return done
				})
			}
			first.finish <- "请创建 PR"
			expected := first.id.AttemptID
			if mode != "accepted" && mode != "unknown" && mode != "revoked" {
				follow := next()
				if mode == "sync" {
					checkPublicationGuidance(t, follow.request, "")
				} else {
					checkPublicationGuidance(t, follow.request, domain.PublicationPush)
				}
				expected = follow.id.AttemptID
				if expected == first.id.AttemptID || follow.id.TaskID != task.ID {
					t.Fatal("missing owner continuation")
				}
				inputs, err := f.s.WorkInputs(f.ctx, f.scope, task.ID, domain.PageQuery{})
				if err != nil || len(inputs.Items) != 1 {
					t.Fatalf("queued input: %v", err)
				}
				confirm := domain.ToolConfirmWorkInputArgs{ToolWrite: domain.ToolWrite{IdempotencyKey: "confirm"}, WorkInputID: inputs.Items[0].ID}
				if _, err := f.s.CallMemberTool(f.ctx, follow.id, domain.MemberCall{Name: domain.ToolConfirmWorkInput, Input: confirm, PayloadSHA256: key("confirm").PayloadSHA256}); err != nil {
					t.Fatal(err)
				}
				publicationFile(t, filepath.Join(follow.request.CWD, "next.txt"), "current")
				follow.finish <- "done"
			}
			waitFor(t, func() bool {
				current, err := f.s.Task(f.ctx, f.scope, task.ID)
				return err == nil && current.CompletedAttemptID == expected
			})
			f.expectWrites(t, "")
			if mode == "unknown" || mode == "revoked" || mode == "sync" {
				if err := f.db.View(f.ctx, func(r domain.Reader) error {
					_, err := r.ActivePublicationRequest(f.scope, task.ID)
					if !errors.Is(err, domain.NotFound) {
						t.Fatalf("untrusted or revoked publication remained active: %v", err)
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				return
			}
			plan, err := f.s.WorktreePublication(f.ctx, f.scope.ProjectID, expected, domain.PublicationPush)
			if err != nil {
				t.Fatal(err)
			}
			f.remote(t, plan)
			f.restart(t, f.db)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			f.publicationMessage(t, task.ID, plan.Head[:12])
			f.expectWrites(t, "push")
			if got := f.runGit(t, filepath.Join(f.commands, "remote"), "rev-parse", plan.Branch); got != plan.Head {
				t.Fatal("published the earlier result")
			}
		})
	}
}

func TestPublicationPromptRetryNeedsNewInstruction(t *testing.T) {
	f := newPublicationFixture(t)
	f.remote(t, f.preview(t, domain.PublicationPush))
	f.restart(t, f.db)
	task, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "修复后推送并建 PR", AssigneeMemberID: f.task.AssigneeMemberID}, key("replay-task"))
	if err != nil {
		t.Fatal(err)
	}
	first, err := f.s.StartAttempt(f.ctx, f.scope, task.ID, domain.AttemptInput{}, key("first"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CancelAttempt(f.ctx, f.scope.ProjectID, first.ID, key("stop")); err != nil {
		t.Fatal(err)
	}
	retry, err := f.s.StartAttempt(f.ctx, f.scope, task.ID, domain.AttemptInput{}, key("retry"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		active, err := f.s.Task(f.ctx, f.scope, task.ID)
		return err == nil && active.CompletedAttemptID == retry.ID
	})
	f.publicationMessage(t, task.ID, "已撤销")
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	f.expectWrites(t, "")
}

func TestPublicationPromptUnboundProject(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "执行人", domain.Permanent)
	task, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "修复后推送", AssigneeMemberID: owner.ID}, key("task"))
	if err != nil {
		t.Fatal(err)
	}
	publicationFixture{fixture: f}.publicationMessage(t, task.ID, "没有绑定")
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		_, err := r.ActivePublicationRequest(f.scope, task.ID)
		if !errors.Is(err, domain.NotFound) {
			t.Fatalf("unbound request can publish: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPublicationPromptReplyRevokesOriginalRequest(t *testing.T) {
	for _, mode := range []string{"assigned", "choosing"} {
		t.Run(mode, func(t *testing.T) {
			f := newPublicationFixture(t)
			f.remote(t, f.preview(t, domain.PublicationPush))
			f.restart(t, f.db)
			owners := []domain.ID{f.task.AssigneeMemberID}
			if mode == "choosing" {
				owners = append(owners, f.member(t, "候选人", domain.Permanent).ID)
			}
			source := f.message(t, domain.MessageInput{Content: "修复登录后推送", RecipientMemberIDs: owners}, key("request"))
			f.message(t, domain.MessageInput{ReplyToMessageID: source.Message.ID, Content: "我改变主意了，先别推送。"}, key("withdraw"))
			if mode == "choosing" {
				if source.Decision == nil || source.Decision.Question.Action != domain.ChooseOwner {
					t.Fatal("missing owner choice")
				}
				choice := 0
				if _, err := f.s.AnswerDecision(f.ctx, source.Decision.ID, domain.AnswerInput{Version: source.Decision.Version, OptionIndex: &choice}, key("choose")); err != nil {
					t.Fatal(err)
				}
			}
			all, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(all.Items) != 2 {
				t.Fatalf("expected exactly one new task: %v", err)
			}
			var task domain.ID
			for _, item := range all.Items {
				if item.ID != f.task.ID {
					task = item.ID
				}
			}
			if err := f.db.View(f.ctx, func(r domain.Reader) error {
				q, err := r.PublicationRequest(f.scope, source.Message.ID)
				if err != nil || q.State != domain.PublicationSettled || !strings.Contains(q.Result, "已撤销") {
					t.Fatalf("reply did not revoke the original request: %v", err)
				}
				if _, err := r.ActivePublicationRequest(f.scope, task); !errors.Is(err, domain.NotFound) {
					t.Fatalf("owner choice restored a revoked grant: %v", err)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool {
				current, err := f.s.Task(f.ctx, f.scope, task)
				return err == nil && current.CompletedAttemptID != ""
			})
			if err := f.s.Close(); err != nil {
				t.Fatal(err)
			}
			f.expectWrites(t, "")
		})
	}
}

func TestPublicationPromptExecutorSwitchWithdrawsPriorRequest(t *testing.T) {
	for _, action := range []domain.ExecutorSwitchAction{domain.SwitchWait, domain.SwitchForce} {
		t.Run(string(action), func(t *testing.T) {
			f := newPublicationFixture(t)
			f.remote(t, f.preview(t, domain.PublicationPush))
			f.executor = switchProvider{f.p}
			f.restart(t, f.db)
			ready := budgetedDiscussionProvider(f.fixture)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			task, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "修复登录后推送", AssigneeMemberID: f.task.AssigneeMemberID}, key("switchable"))
			if err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool { return len(ready) > 0 })
			before := <-ready
			checkPublicationGuidance(t, before.request, domain.PublicationPush)
			publicationFile(t, filepath.Join(before.request.CWD, "draft.txt"), "retained")
			target := domain.BotModel{ProviderID: "other", Model: "pro", ThinkingLevel: "high"}
			in := domain.ExecutorSwitchInput{TurnID: before.id.TurnID, Action: action, Target: &target}
			if _, err := f.s.SwitchTaskExecutor(f.ctx, f.scope, task.ID, in, key("switch")); err != nil {
				t.Fatal(err)
			}
			before.finish <- "原负责人已完成"
			waitFor(t, func() bool { return len(ready) > 0 })
			after := <-ready
			checkPublicationGuidance(t, after.request, "")
			if after.request.ProviderID != "other" || after.id.AttemptID == before.id.AttemptID {
				t.Fatal("executor did not change")
			}
			if draft, err := os.ReadFile(filepath.Join(after.request.CWD, "draft.txt")); err != nil || string(draft) != "retained" {
				t.Fatal("lost prior work")
			}
			after.finish <- "完成"
			waitFor(t, func() bool {
				current, err := f.s.Task(f.ctx, f.scope, task.ID)
				return err == nil && current.CompletedAttemptID == after.id.AttemptID
			})
			f.publicationMessage(t, task.ID, "已撤销")
			if err := f.s.Close(); err != nil {
				t.Fatal(err)
			}
			f.expectWrites(t, "")
		})
	}
}
