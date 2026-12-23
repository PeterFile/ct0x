package store

import (
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func insertActivityTurn(
	t *testing.T,
	tx domain.Transaction,
	f testFixture,
	taskID domain.ID,
	turnID domain.ID,
	memberID domain.ID,
	state domain.RunState,
	replyMessageID domain.ID,
	reason string,
	receipt *domain.ExecutionReceipt,
	at time.Time,
) {
	t.Helper()
	trigger, err := tx.InsertMessage(domain.Message{
		ID:         "trigger-" + turnID,
		Scope:      f.scope,
		SenderID:   domain.LocalUser,
		SourceKind: domain.SourceUser,
		Content:    "触发 " + string(turnID),
		CreatedAt:  at,
	})
	requireOK(t, err)
	requireOK(t, tx.InsertDelivery(domain.Delivery{
		ID:                "del-" + turnID,
		Scope:             f.scope,
		MessageID:         trigger.ID,
		RecipientMemberID: memberID,
		State:             domain.DeliveryAccepted,
		CreatedAt:         at,
	}))
	requireOK(t, tx.SaveWakeup(domain.Wakeup{
		ID:         "wake-" + turnID,
		Scope:      f.scope,
		DeliveryID: "del-" + turnID,
		MemberID:   memberID,
		TaskID:     taskID,
		Reason:     "delivery",
		State:      domain.WakeupSettled,
		CreatedAt:  at,
		UpdatedAt:  at,
	}))
	requireOK(t, tx.InsertTurn(domain.Turn{
		ID:             turnID,
		Scope:          f.scope,
		MemberID:       memberID,
		TaskID:         taskID,
		DeliveryID:     "del-" + turnID,
		WakeupID:       "wake-" + turnID,
		ClaimToken:     string(turnID),
		State:          state,
		ReplyMessageID: replyMessageID,
		Reason:         reason,
		Receipt:        receipt,
		CreatedAt:      at,
		UpdatedAt:      at.Add(time.Second),
	}))
}

func findTaskEventByRun(t *testing.T, events []domain.TaskEvent, kind string, runID domain.ID) domain.TaskEvent {
	t.Helper()
	for _, ev := range events {
		if ev.Kind == kind && ev.Run == runID {
			return ev
		}
	}
	t.Fatalf("missing event kind=%q run=%q in %+v", kind, runID, events)
	return domain.TaskEvent{}
}

func TestTaskActivityUnknownRunSummary(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	s := f.scope
	base := f.at

	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, id := range []domain.ID{"t-msg", "t-files", "t-reason"} {
			requireOK(t, tx.SaveTask(domain.Task{
				ID:        id,
				ProjectID: s.ProjectID,
				ChannelID: s.ChannelID,
				TaskInput: domain.TaskInput{Title: string(id), Kind: domain.CodingTask},
				Revision:  1,
				Status:    domain.TaskOpen,
				CreatedAt: base,
			}))
		}

		visibleEarly, err := tx.InsertMessage(domain.Message{
			ID: "u-early", Scope: s, TaskID: "t-msg", SenderID: "owner", SourceKind: domain.SourceMember,
			Content: "已搭建游戏画布骨架", CreatedAt: base.Add(time.Second),
		})
		requireOK(t, err)
		visibleLatest, err := tx.InsertMessage(domain.Message{
			ID: "u-latest", Scope: s, TaskID: "t-msg", SenderID: "owner", SourceKind: domain.SourceMember,
			Content: "已完成移动端触控物理碰撞与计分板", CreatedAt: base.Add(2 * time.Second),
		})
		requireOK(t, err)
		hiddenBg, err := tx.InsertMessage(domain.Message{
			ID: "u-bg", Scope: s, TaskID: "t-msg", SenderID: "owner", SourceKind: domain.SourceMember,
			Background: true, Content: "后台内部调试日志不应暴露", CreatedAt: base.Add(3 * time.Second),
		})
		requireOK(t, err)
		otherMemberMsg, err := tx.InsertMessage(domain.Message{
			ID: "u-other", Scope: s, TaskID: "t-msg", SenderID: "worker", SourceKind: domain.SourceMember,
			Content: "其他成员发言不应串入", CreatedAt: base.Add(4 * time.Second),
		})
		requireOK(t, err)

		insertActivityTurn(t, tx, f, "t-msg", "turn-u-msg", "owner", domain.RunUnknown, "", "等待终态确认", nil, base.Add(5*time.Second))
		for i, msg := range []domain.Message{visibleEarly, visibleLatest, hiddenBg, otherMemberMsg} {
			actor := msg.SenderID
			requireOK(t, tx.InsertAudit(domain.AuditEvent{
				ID:         domain.ID("ae-u-" + string(rune('1'+i))),
				Scope:      s,
				ActorID:    actor,
				EntityType: "turn",
				EntityID:   "turn-u-msg",
				Type:       "run_message",
				Payload:    []byte(asJSON(map[string]domain.ID{"message_id": msg.ID})),
				CreatedAt:  base.Add(time.Duration(6+i) * time.Second),
			}))
		}
		requireOK(t, tx.InsertRunChanges(domain.RunChanges{
			Scope: s, RunID: "turn-u-msg", MemberID: "owner", Source: "worktree", Revision: "r1",
			Files: []domain.FileChange{
				{WorktreeDiffFile: domain.WorktreeDiffFile{Key: "a.ts", Type: "modify", Path: "a.ts"}},
				{WorktreeDiffFile: domain.WorktreeDiffFile{Key: "b.ts", Type: "add", Path: "b.ts"}},
			},
			CreatedAt: base.Add(10 * time.Second),
		}))

		insertActivityTurn(t, tx, f, "t-files", "turn-u-files", "owner", domain.RunUnknown, "", "", nil, base.Add(11*time.Second))
		requireOK(t, tx.InsertRunChanges(domain.RunChanges{
			Scope: s, RunID: "turn-u-files", MemberID: "owner", Source: "worktree", Revision: "r2",
			Files: []domain.FileChange{
				{WorktreeDiffFile: domain.WorktreeDiffFile{Key: "c.ts", Type: "add", Path: "c.ts"}},
				{WorktreeDiffFile: domain.WorktreeDiffFile{Key: "d.ts", Type: "modify", Path: "d.ts"}},
				{WorktreeDiffFile: domain.WorktreeDiffFile{Key: "e.ts", Type: "modify", Path: "e.ts"}},
			},
			CreatedAt: base.Add(12 * time.Second),
		}))

		insertActivityTurn(t, tx, f, "t-reason", "turn-u-reason", "owner", domain.RunUnknown, "", "进程脱离监管等待核对", nil, base.Add(13*time.Second))
		return nil
	}))

	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		eventsMsg, err := r.TaskActivity(s, "t-msg")
		requireOK(t, err)
		gotMsg := findTaskEventByRun(t, eventsMsg, "unknown", "turn-u-msg")
		if gotMsg.Body != "已完成移动端触控物理碰撞与计分板（含 2 份文件变更）" {
			t.Fatalf("unknown with visible run_message + files = %q", gotMsg.Body)
		}

		eventsFiles, err := r.TaskActivity(s, "t-files")
		requireOK(t, err)
		gotFiles := findTaskEventByRun(t, eventsFiles, "unknown", "turn-u-files")
		if gotFiles.Body != "本轮已产生 3 份文件变更，等待核对终态" {
			t.Fatalf("unknown with files only = %q", gotFiles.Body)
		}

		eventsReason, err := r.TaskActivity(s, "t-reason")
		requireOK(t, err)
		gotReason := findTaskEventByRun(t, eventsReason, "unknown", "turn-u-reason")
		if gotReason.Body != "进程脱离监管等待核对" {
			t.Fatalf("unknown with safe reason fallback = %q", gotReason.Body)
		}
		return nil
	}))
}

