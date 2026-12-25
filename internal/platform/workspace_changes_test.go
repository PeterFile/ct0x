package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

func TestWorkspaceChangesGitLiveAndAcrossTurns(t *testing.T) {
	root := directProjectRoot(t)
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false", "-c", "user.name=Test", "-c", "user.email=test@example.invalid"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s %v", args, out, err)
		}
		return string(out)
	}
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}

	runGit("init", "-q", "-b", "main")
	write("base.txt", "line1\nline2\n")
	write("dirty.txt", "orig\n")
	runGit("add", "-A")
	runGit("commit", "-qm", "init")
	write("dirty.txt", "orig\nuser draft\n")

	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	worker := f.member(t, "编码成员", domain.Permanent)

	turn1Finish := make(chan struct{})
	turn1Active := make(chan struct{})
	turnCount := 0
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		turnCount++
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "git-live"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if turnCount == 1 {
			write("base.txt", "line1\nupdated\n")
			write("temp.txt", "ephemeral\n")
			tool := domain.ProviderToolActivity{
				Key: "edit-1", Kind: domain.LiveEdit, State: domain.LiveToolSucceeded,
				LiveToolDetails: domain.LiveToolDetails{Detail: filepath.Join(root, "base.txt")},
			}
			if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Phase: domain.LiveWorking, Tool: &tool}}); err != nil {
				return domain.ExecutionReceipt{}, err
			}
			close(turn1Active)
			select {
			case <-turn1Finish:
			case <-ctx.Done():
				return domain.ExecutionReceipt{}, ctx.Err()
			}
			if err := os.Remove(filepath.Join(root, "temp.txt")); err != nil {
				return domain.ExecutionReceipt{}, err
			}
		}
		done := time.Now().UTC()
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &done, NativeSessionID: "git-live", Text: "完成修改"}, nil
	}

	initial, err := f.s.WorkspaceChanges(f.ctx, f.scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if !initial.IsGit || initial.Branch != "main" || initial.Live || len(initial.Files) != 1 || initial.Files[0].Path != "dirty.txt" {
		t.Fatalf("unexpected initial git workspace changes: %+v", initial)
	}

	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "更新 base.txt", RecipientMemberIDs: []domain.ID{worker.ID}}, key("git-turn-1"))
	<-turn1Active

	waitFor(t, func() bool {
		live, err := f.s.WorkspaceChanges(f.ctx, f.scope.ProjectID)
		if err != nil || !live.Live || !live.IsGit || live.Branch != "main" {
			return false
		}
		seen := map[string]domain.WorkspaceFileChange{}
		for _, item := range live.Files {
			seen[item.Path] = item
		}
		_, hasDirty := seen["dirty.txt"]
		baseFile, hasBase := seen["base.txt"]
		_, hasTemp := seen["temp.txt"]
		return hasDirty && hasBase && hasTemp && baseFile.Preview != nil
	})

	close(turn1Finish)
	waitFor(t, func() bool {
		after, err := f.s.WorkspaceChanges(f.ctx, f.scope.ProjectID)
		return err == nil && !after.Live && after.TurnID != ""
	})

	after1, err := f.s.WorkspaceChanges(f.ctx, f.scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]domain.WorkspaceFileChange{}
	for _, item := range after1.Files {
		byPath[item.Path] = item
	}
	if byPath["dirty.txt"].Action != domain.LiveChangeEdited ||
		byPath["base.txt"].Action != domain.LiveChangeEdited || byPath["base.txt"].Preview == nil ||
		byPath["temp.txt"].Action != domain.LiveChangeReverted || byPath["temp.txt"].Additions != 1 {
		t.Fatalf("unexpected settled git workspace changes: %+v", after1.Files)
	}

	fileResp, err := f.s.WorkspaceFile(f.ctx, f.scope.ProjectID, "base.txt", "")
	if err != nil {
		t.Fatal(err)
	}
	if fileResp.Content != "line1\nupdated\n" || !strings.Contains(fileResp.Patch, "+updated") || fileResp.Binary || fileResp.Deleted {
		t.Fatalf("unexpected workspace file response: %+v", fileResp)
	}
	if _, err := f.s.WorkspaceFile(f.ctx, f.scope.ProjectID, "../escape", ""); !errors.Is(err, domain.Invalid) {
		t.Fatalf("expected invalid for traversal path, got %v", err)
	}

	f.message(t, domain.MessageInput{Content: "只回复不改文件", RecipientMemberIDs: []domain.ID{worker.ID}}, key("git-turn-2"))
	waitFor(t, func() bool {
		after2, err := f.s.WorkspaceChanges(f.ctx, f.scope.ProjectID)
		return err == nil && !after2.Live && after2.TurnID != "" && after2.TurnID != after1.TurnID
	})
	after2, err := f.s.WorkspaceChanges(f.ctx, f.scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	byPath2 := map[string]domain.WorkspaceFileChange{}
	for _, item := range after2.Files {
		byPath2[item.Path] = item
	}
	if byPath2["dirty.txt"].Action != domain.LiveChangeEdited || byPath2["base.txt"].Action != domain.LiveChangeEdited {
		t.Fatalf("git branch changes should persist across turns: %+v", after2.Files)
	}
}

