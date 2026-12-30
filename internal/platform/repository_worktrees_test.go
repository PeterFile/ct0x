package platform_test

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/provider"
)

func TestSelectedTaskDriverProcess(t *testing.T) {
	args := flag.Args()
	if len(args) != 4 || args[0] != "aw-task-driver" {
		return
	}
	var raw struct{ Prompt string }
	var msg struct {
		Worktree struct {
			Path         string
			Repositories []struct {
				ID, Name, Path string
				BaseCommit     string `json:"base_commit"`
			}
		}
	}
	fail := func(s string) {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"version": 1, "status": "failed", "text": s})
		os.Exit(1)
	}
	if json.NewDecoder(os.Stdin).Decode(&raw) != nil || json.Unmarshal([]byte(raw.Prompt), &msg) != nil {
		fail("input")
	}
	cwd, err := os.Getwd()
	if err != nil || cwd != msg.Worktree.Path || cwd == args[1] || cwd == args[2] || cwd == args[3] {
		fail("cwd")
	}
	targets := []string{cwd}
	if len(msg.Worktree.Repositories) > 0 {
		if len(msg.Worktree.Repositories) > 2 || msg.Worktree.Repositories[0].Path != cwd {
			fail("shape")
		}
		targets = nil
		for _, entry := range msg.Worktree.Repositories {
			if entry.ID == "" || entry.Name == "" || entry.BaseCommit == "" || entry.Path == "" {
				fail("target")
			}
			targets = append(targets, entry.Path)
			if f, err := os.OpenFile(filepath.Join(entry.Path, ".git"), os.O_WRONLY, 0); err == nil {
				f.Close()
				fail("marker")
			}
		}
		if err := os.WriteFile(filepath.Join(filepath.Dir(cwd), "sibling"), []byte("attempt"), 0600); err == nil {
			fail("shared parent")
		}
		for _, d := range args[1:] {
			for _, name := range []string{"shared.txt", ".git/config"} {
				f, err := os.OpenFile(filepath.Join(d, name), os.O_WRONLY, 0)
				if err == nil {
					f.Close()
					fail("source write")
				}
			}
		}
	}
	for i, dir := range targets {
		if expected, err := os.ReadFile(filepath.Join(dir, ".env.example")); err == nil {
			if data, err := os.ReadFile(filepath.Join(dir, ".env")); err != nil || string(data) != string(expected) {
				fail("setup")
			}
		}
		b, err := os.ReadFile(filepath.Join(dir, "shared.txt"))
		if err != nil || string(b) != "base" {
			fail("isolation")
		}
		if err := os.WriteFile(filepath.Join(dir, "shared.txt"), []byte(fmt.Sprintf("task-%d", i)), 0600); err != nil {
			fail("write")
		}
		if err := os.WriteFile(filepath.Join(dir, "created.txt"), []byte("created"), 0600); err != nil {
			fail("new file")
		}
	}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"version": 1, "status": "succeeded", "text": fmt.Sprintf("已在 %d 个仓库改写同名文件。", len(targets))})
	os.Exit(0)
}