func TestTaskActivityFailureReasonsAndSanitization(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	s := f.scope
	base := f.at

	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		requireOK(t, tx.SaveTask(domain.Task{
			ID:        "t-fail",
			ProjectID: s.ProjectID,
			ChannelID: s.ChannelID,
			TaskInput: domain.TaskInput{Title: "验收修复", Kind: domain.CodingTask},
			Revision:  1,
			Status:    domain.TaskOpen,
			CreatedAt: base,
		}))

		insertActivityTurn(t, tx, f, "t-fail", "turn-cn-reason", "owner", domain.RunFailed, "",
			"浏览器验收未通过：移动端触控跳跃事件无响应", nil, base.Add(time.Second))
		insertActivityTurn(t, tx, f, "t-fail", "turn-timeout", "owner", domain.RunFailed, "",
			"context deadline exceeded: TIMEOUT at /var/run/worker", nil, base.Add(2*time.Second))
		insertActivityTurn(t, tx, f, "t-fail", "turn-perm", "owner", domain.RunNotStarted, "",
			"Permission denied when opening workspace", nil, base.Add(3*time.Second))
		insertActivityTurn(t, tx, f, "t-fail", "turn-budget", "owner", domain.RunFailed, "",
			"超出本月预算上限", nil, base.Add(4*time.Second))
		insertActivityTurn(t, tx, f, "t-fail", "turn-conn", "owner", domain.RunFailed, "",
			"上游服务连接中断", nil, base.Add(5*time.Second))

		reconciledMsg, err := tx.InsertMessage(domain.Message{
			ID: "fail-run-msg", Scope: s, TaskID: "t-fail", SenderID: "owner", SourceKind: domain.SourceMember,
			Content: "构建失败：缺少音频精灵图资源", CreatedAt: base.Add(6 * time.Second),
		})
		requireOK(t, err)
		insertActivityTurn(t, tx, f, "t-fail", "turn-reconciled-msg", "owner", domain.RunFailedReconciled, "",
			"已核对执行记录", &domain.ExecutionReceipt{State: domain.RunFailed, Reason: "回执次要原因"}, base.Add(7*time.Second))
		requireOK(t, tx.InsertAudit(domain.AuditEvent{
			ID:         "ae-fail-msg",
			Scope:      s,
			ActorID:    "owner",
			EntityType: "turn",
			EntityID:   "turn-reconciled-msg",
			Type:       "run_message",
			Payload:    []byte(asJSON(map[string]domain.ID{"message_id": reconciledMsg.ID})),
			CreatedAt:  base.Add(8 * time.Second),
		}))

		insertActivityTurn(t, tx, f, "t-fail", "turn-reconciled-receipt", "owner", domain.RunFailedReconciled, "",
			"已核对执行记录", &domain.ExecutionReceipt{State: domain.RunFailed, Reason: "断言失败：首帧渲染耗时超过阈值"}, base.Add(9*time.Second))

		insertActivityTurn(t, tx, f, "t-fail", "turn-leak-unix", "owner", domain.RunFailed, "",
			"open /Users/secret/repo/main.go: ENOENT", nil, base.Add(10*time.Second))
		insertActivityTurn(t, tx, f, "t-fail", "turn-leak-win", "owner", domain.RunFailed, "",
			`C:\Users\secret\app.exe exited with 1`, nil, base.Add(11*time.Second))
		insertActivityTurn(t, tx, f, "t-fail", "turn-leak-multiline", "owner", domain.RunAbortedAfterCrash, "",
			"panic: nil pointer\ngoroutine 1 [running]:", nil, base.Add(12*time.Second))
		requireOK(t, tx.InsertRunChanges(domain.RunChanges{
			Scope: s, RunID: "turn-leak-multiline", MemberID: "owner", Source: "worktree", Revision: "r-crash",
			Files: []domain.FileChange{
				{WorktreeDiffFile: domain.WorktreeDiffFile{Key: "game.ts", Type: "modify", Path: "game.ts"}},
			},
			CreatedAt: base.Add(13 * time.Second),
		}))
		return nil
	}))

	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		events, err := r.TaskActivity(s, "t-fail")
		requireOK(t, err)

		cases := []struct {
			kind string
			run  domain.ID
			want string
		}{
			{"failed", "turn-cn-reason", "浏览器验收未通过：移动端触控跳跃事件无响应"},
			{"failed", "turn-timeout", "执行超时"},
			{"not_started", "turn-perm", "执行权限不足"},
			{"failed", "turn-budget", "执行预算不足"},
			{"failed", "turn-conn", "连接异常"},
			{"failed_reconciled", "turn-reconciled-msg", "构建失败：缺少音频精灵图资源"},
			{"failed_reconciled", "turn-reconciled-receipt", "断言失败：首帧渲染耗时超过阈值"},
			{"failed", "turn-leak-unix", ""},
			{"failed", "turn-leak-win", ""},
			{"aborted_after_crash", "turn-leak-multiline", "本轮中断前已修改 1 份文件"},
		}
		for _, tc := range cases {
			ev := findTaskEventByRun(t, events, tc.kind, tc.run)
			if ev.Body != tc.want {
				t.Fatalf("run %s (%s): got %q, want %q", tc.run, tc.kind, ev.Body, tc.want)
			}
		}
		return nil
	}))
}

