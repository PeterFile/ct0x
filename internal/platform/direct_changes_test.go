package platform_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func directProjectRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestChatProjectChanges(t *testing.T) {
	root := directProjectRoot(t)
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false", "-c", "user.name=test", "-c", "user.email=test@example.invalid"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v", out, err)
		}
		return string(out)
	}
	write := func(file, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	write("copy.txt", "base\nold\n")
	git("add", "copy.txt")
	git("commit", "-qm", "base")
	write("copy.txt", "draft\nold\n")
	write("other.txt", "private\n")
	write(".env", "TOKEN=old\n")
	if err := os.Symlink("other.txt", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	worker := f.member(t, "执行成员", domain.Permanent)
	finish := make(chan struct{})
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "direct"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		select {
		case <-ctx.Done():
			return domain.ExecutionReceipt{}, ctx.Err()
		case <-finish:
		}
		done := time.Now().UTC()
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &done, NativeSessionID: "direct", Text: "已更新"}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	msg := f.message(t, domain.MessageInput{Content: "改文案", RecipientMemberIDs: []domain.ID{worker.ID}}, key("direct-edit"))
	req := nextRun(t, f.p)
	if req.CWD != root {
		t.Fatalf("主频道没有进入当前项目，工作目录为 %s", filepath.Base(req.CWD))
	}
	write("copy.txt", "draft\nnew\nconcurrent\n")
	write(".env", "TOKEN=new\n")
	close(finish)
	var row domain.RunChanges
	waitFor(t, func() bool {
		rows, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{})
		if err != nil {
			t.Fatal(err)
		}
		if len(rows.Items) != 1 {
			return false
		}
		row = rows.Items[0]
		return true
	})
	if row.TaskID != "" || row.AttemptID != "" || row.TriggerMessageID != msg.Message.ID || row.ReplyMessageID == "" || row.MemberID != worker.ID || row.Attribution != "observed" || len(row.Files) != 1 {
		t.Fatalf("错误的聊天变更来源 %+v", row)
	}
	file := row.Files[0]
	if file.Path != "copy.txt" || file.Preexisting == nil || !*file.Preexisting || file.Attribution != "observed" || file.Additions != 2 || file.Deletions != 1 {
		t.Fatalf("没有区分原有草稿和运行期间的修改 %+v", file)
	}
	patch, err := f.s.ChangeFile(f.ctx, f.scope.ProjectID, row.RunID, file.Key)
	if err != nil || !strings.Contains(patch.Patch, "-old\n+new\n+concurrent") || strings.Contains(patch.Patch, "+draft") {
		t.Fatalf("变更基线有误 %q %v", patch.Patch, err)
	}
	if git("diff", "--cached") != "" || !strings.Contains(git("diff"), "+draft") {
		t.Fatal("用户修改或暂存区改变")
	}
}

func TestChatProjectSerializesSharedRoot(t *testing.T) {
	root := directProjectRoot(t)
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	a := f.member(t, "先写", domain.Permanent)
	b := f.member(t, "后写", domain.Permanent)
	finish := make(chan struct{})
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "chat"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		select {
		case <-ctx.Done():
			return domain.ExecutionReceipt{}, ctx.Err()
		case <-finish:
		}
		done := time.Now().UTC()
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &done, NativeSessionID: "chat", Text: "已处理"}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	send := func(member domain.Member) {
		f.message(t, domain.MessageInput{Content: "修改同一份文案", RecipientMemberIDs: []domain.ID{member.ID}}, key("write-"+string(member.ID)))
	}
	send(a)
	first := nextRun(t, f.p)
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		claims, err := r.AllClaimedExecutionRoots()
		if err != nil {
			return err
		}
		if len(claims) != 1 || claims[0].MemberID != a.ID || claims[0].ResolvedRoot != root || claims[0].AttemptID != "" {
			t.Fatalf("普通聊天缺少独占目录锁 %+v", claims)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send(b)
	select {
	case <-f.p.runs:
		t.Fatal("同一目录发生并行写入")
	case <-time.After(250 * time.Millisecond):
	}
	close(finish)
	second := nextRun(t, f.p)
	if second.CWD != root || second.CWD != first.CWD {
		t.Fatal("主频道切换了工作副本")
	}
	waitFor(t, func() bool {
		var done bool
		if err := f.db.View(f.ctx, func(r domain.Reader) error {
			roots, err := r.AllClaimedExecutionRoots()
			done = len(roots) == 0
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return done
	})
	if rows, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{}); err != nil || len(rows.Items) != 0 {
		t.Fatalf("聊天生成空变更 %+v %v", rows, err)
	}
}