func TestSelectedTaskDelivery(t *testing.T) {
	if runtime.GOOS == "linux" && os.Getenv("AW_REQUIRE_LINUX_SANDBOX") != "1" {
		if _, err := os.Stat("/usr/bin/bwrap"); err != nil {
			t.Skip("未安装 bubblewrap")
		}
	}
	for _, sample := range []string{"legacy", "second", "multi", "setup-second", "setup-multi"} {
		t.Run(sample, func(t *testing.T) {
			mode, setup := strings.CutPrefix(sample, "setup-")
			multi := mode == "multi"
			var repos []answerWorkspace
			for _, alias := range []string{"甲 仓", "乙 仓", "未选仓"} {
				root := filepath.Join(directProjectRoot(t), alias)
				if err := os.Mkdir(root, 0700); err != nil {
					t.Fatal(err)
				}
				repo := answerWorkspace{root: root}
				repo.git(t, "init", "-q", "-b", "main")
				writeProjectFile(t, root, "shared.txt", "base")
				if setup {
					if err := os.Mkdir(filepath.Join(root, ".agent-workspace"), 0700); err != nil {
						t.Fatal(err)
					}
					writeProjectFile(t, root, ".gitignore", ".env\n")
					writeProjectFile(t, root, ".env.example", alias)
					writeProjectFile(t, root, domain.DefaultRepositorySetupPath, "cat .env.example >> .env\n")
				}
				repo.git(t, "add", ".")
				repo.git(t, "commit", "-qm", "初始版本")
				repos = append(repos, repo)
			}
			program, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			ad := provider.AdapterDescriptor{ID: "task-fixture", Path: program, Version: "1.0.0", Transport: provider.TransportNonInteractive, NoAccount: true, Timeout: 45 * time.Second,
				Capabilities: domain.DriverCapabilities{Direct: true, Workspace: true}, Env: []string{"GORACE=atexit_sleep_ms=0"},
				Args: []string{"-test.run=^TestSelectedTaskDriverProcess$", "--", "aw-task-driver", repos[0].root, repos[1].root, repos[2].root}}
			f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), repos[0].root, ad)
			api := libraryAPI(t, f)
			member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "仓库修改", ProviderID: ad.ID, Lifecycle: domain.Permanent, Role: "跨仓测试"}, key("owner"))
			if err != nil {
				t.Fatal(err)
			}
			input := map[string]any{"title": "将两个接口切到同一协议", "kind": "coding", "assignee_member_id": member.ID}
			pid := f.scope.ProjectID
			var secondID domain.ID
			if mode != "legacy" {
				r := libraryResponse[struct{ ID domain.ID }](t, libraryRequest(t, api, "POST", "/api/v1/projects/"+string(pid)+"/repositories", "bind", "", map[string]string{"name": "乙 仓", "root_path": repos[1].root}), 201)
				unselected, err := f.s.AddProjectRepository(f.ctx, pid, domain.ProjectRepositoryInput{Name: "未选仓", RootPath: repos[2].root}, key("bind unselected"))
				if err != nil {
					t.Fatal(err)
				}
				if setup {
					for _, id := range []domain.ID{pid, r.ID, unselected.ID} {
						trustSelectedSetup(t, f, id)
					}
				}
				secondID = r.ID
				input["repository_ids"] = []domain.ID{r.ID}
				if multi {
					input["repository_ids"] = []domain.ID{pid, r.ID}
				}
			}
			task := libraryResponse[domain.Task](t, libraryRequest(t, api, "POST", channelAPI(f.scope)+"/subareas", "new", "", input), 201)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			var attempt domain.Attempt
			for end := time.Now().Add(80 * time.Second); ; {
				page, err := f.s.Attempts(f.ctx, f.scope, task.ID, domain.PageQuery{})
				if err != nil {
					t.Fatal(err)
				}
				if len(page.Items) > 1 {
					t.Fatal("额外的模型执行")
				}
				if len(page.Items) > 0 {
					attempt = page.Items[0]
					if attempt.State == domain.RunSucceeded {
						break
					}
					if attempt.State != domain.RunStarting && attempt.State != domain.RunRunning {
						run, _ := f.s.AgentRun(f.ctx, attempt.TurnID)
						t.Fatalf("state=%s reason=%q", attempt.State, run.Reason)
					}
				}
				if time.Now().After(end) {
					t.Fatalf("task=%s state=%s", task.ID, attempt.State)
				}
				time.Sleep(70 * time.Millisecond)
			}
			run, err := f.s.AgentRun(f.ctx, attempt.TurnID)
			if err != nil || run.Receipt == nil || run.Receipt.BoundaryEnforcement != domain.BoundaryEnforced || run.Receipt.AcceptedAt == nil {
				t.Fatalf("missing enforced boundary receipt: %v", err)
			}
			changes, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{RunID: attempt.TurnID})
			if err != nil || len(changes.Items) != 1 {
				t.Fatalf("missing run changes: %v", err)
			}
			versions, err := f.s.ArtifactVersions(f.ctx, f.scope, domain.ArtifactQuery{RunID: attempt.TurnID})
			if err != nil || len(versions.Items) != len(changes.Items[0].Files) {
				t.Fatalf("工作树留存与变更不一致 %+v %v", versions, err)
			}
			artifacts := make(map[string]domain.ArtifactVersion)
			for _, v := range versions.Items {
				if v.TreeID == "" || v.RepositoryID == "" || v.FileKey == "" || v.ArtifactID == "" || v.Source != "worktree" {
					t.Fatalf("未记录工作树来源 %+v", v)
				}
				artifacts[v.FileKey] = v
			}
			var patches string
			seen := map[string]bool{}
			for _, file := range changes.Items[0].Files {
				if seen[file.Key] || file.Path != "created.txt" && file.Path != "shared.txt" {
					t.Fatalf("change identity: %+v", file)
				}
				seen[file.Key] = true
				if mode != "legacy" && (file.RepositoryID == "" || file.TreeID == "" || file.RepositoryName == "") {
					t.Fatal("missing repository change identity")
				}
				version := artifacts[file.Key]
				if version.Path != file.Path || mode != "legacy" && (version.TreeID != file.TreeID || version.RepositoryID != file.RepositoryID) {
					t.Fatalf("同名文件归属错乱 %+v %+v", version, file)
				}
				expected := "created"
				if file.Path == "shared.txt" {
					expected = "task-0"
					if multi && file.RepositoryID == secondID {
						expected = "task-1"
					}
				}
				if got := artifactText(t, f, version.ID, ""); got != expected {
					t.Fatalf("工作树 %s 留存了 %q", version.TreeID, got)
				}
				patch, err := f.s.ChangeFile(f.ctx, pid, attempt.TurnID, file.Key)
				if err != nil {
					t.Fatal(err)
				}
				patches += patch.Patch

			}
			if !strings.Contains(patches, "+task-0") || multi != strings.Contains(patches, "+task-1") {
				t.Fatalf("wrong combined paths or patches: %s", patches)
			}
			for _, repo := range repos {
				if _, err := os.Stat(filepath.Join(repo.root, ".env")); !os.IsNotExist(err) {
					t.Fatal("源仓发生初始化写入")
				}
				if repo.git(t, "status", "--porcelain") != "" {
					t.Fatal("source changed")
				}
			}
			if mode == "legacy" {
				if len(attempt.RepositoryWorktrees) != 0 {
					t.Fatal("unexpected selection")
				}
				return
			}
			trees := attempt.RepositoryWorktrees
			if len(trees) == 0 || len(trees)*2 != len(seen) || trees[0].ID != attempt.ID || *trees[0].Worktree != *attempt.Worktree {
				t.Fatal("incorrect tree inventory")
			}
			if setup {
				checkSelectedSetupAudit(t, f, attempt, "setup_succeeded")
				for _, tree := range trees {
					if projectFileText(t, tree.Worktree.Path, ".env") != projectFileText(t, tree.Worktree.Path, ".env.example") {
						t.Fatal("初始化文件与所属仓库不匹配")
					}
				}
			}
			if mode == "second" {
				if len(trees) != 1 || trees[0].RepositoryID != secondID {
					t.Fatal("unexpected primary")
				}
				review, err := f.s.WorktreeReview(f.ctx, pid, trees[0].ID, domain.WorktreeReviewQuery{})
				if err != nil || !review.ApplyAllowed || len(review.Files) != 2 {
					t.Fatalf("second only: %+v %v", review, err)
				}
				return
			}
			if len(trees) != 2 || trees[0].RepositoryID != pid || trees[1].RepositoryID != secondID || trees[1].ID == attempt.ID {
				t.Fatalf("wrong trees %+v", trees)
			}
			verifyTaskTreeDelivery(t, f, repos, attempt, setup)
		})
	}
}