func TestTaskActivitySucceededRunExcerpt(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	s := f.scope
	base := f.at
	longReply := strings.Repeat("浪", 400)

	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		requireOK(t, tx.SaveTask(domain.Task{
			ID:        "t-ok",
			ProjectID: s.ProjectID,
			ChannelID: s.ChannelID,
			TaskInput: domain.TaskInput{Title: "设计评审", Kind: domain.CodingTask},
			Revision:  1,
			Status:    domain.TaskOpen,
			CreatedAt: base,
		}))

		reply, err := tx.InsertMessage(domain.Message{
			ID: "ok-reply", Scope: s, TaskID: "t-ok", SenderID: "worker", SourceKind: domain.SourceMember,
			Content: "已完成冲浪小游戏玩法设计与像素风角色方案", CreatedAt: base.Add(time.Second),
		})
		requireOK(t, err)
		insertActivityTurn(t, tx, f, "t-ok", "turn-ok-reply", "worker", domain.RunSucceeded, reply.ID, "", nil, base.Add(2*time.Second))

		longMsg, err := tx.InsertMessage(domain.Message{
			ID: "ok-long", Scope: s, TaskID: "t-ok", SenderID: "worker", SourceKind: domain.SourceMember,
			Content: "  " + longReply + "  ", CreatedAt: base.Add(3 * time.Second),
		})
		requireOK(t, err)
		insertActivityTurn(t, tx, f, "t-ok", "turn-ok-long", "worker", domain.RunSucceeded, longMsg.ID, "", nil, base.Add(4*time.Second))

		bgReply, err := tx.InsertMessage(domain.Message{
			ID: "ok-bg", Scope: s, TaskID: "t-ok", SenderID: "worker", SourceKind: domain.SourceMember,
			Background: true, Content: "不可见后台回复", CreatedAt: base.Add(5 * time.Second),
		})
		requireOK(t, err)
		insertActivityTurn(t, tx, f, "t-ok", "turn-ok-bg-files", "worker", domain.RunSucceeded, bgReply.ID, "", nil, base.Add(6*time.Second))
		requireOK(t, tx.InsertRunChanges(domain.RunChanges{
			Scope: s, RunID: "turn-ok-bg-files", MemberID: "worker", Source: "worktree", Revision: "r-ok",
			Files: []domain.FileChange{
				{WorktreeDiffFile: domain.WorktreeDiffFile{Key: "design.md", Type: "add", Path: "design.md"}},
				{WorktreeDiffFile: domain.WorktreeDiffFile{Key: "sprite.svg", Type: "add", Path: "sprite.svg"}},
			},
			CreatedAt: base.Add(7 * time.Second),
		}))
		return nil
	}))

	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		events, err := r.TaskActivity(s, "t-ok")
		requireOK(t, err)

		gotReply := findTaskEventByRun(t, events, "succeeded", "turn-ok-reply")
		if gotReply.Body != "已完成冲浪小游戏玩法设计与像素风角色方案" {
			t.Fatalf("succeeded reply = %q", gotReply.Body)
		}

		gotLong := findTaskEventByRun(t, events, "succeeded", "turn-ok-long")
		wantLong := strings.Repeat("浪", 360) + "…"
		if gotLong.Body != wantLong {
			t.Fatalf("succeeded long reply len=%d, want 360+ellipsis", len([]rune(gotLong.Body)))
		}

		gotBgFiles := findTaskEventByRun(t, events, "succeeded", "turn-ok-bg-files")
		if gotBgFiles.Body != "已产出 2 份文件变更" {
			t.Fatalf("succeeded background reply should fallback to file count, got %q", gotBgFiles.Body)
		}
		return nil
	}))
}
