//go:build darwin || linux

package workspacefs

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

func TestCreateTreePublishesStagedParentsAndFileInOneMove(t *testing.T) {
	r, dir := fixture(t)
	ctx := context.Background()
	must(t, os.Mkdir(filepath.Join(dir, "existing"), 0700))
	data := bytes.Repeat([]byte{0xff, 0, 0x81}, 25_000)
	name := "existing/first/second/item.bin"
	plan, err := r.PrepareCreateTree(ctx, name, data, int64(len(data)))
	must(t, err)
	t.Cleanup(func() { must(t, plan.Close()) })
	paths := []string{"existing/first", "existing/first/second", name}
	prepared := plan.Effects()
	if len(prepared) != len(paths) || prepared[0].Kind != "directory" || prepared[1].Kind != "directory" || prepared[2].Kind != "file" ||
		!slices.Equal(prepared[0].Entries, []string{"second"}) || !slices.Equal(prepared[1].Entries, []string{"item.bin"}) ||
		prepared[2].Size != int64(len(data)) || prepared[2].SHA256 != digest(string(data)) {
		t.Fatalf("prepared effects = %+v", prepared)
	}
	for i, path := range paths {
		before, err := r.ObserveCreateTreeEffect(ctx, path, int64(len(data)))
		must(t, err)
		if prepared[i].Path != path || before.Kind != "absent" {
			t.Fatalf("effect %s visible before intent: %+v; prepared: %+v", path, before, prepared)
		}
	}
	if got, err := r.ObserveCreateTreeEffect(ctx, plan.StagePath()+"/first/second/item.bin", int64(len(data))); !errors.Is(err, ErrPath) || got.Kind != "" {
		t.Fatalf("private stage was observable: %+v, %v", got, err)
	}
	plan.Effects()[0].Entries[0] = "caller-mutated-output"
	if !slices.Equal(plan.Effects()[0].Entries, []string{"second"}) {
		t.Fatal("effect records alias caller-owned slices")
	}
	result, err := plan.Publish(ctx)
	must(t, err)
	if result.Stage != StageDone || result.Effect != EffectApplied || result.AfterSHA256 != digest(string(data)) || result.RecoveryPath != "" {
		t.Fatalf("publish = %+v", result)
	}
	for i, path := range paths {
		after, err := r.ObserveCreateTreeEffect(ctx, path, int64(len(data)))
		must(t, err)
		if !sameTreeEffect(after, prepared[i]) {
			t.Fatalf("publish re-created or changed %s: observed %+v; expected %+v", path, after, prepared[i])
		}
	}
	assertDisk(t, filepath.Join(dir, name), string(data), 0600)
	assertNoStage(t, filepath.Join(dir, "existing"))
}

func TestCreateTreeObservesEmptyFileSeparatelyFromMissingFile(t *testing.T) {
	r, dir := fixture(t)
	ctx := context.Background()
	plan, err := r.PrepareCreateTree(ctx, "empty", nil, 0)
	must(t, err)
	t.Cleanup(func() { must(t, plan.Close()) })
	want := plan.Effects()
	if len(want) != 1 || want[0].Kind != "file" || want[0].Size != 0 || want[0].SHA256 != digest("") {
		t.Fatalf("prepared empty-file effect = %+v", want)
	}
	if before, err := r.ObserveCreateTreeEffect(ctx, "empty", 0); err != nil || before.Kind != "absent" {
		t.Fatalf("empty file was visible before publication: %+v, %v", before, err)
	}
	_, err = plan.Publish(ctx)
	must(t, err)
	after, err := r.ObserveCreateTreeEffect(ctx, "empty", 0)
	must(t, err)
	if !sameTreeEffect(after, want[0]) {
		t.Fatalf("empty file effect = %+v, want %+v", after, want[0])
	}
	assertDisk(t, filepath.Join(dir, "empty"), "", 0600)
}