func TestWorkspaceChangesNonGitSemanticsAndAgentHistoryMemory(t *testing.T) {
	root := directProjectRoot(t)
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("notes.txt", "v1\n")

	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	worker := f.member(t, "文档助手", domain.Permanent)

	turn2Gate := make(chan struct{})
	turn2Started := make(chan struct{})
	var prompts []string
	callNum := 0
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		callNum++
		prompts = append(prompts, req.Prompt)
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "nongit"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		switch callNum {
		case 1:
			write("notes.txt", "v1\nv2\n")
			write("added.txt", "new file\n")
		case 2:
			close(turn2Started)
			select {
			case <-turn2Gate:
			case <-ctx.Done():
				return domain.ExecutionReceipt{}, ctx.Err()
			}
		}
		done := time.Now().UTC()
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &done, NativeSessionID: "nongit", Text: "已处理"}, nil
	}

	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}

	f.message(t, domain.MessageInput{Content: "编辑 notes 并新增 added", RecipientMemberIDs: []domain.ID{worker.ID}}, key("ng-turn-1"))
	var turn1ID domain.ID
	waitFor(t, func() bool {
		ws, err := f.s.WorkspaceChanges(f.ctx, f.scope.ProjectID)
		if err != nil || ws.Live || ws.TurnID == "" || len(ws.Files) != 2 {
			return false
		}
		turn1ID = ws.TurnID
		return true
	})

	ws1, err := f.s.WorkspaceChanges(f.ctx, f.scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if ws1.IsGit || ws1.Live || ws1.TurnID != turn1ID || len(ws1.Files) != 2 {
		t.Fatalf("unexpected non-git turn 1 changes: %+v", ws1)
	}

	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	f.db, err = store.Open(f.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.db.Close()
	f.s, err = platform.New(f.serviceConfig, f.db, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	defer f.s.Close()

	reopened, err := f.s.WorkspaceChanges(f.ctx, f.scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.IsGit || reopened.Live || reopened.TurnID != turn1ID || len(reopened.Files) != 2 {
		t.Fatalf("after restart non-git should load latest turn run_changes: %+v", reopened)
	}
	if reopened.Files[0].Preview == nil || reopened.Files[1].Preview == nil {
		t.Fatalf("expected diff previews restored from run_change_patches: %+v", reopened.Files)
	}

	openFile, err := f.s.WorkspaceFile(f.ctx, f.scope.ProjectID, "notes.txt", "")
	if err != nil {
		t.Fatal(err)
	}
	if openFile.Content != "v1\nv2\n" || !strings.Contains(openFile.Patch, "+v2") {
		t.Fatalf("unexpected non-git WorkspaceFile: %+v", openFile)
	}

	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "核对 notes.txt 并继续处理", RecipientMemberIDs: []domain.ID{worker.ID}}, key("ng-turn-2"))
	<-turn2Started

	live2, err := f.s.WorkspaceChanges(f.ctx, f.scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if !live2.Live || live2.IsGit || len(live2.Files) != 0 {
		t.Fatalf("new non-git turn should immediately discard previous turn files: %+v", live2)
	}

	close(turn2Gate)
	waitFor(t, func() bool {
		after2, err := f.s.WorkspaceChanges(f.ctx, f.scope.ProjectID)
		return err == nil && !after2.Live && after2.TurnID != "" && after2.TurnID != turn1ID
	})

	after2, err := f.s.WorkspaceChanges(f.ctx, f.scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after2.Files) != 0 {
		t.Fatalf("latest non-git turn made no edits so workspace changes should be empty: %+v", after2)
	}

	historyChanges, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(historyChanges.Items) != 1 || historyChanges.Items[0].RunID != turn1ID {
		t.Fatalf("turn 1 run_changes must remain in SQLite: %+v", historyChanges.Items)
	}

	if len(prompts) < 2 {
		t.Fatalf("expected 2 prompts, got %d", len(prompts))
	}
	var pkt struct {
		History []contextpack.HistoryMessage `json:"history"`
	}
	if err := json.Unmarshal([]byte(prompts[1]), &pkt); err != nil {
		t.Fatal(err)
	}
	foundChangedFiles := false
	for _, msg := range pkt.History {
		if msg.SourceKind == domain.SourceMember && len(msg.ChangedFiles) == 2 {
			foundChangedFiles = true
			break
		}
	}
	if !foundChangedFiles {
		t.Fatalf("turn 2 prompt history missing previous turn changed_files: %s", prompts[1])
	}

	archived := true
	if _, err := f.s.UpdateProject(f.ctx, f.scope.ProjectID, domain.ScopeUpdate{Archived: &archived}, key("archive-proj")); err != nil {
		t.Fatal(err)
	}
	archivedResp, err := f.s.WorkspaceChanges(f.ctx, f.scope.ProjectID)
	if err != nil || len(archivedResp.Files) != 0 || archivedResp.Live {
		t.Fatalf("archived project should return empty non-live workspace changes: %+v %v", archivedResp, err)
	}
	if _, err := f.s.WorkspaceFile(f.ctx, f.scope.ProjectID, "notes.txt", ""); !errors.Is(err, domain.NotFound) {
		t.Fatalf("archived project WorkspaceFile should return NotFound, got %v", err)
	}
}
