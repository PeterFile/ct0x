package platform_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestParallelEditsBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_CHANGES_E2E") != "1" {
		t.Skip("设置 AW_RUN_CHANGES_E2E=1 运行并行修改与合回验证")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := answerWorkspace{root: root}
	repo.git(t, "init", "-q")
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("原始标题\n"), 0600); err != nil {
		t.Fatal(err)
	}
	repo.git(t, "add", "note.txt")
	repo.git(t, "commit", "-qm", "base")
	draft := filepath.Join(root, "draft.txt")
	if err := os.WriteFile(draft, []byte("用户草稿"), 0600); err != nil {
		t.Fatal(err)
	}
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	f.serviceConfig.MaxActive = 3
	reopenFixture(t, &f)
	admin := f.member(t, "小周", domain.Permanent)
	setChatDefault(t, f, admin.ID, "default")
	edits := map[domain.ID]string{
		f.member(t, "小李", domain.Permanent).ID: "甲方文案",
		f.member(t, "小陈", domain.Permanent).ID: "乙方文案",
	}
	written := make(chan string, 2)
	finish := make(chan struct{})
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		result := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return result, err
		}
		who, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return result, err
		}
		if who.MemberID == admin.ID {
			draftBody, readErr := os.ReadFile(filepath.Join(req.CWD, "draft.txt"))
			if req.CWD == root || who.TaskID != "" || readErr != nil || string(draftBody) != "用户草稿" {
				t.Error("并行期间主频道没有使用包含当前草稿的独立项目副本")
			}
			var first string
			for range edits {
				select {
				case dir := <-written:
					if first == dir {
						t.Error("两个子区使用同一目录")
					}
					first = dir
				case <-ctx.Done():
					return result, ctx.Err()
				}
			}
			close(finish)
			result.Text = "两份修改都在独立工作树中。"
		} else {
			text := edits[who.MemberID]
			if text == "" || who.TaskID == "" || req.CWD == root || req.CWD == "" {
				t.Error("子区负责人或工作副本错误")
				return result, domain.Invalid
			}
			if _, err := os.Stat(filepath.Join(req.CWD, "draft.txt")); !errors.Is(err, os.ErrNotExist) {
				t.Error("子区副本带入了用户草稿")
			}
			if err := os.WriteFile(filepath.Join(req.CWD, "note.txt"), []byte(text+"\n"), 0600); err != nil {
				return result, err
			}
			written <- req.CWD
			select {
			case <-finish:
			case <-ctx.Done():
				return result, ctx.Err()
			}
			result.Text = "已更新为" + text + "。"
		}
		end := time.Now().UTC()
		result.FinishedAt = &end
		return result, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_CHANGES_EVIDENCE"), "parallel-edits")
	if repo.git(t, "rev-list", "--count", "HEAD") != "2" || repo.git(t, "show", "HEAD:note.txt") != "甲方文案" ||
		repo.git(t, "status", "--porcelain") != "?? draft.txt" {
		t.Fatal("三方合回没有只提交甲方修改")
	}
	if data, err := os.ReadFile(draft); err != nil || string(data) != "用户草稿" {
		t.Fatal("合回后用户草稿发生变化")
	}
}
