package platform_test

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func pauseWorktreeGit(t *testing.T, root, command string) (string, func()) {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
if [ "$3" = "$AW_ROOT" ]; then
	for arg do
		if [ "$arg" = "$AW_COMMAND" ]; then
			: > "$AW_GATE/ready"
			while [ ! -f "$AW_GATE/resume" ]; do sleep 0.02; done
			break
		fi
	done
fi
PATH="$AW_PATH" exec git "$@"
`
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AW_ROOT", root)
	t.Setenv("AW_GATE", dir)
	t.Setenv("AW_COMMAND", command)
	t.Setenv("AW_PATH", os.Getenv("PATH"))
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return filepath.Join(dir, "ready"), sync.OnceFunc(func() {
		if err := os.WriteFile(filepath.Join(dir, "resume"), nil, 0600); err != nil {
			t.Error(err)
		}
	})
}

func worktreeProject(t *testing.T, f fixture, name, path string) fixture {
	t.Helper()
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: name, RootPath: path}, key("project-"+name))
	if err != nil {
		t.Fatal(err)
	}
	ch, err := f.s.CreateChannel(f.ctx, project.ID, domain.ChannelInput{Name: name}, key("channel-"+name))
	if err != nil {
		t.Fatal(err)
	}
	f.scope = domain.Scope{ProjectID: project.ID, ChannelID: ch.ID}
	return f
}

func TestWorktreeAdmissionDuringApply(t *testing.T) {
	for _, command := range []string{"write-tree", "pack-objects"} {
		t.Run(command, func(t *testing.T) {
			f := sealedWorktree(t, false, false)
			nextRun(t, f.p)
			f.p.run = nil
			root, err := filepath.EvalSymlinks(filepath.Dir(f.note))
			if err != nil {
				t.Fatal(err)
			}
			linked := filepath.Join(directProjectRoot(t), "linked")
			f.git("worktree", "add", "-q", "-b", "linked", linked)
			other := answerWorkspace{root: directProjectRoot(t)}
			other.git(t, "init", "-q")
			other.git(t, "commit", "--allow-empty", "-qm", "base")
			g := worktreeProject(t, f.fixture, "同仓", linked)
			h := worktreeProject(t, f.fixture, "独立", other.root)
			members := []domain.Member{
				f.member(t, "原目录", domain.Permanent),
				g.member(t, "同仓目录", domain.Permanent),
				h.member(t, "独立目录", domain.Permanent),
			}
			review, err := f.s.WorktreeReview(f.ctx, f.scope.ProjectID, f.attempt.ID, domain.WorktreeReviewQuery{})
			if err != nil || !review.ApplyAllowed {
				t.Fatalf("合回预览失败 %+v %v", review, err)
			}
			ready, resume := pauseWorktreeGit(t, f.attempt.Worktree.Path, command)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			applied := make(chan error, 1)
			go func() {
				_, err := f.s.ApplyWorktree(f.ctx, f.scope.ProjectID, f.attempt.ID, domain.WorktreeApplyInput{Revision: review.Revision}, key("apply"))
				applied <- err
			}()
			finish := sync.OnceFunc(func() {
				resume()
				if err := <-applied; err != nil {
					t.Errorf("合回失败 %v", err)
				}
			})
			defer finish()
			waitForLaunchTest(t, func() bool {
				_, err := os.Stat(ready)
				return err == nil
			})
			sent := make(chan error, 1)
			go func() {
				for i, dst := range []fixture{f.fixture, g, h} {
					in := domain.MessageInput{Content: "请提交当前改动", RecipientMemberIDs: []domain.ID{members[i].ID}}
					if _, err := dst.s.SendMessage(dst.ctx, dst.scope, in, key("send-"+members[i].Name)); err != nil {
						sent <- err
						return
					}
				}
				sent <- nil
			}()
			select {
			case err := <-sent:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				finish()
				t.Fatalf("Git %s 暂停时，其他仓库不能投递消息 %v", command, <-sent)
			}
			select {
			case req := <-f.p.runs:
				if req.CWD != other.root {
					t.Fatalf("同源仓库在合回完成前启动 %s", req.CWD)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("Git %s 暂停时，独立仓库没有开始执行", command)
			}
			finish()
			for pending := map[string]bool{root: true, linked: true}; len(pending) > 0; {
				req := nextRun(t, f.p)
				if !pending[req.CWD] {
					t.Fatalf("非预期工作目录 %s", req.CWD)
				}
				delete(pending, req.CWD)
			}
		})
	}
}