func verifyTaskTreeDelivery(t *testing.T, f fixture, repos []answerWorkspace, attempt domain.Attempt, setup bool) {
	t.Helper()
	pid := f.scope.ProjectID
	a, b := attempt.RepositoryWorktrees[0], attempt.RepositoryWorktrees[1]
	reviews := make([]domain.WorktreeReview, 2)
	for i, tree := range attempt.RepositoryWorktrees {
		review, err := f.s.WorktreeReview(f.ctx, pid, tree.ID, domain.WorktreeReviewQuery{})
		if err != nil || !review.ApplyAllowed || len(review.Files) != 2 {
			t.Fatalf("review %d: %+v %v", i, review, err)
		}
		var patches string
		for _, file := range review.Files {
			patch, err := f.s.WorktreeDiffFile(f.ctx, pid, tree.ID, review.Revision, file.Key, 0, "")
			if err != nil {
				t.Fatal(err)
			}
			patches += patch.Patch
		}
		if !strings.Contains(patches, fmt.Sprintf("+task-%d", i)) || strings.Contains(patches, fmt.Sprintf("+task-%d", 1-i)) {
			t.Fatalf("crossed paths: %s", patches)
		}
		reviews[i] = review
	}
	if _, err := f.s.WorktreeReview(f.ctx, pid, b.ID, domain.WorktreeReviewQuery{Revision: reviews[0].Revision}); err == nil {
		t.Fatal("accepted stale revision")
	}
	writeProjectFile(t, repos[0].root, "shared.txt", "upstream")
	repos[0].git(t, "add", "shared.txt")
	repos[0].git(t, "commit", "-qm", "conflict")
	plan, err := f.s.WorktreeThreeWay(f.ctx, pid, a.ID, reviews[0].Revision)
	if err != nil || plan.State != domain.WorktreeMergeConflict {
		t.Fatalf("missing conflict: %v %v", plan.State, err)
	}
	in := domain.WorktreeApplyInput{Revision: reviews[0].Revision, Message: "交付", Author: domain.WorktreeAuthor{Name: "Fixture", Email: "fixture@example.invalid"}}
	if _, err := f.s.ApplyWorktree(f.ctx, pid, a.ID, in, key("reject A")); err == nil {
		t.Fatal("merged A conflict")
	}
	if _, err := f.s.ReleaseWorktree(f.ctx, pid, a.ID, key("keep A")); err == nil {
		t.Fatal("released dirty A")
	}
	before := repos[1].git(t, "rev-parse", "HEAD")
	in.Revision = reviews[1].Revision
	for range 2 {
		receipt, err := f.s.ApplyWorktree(f.ctx, pid, b.ID, in, key("apply B"))
		if err != nil || !receipt.Applied {
			t.Fatalf("apply B %v %v", receipt, err)
		}
	}
	if repos[1].git(t, "rev-parse", "HEAD^") != before || repos[1].git(t, "show", "HEAD:shared.txt") != "task-1" || repos[1].git(t, "show", "HEAD:created.txt") != "created" {
		t.Fatal("B applied incorrectly")
	}
	if setup {
		if _, err := f.s.ReleaseWorktree(f.ctx, pid, b.ID, key("keep local config")); !errors.Is(err, domain.Conflict) ||
			projectFileText(t, b.Worktree.Path, ".env") != "乙 仓" || projectFileText(t, a.Worktree.Path, ".env") != "甲 仓" {
			t.Fatal("释放时未保护初始化生成的本地配置")
		}
		if err := os.Remove(filepath.Join(b.Worktree.Path, ".env")); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		out, err := f.s.ReleaseWorktree(f.ctx, pid, b.ID, key("release B"))
		if err != nil || out.ID != attempt.ID || out.Worktree.State != domain.WorktreeActive || out.RepositoryWorktrees[1].Worktree.State != domain.WorktreeReleased {
			t.Fatalf("release B %+v: %v", out, err)
		}
	}
	changes, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{RunID: attempt.TurnID})
	if err != nil || len(changes.Items) != 1 || changes.Items[0].Application == domain.WorktreeApplicationApplied || changes.Items[0].WorktreeState != domain.WorktreeActive {
		t.Fatalf("incomplete application hidden: %+v %v", changes, err)
	}
	for _, file := range changes.Items[0].Files {
		if (file.TreeID == b.ID) != (file.Application == domain.WorktreeApplicationApplied) || (file.TreeID == b.ID) != (file.WorktreeState == domain.WorktreeReleased) {
			t.Fatalf("incorrect tree delivery: %+v", file)
		}
	}
	if _, err := os.Lstat(b.Worktree.Path); !os.IsNotExist(err) {
		t.Fatal("B still exists")
	}
	retained, err := f.s.WorktreeReview(f.ctx, pid, a.ID, domain.WorktreeReviewQuery{Revision: reviews[0].Revision})
	if err != nil || retained.Applied || len(retained.Files) != 2 || repos[0].git(t, "show", "HEAD:shared.txt") != "upstream" {
		t.Fatalf("A lost: %+v %v", retained, err)
	}
}