func TestCreateTreeCancellationBeforePublishCleansPreparedStage(t *testing.T) {
	r, dir := fixture(t)
	plan, err := r.PrepareCreateTree(context.Background(), "new/sub/item", []byte("prepared"), 8)
	must(t, err)
	stage := filepath.Join(dir, plan.StagePath())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result, err := plan.Publish(ctx)
	if !errors.Is(err, context.Canceled) || result.Effect != EffectUnchanged {
		t.Fatalf("cancelled create-tree = %+v, %v", result, err)
	}
	must(t, plan.Close())
	for _, name := range []string{stage, filepath.Join(dir, "new")} {
		if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("cancel left %s: %v", name, err)
		}
	}
}

func TestCreateTreeRejectsSymlinkAndProtectedDescendants(t *testing.T) {
	r, dir := fixture(t)
	ctx := context.Background()
	outside := t.TempDir()
	must(t, os.Symlink(outside, filepath.Join(dir, "alias")))
	t.Setenv("CODEX_HOME", filepath.Join(dir, "config", "codex-home"))
	for _, tc := range []struct {
		name string
		want error
	}{
		{"alias/ungranted/new", ErrNotDirectory},
		{"config/codex-home/auth.json", ErrProtected},
		{"visible/.workspacefs-staging/private.bin", ErrPath},
	} {
		if plan, err := r.PrepareCreateTree(ctx, tc.name, []byte("candidate"), 9); !errors.Is(err, tc.want) || plan != nil {
			t.Fatalf("unsafe create-tree %q = %v, want %v", tc.name, err, tc.want)
		}
		if effect, err := r.ObserveCreateTreeEffect(ctx, tc.name, 9); !errors.Is(err, tc.want) || effect.Kind != "" {
			t.Fatalf("unsafe tree observation %q = %+v, %v, want %v", tc.name, effect, err, tc.want)
		}
	}
	for _, name := range []string{filepath.Join(outside, "ungranted"), filepath.Join(dir, "config"), filepath.Join(dir, "visible")} {
		if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unsafe attempt created %s: %v", name, err)
		}
	}
}

func TestCreateTreeNoReplacePreservesLateTargetAndRetainsPendingStage(t *testing.T) {
	r, dir := fixture(t)
	ctx := context.Background()
	plan, err := r.PrepareCreateTree(ctx, "target/leaf", []byte("planned"), 7)
	must(t, err)
	calls := 0
	plan.rename = func(from int, source string, to int, destination string) error {
		calls++
		target := filepath.Join(dir, "target")
		must(t, os.Mkdir(target, 0700))
		must(t, os.WriteFile(filepath.Join(target, "user"), []byte("mine"), 0600))
		return renameTreeNoReplace(from, source, to, destination)
	}
	receipt, err := plan.Publish(ctx)
	if !errors.Is(err, os.ErrExist) || receipt.Stage != StagePublish || receipt.Effect != EffectUnknown || receipt.RecoveryPath != plan.StagePath() {
		t.Fatalf("late conflict = %+v, %v", receipt, err)
	}
	again, err := plan.Publish(ctx)
	if !errors.Is(err, os.ErrExist) || again != receipt || calls != 1 {
		t.Fatalf("attempted rename was rerun: %+v, %v, calls=%d", again, err, calls)
	}
	must(t, plan.Close())
	assertDisk(t, filepath.Join(dir, "target", "user"), "mine", 0600)
	assertDisk(t, filepath.Join(dir, receipt.RecoveryPath, "target", "leaf"), "planned", 0600)
	if _, err := os.Lstat(filepath.Join(dir, "target", "leaf")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("late conflict exposed planned content: %v", err)
	}
}

