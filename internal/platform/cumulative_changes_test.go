package platform_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

func recordApplicationState(t *testing.T, f *answerWorkspace, id domain.ID, revision string, state domain.WorktreeApplicationState) {
	t.Helper()
	payload, err := json.Marshal(domain.WorktreeApplication{
		Revision: revision, State: state, Branch: "refs/heads/work/recorded",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.InsertAudit(domain.AuditEvent{ID: domain.ID(state), Scope: f.scope, ActorID: domain.LocalUser,
			Type: "worktree_application", EntityType: "worktree", EntityID: id, Payload: payload, CreatedAt: time.Now().UTC()})
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCumulativeWorktreeChanges(t *testing.T) {
	for _, mode := range []string{"unchanged", "overwrite", "delete", "already_applied", "discard", "collision"} {
		t.Run(mode, func(t *testing.T) {
			f := newAnswerWorkspace(t, false)
			f.git(t, "config", "--local", "user.name", "Test")
			f.git(t, "config", "--local", "user.email", "test@example.invalid")
			write := func(dir, name, value string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
					t.Fatal(err)
				}
			}
			first := f.next(t)
			write(first.request.CWD, "first.txt", "提问前的内容\n")
			q := f.ask(t, first, "继续处理吗？")
			f.complete(t, first)
			project := "/api/v1/projects/" + string(f.scope.ProjectID)
			changes := func(query string) []domain.RunChanges {
				t.Helper()
				res := libraryRequest(t, libraryAPI(t, f.fixture), "GET", project+"/changes"+query, "", "", nil)
				return libraryResponse[domain.Page[domain.RunChanges]](t, res, http.StatusOK).Items
			}
			var direct domain.WorktreeApplicationState
			var directBranch string
			original := func() domain.RunChanges {
				t.Helper()
				items := changes("?message_ids=" + string(q.SourceMessageID) + "&channel_id=" + string(f.scope.ChannelID))
				if len(items) != 1 || items[0].AttemptID != first.identity.AttemptID || items[0].Application != direct || items[0].Branch != directBranch {
					t.Fatalf("首轮工作树合入状态不符 %+v", items)
				}
				return items[0]
			}
			if mode == "already_applied" {
				prior := original()
				direct, directBranch = domain.WorktreeApplicationApplied, "work/recorded"
				recordApplicationState(t, f, prior.AttemptID, prior.Revision, direct)
			}
			if mode == "discard" {
				preview, err := f.s.WorktreeDiscardPreview(f.ctx, f.scope.ProjectID, first.identity.AttemptID)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.s.DiscardWorktree(f.ctx, f.scope.ProjectID, first.identity.AttemptID, domain.WorktreeDiscardInput{
					Revision: preview.Revision, Confirmation: preview.Confirmation}, key("discard first")); err != nil {
					t.Fatal(err)
				}
			}
			f.answer(t, q)
			f.answer(t, q)
			last := f.next(t)
			switch mode {
			case "overwrite":
				write(last.request.CWD, "first.txt", "只保留新内容\n")
			case "delete":
				more := f.ask(t, last, "还需要调整吗？")
				f.complete(t, last)
				f.answer(t, more)
				last = f.next(t)
				if err := os.Remove(filepath.Join(last.request.CWD, "first.txt")); err != nil {
					t.Fatal(err)
				}
				write(last.request.CWD, "last.txt", "新增\n")
			case "discard", "already_applied":
				write(last.request.CWD, "last.txt", "独立修改\n")
			}
			f.complete(t, last)
			if original().Continuation != nil {
				t.Fatal("用户合入前不应出现续办合入记录")
			}
			id := last.identity.AttemptID
			review, err := f.s.WorktreeReview(f.ctx, f.scope.ProjectID, id, domain.WorktreeReviewQuery{})
			if err != nil || !review.ApplyAllowed {
				t.Fatalf("无法手动合入续办工作树 %v", err)
			}
			branch := f.git(t, "branch", "--show-current")
			in := domain.WorktreeApplyInput{Revision: review.Revision}
			if mode == "unchanged" {
				recordApplicationState(t, f, id, review.Revision, domain.WorktreeApplicationConfirmed)
				if dst := original().Continuation; dst == nil || dst.Application != domain.WorktreeApplicationConfirmed {
					t.Fatalf("待核对的续办合入状态不符 %+v", dst)
				}
				recordApplicationState(t, f, id, review.Revision, domain.WorktreeApplicationUnapplied)
				if original().Continuation != nil {
					t.Fatal("不能回退到已失效的合入确认")
				}
				branch = "review/continued"
				in.Mode, in.NewBranch = domain.WorktreeApplyNewBranch, branch
			}
			apply := func() int {
				return libraryRequest(t, libraryAPI(t, f.fixture), "POST", project+"/attempts/"+string(id)+"/apply-worktree", "apply", "", in).Code
			}
			if mode == "collision" {
				write(f.root, "first.txt", "本地草稿\n")
				if apply() != http.StatusConflict || original().Continuation != nil {
					t.Fatal("目标冲突时不应标记合入")
				}
				if data, err := os.ReadFile(filepath.Join(f.root, "first.txt")); err != nil || string(data) != "本地草稿\n" {
					t.Fatal("本地草稿已改变")
				}
				return
			}
			if mode == "overwrite" {
				if err := f.s.Close(); err != nil {
					t.Fatal(err)
				}
				receipts := &worktreeReceiptStore{Store: f.db}
				service, err := platform.New(f.serviceConfig, receipts, f.executor)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = service.Close() })
				f.s = service
				receipts.fail.Store(worktreeLostAppliedReceipt)
				if code := apply(); code != http.StatusServiceUnavailable || f.git(t, "rev-list", "--count", branch) != "2" {
					t.Fatalf("未复现 Git 已写入但合入回执丢失，HTTP %d", code)
				}
				if dst := original().Continuation; dst == nil || dst.Application != domain.WorktreeApplicationConfirmed || dst.Branch != branch {
					t.Fatalf("丢失回执时只能显示待核对 %+v", dst)
				}
			}
			if a, b := apply(), apply(); a != http.StatusOK || b != http.StatusOK || f.git(t, "rev-list", "--count", branch) != "2" {
				t.Fatalf("重复合入应只新增一次提交，HTTP %d %d", a, b)
			}
			if _, err := f.s.ReleaseWorktree(f.ctx, f.scope.ProjectID, id, key("release continued")); err != nil {
				t.Fatal(err)
			}
			reopenFixture(t, &f.fixture)
			prior := original()
			rows := changes("?task_id=" + string(f.task.ID))
			if mode == "discard" || mode == "already_applied" {
				if prior.Continuation != nil || len(rows) != 2 || rows[0].Application != domain.WorktreeApplicationApplied {
					t.Fatalf("跳过的工作树不能继承另一次合入 %+v", rows)
				}
				return
			}
			dst := prior.Continuation
			if dst == nil || dst.AttemptID != id || dst.Application != domain.WorktreeApplicationApplied || dst.Branch != branch {
				t.Fatalf("缺少续办工作树的合入去向，预期 %s，实际 %+v", branch, dst)
			}
			if mode == "unchanged" {
				if len(rows) != 1 || rows[0].Continuation == nil || f.git(t, "show", branch+":first.txt") != "提问前的内容" {
					t.Fatal("无新编辑的续办不应增加文件记录")
				}
				verifyChangesBrowser(t, f.s, "cumulative-changes")
			} else {
				if len(rows) != 2 || rows[0].AttemptID != id || rows[0].Application != domain.WorktreeApplicationApplied ||
					rows[0].Branch != branch || rows[0].Continuation != nil || rows[1].Continuation == nil {
					t.Fatalf("续办增量与累计合入记录不符 %+v", rows)
				}
				if mode == "overwrite" && f.git(t, "show", "HEAD:first.txt") != "只保留新内容" ||
					mode == "delete" && f.git(t, "ls-tree", "--name-only", "HEAD") != "last.txt" {
					t.Fatal("最终提交包含不应保留的首轮内容")
				}
			}
			other := libraryRequest(t, libraryAPI(t, f.fixture), "GET", "/api/v1/projects/other/changes?message_ids="+string(q.SourceMessageID), "", "", nil)
			if len(libraryResponse[domain.Page[domain.RunChanges]](t, other, http.StatusOK).Items) != 0 {
				t.Fatal("不应跨项目返回合入结果")
			}
			if len(changes("?channel_id=other")) != 0 || len(changes("?task_id=other")) != 0 {
				t.Fatal("不应跨频道或任务返回合入结果")
			}
			archived := true
			if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Archived: &archived}, key("archive after apply")); err != nil || len(changes("")) != 0 {
				t.Fatalf("归档后不应继续显示合入记录 %v", err)
			}
		})
	}
}