func TestCreateTreeClosePreservesUnrecordedStagedChildren(t *testing.T) {
	r, dir := fixture(t)
	plan, err := r.PrepareCreateTree(context.Background(), "target/leaf", []byte("prepared"), 8)
	must(t, err)
	stage := filepath.Join(dir, plan.StagePath(), "target")
	must(t, os.WriteFile(filepath.Join(stage, "unrecorded"), []byte("keep me"), 0600))
	if err := plan.Close(); !errors.Is(err, ErrConflict) {
		t.Fatalf("unrecorded child removal was not refused: %v", err)
	}
	assertDisk(t, filepath.Join(stage, "unrecorded"), "keep me", 0600)
	assertDisk(t, filepath.Join(stage, "leaf"), "prepared", 0600)
	if _, err := os.Lstat(filepath.Join(dir, "target")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cleanup published an unattempted tree: %v", err)
	}
}

func TestCreateTreeRejectsRenamedExistingAncestor(t *testing.T) {
	r, dir := fixture(t)
	ctx := context.Background()
	ancestor := filepath.Join(dir, "existing")
	moved := filepath.Join(dir, "moved")
	must(t, os.Mkdir(ancestor, 0700))
	plan, err := r.PrepareCreateTree(ctx, "existing/new/leaf", []byte("prepared"), 8)
	must(t, err)
	must(t, os.Rename(ancestor, moved))
	must(t, os.Mkdir(ancestor, 0700))
	result, err := plan.Publish(ctx)
	if !errors.Is(err, ErrConflict) || result.Effect != EffectUnchanged {
		t.Fatalf("renamed ancestor = %+v, %v", result, err)
	}
	if err := plan.Close(); !errors.Is(err, ErrConflict) {
		t.Fatalf("cleanup followed moved ancestor: %v", err)
	}
	for _, name := range []string{filepath.Join(moved, "new"), filepath.Join(ancestor, "new")} {
		if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("renamed ancestor published %s: %v", name, err)
		}
	}
	assertDisk(t, filepath.Join(moved, stagingDirName, filepath.Base(plan.StagePath()), "new", "leaf"), "prepared", 0600)
}

func TestCreateTreeSubstitutedSourceCannotConfirmPublication(t *testing.T) {
	r, dir := fixture(t)
	plan, err := r.PrepareCreateTree(context.Background(), "target/leaf", []byte("prepared"), 8)
	must(t, err)
	staged := filepath.Join(dir, plan.StagePath())
	plan.rename = func(from int, source string, to int, destination string) error {
		must(t, os.Rename(filepath.Join(staged, source), filepath.Join(staged, "original")))
		must(t, os.Mkdir(filepath.Join(staged, source), 0700))
		must(t, os.WriteFile(filepath.Join(staged, source, "alien"), []byte("foreign"), 0600))
		return renameTreeNoReplace(from, source, to, destination)
	}
	receipt, err := plan.Publish(context.Background())
	if err == nil || receipt.Effect != EffectUnknown || receipt.Stage != StagePublish || receipt.RecoveryPath != plan.StagePath() {
		t.Fatalf("source substitution was accepted: %+v, %v", receipt, err)
	}
	must(t, plan.Close())
	assertDisk(t, filepath.Join(staged, "original", "leaf"), "prepared", 0600)
	assertDisk(t, filepath.Join(dir, "target", "alien"), "foreign", 0600)
}

func TestCreateTreePublishedSyncErrorKeepsAppliedReceipt(t *testing.T) {
	r, dir := fixture(t)
	plan, err := r.PrepareCreateTree(context.Background(), "new/leaf", []byte("committed"), 9)
	must(t, err)
	r.io.sync = func(*os.File) error { return syscall.EIO }
	receipt, err := plan.Publish(context.Background())
	if !errors.Is(err, syscall.EIO) || receipt.Effect != EffectApplied || receipt.Stage != StageSync || receipt.RecoveryPath != plan.StagePath() {
		t.Fatalf("published fsync failure = %+v, %v", receipt, err)
	}
	must(t, plan.Close())
	assertDisk(t, filepath.Join(dir, "new", "leaf"), "committed", 0600)
	info := trustedInfo(t, filepath.Join(dir, plan.StagePath()))
	if !info.IsDir() {
		t.Fatal("uncertain publication erased its staging container")
	}
}
