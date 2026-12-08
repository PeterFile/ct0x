//go:build darwin || linux

package workspacefs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

const mutationFixtureLimit = 128 * 1024

func mutationRequest(t *testing.T, root *Root, source, destination string) FileMutationRequest {
	t.Helper()
	snapshot, err := root.ReadChunk(context.Background(), source, 0, 1, "")
	must(t, err)
	return FileMutationRequest{Kind: FileMutationRename, Source: source, Destination: destination, ExpectedRevision: snapshot.Revision}
}

func missingMutationFile(t *testing.T, name string) {
	t.Helper()
	if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%q exists or could not be observed: %v", name, err)
	}
}

func TestFileMutationRenameConfirmsOriginalInodeAfterReopen(t *testing.T) {
	root, dir := fixture(t)
	ctx := context.Background()
	source, target := filepath.Join(dir, "source.bin"), filepath.Join(dir, "nested", "target.bin")
	must(t, os.Mkdir(filepath.Dir(target), 0700))
	data := bytes.Repeat([]byte{0x81, 0xff, 0, 4}, 22_000)
	must(t, os.WriteFile(source, data, 0640))
	must(t, os.Chmod(source, 0640))
	identity := trustedInfo(t, source)
	request := mutationRequest(t, root, "source.bin", "nested/target.bin")
	prepared, err := root.PrepareFileMutation(ctx, request, mutationFixtureLimit)
	must(t, err)
	t.Cleanup(func() { must(t, prepared.Close()) })
	persisted, err := json.Marshal(prepared.Plan())
	must(t, err)
	var plan FileMutationPlan
	must(t, json.Unmarshal(persisted, &plan))
	before, err := root.ObserveFileMutation(ctx, plan, mutationFixtureLimit)
	must(t, err)
	if !before.MatchesBefore(plan) || before.MatchesAfter(plan) {
		t.Fatalf("before rename = %+v", before)
	}
	receipt, err := prepared.Publish(ctx)
	must(t, err)
	if receipt.Stage != StageDone || receipt.Effect != EffectApplied || receipt.BeforeSHA256 != digest(string(data)) ||
		receipt.AfterSHA256 != receipt.BeforeSHA256 || receipt.RecoveryPath != "" {
		t.Fatalf("rename receipt = %+v", receipt)
	}
	must(t, prepared.Close())
	must(t, root.Close())
	reopened, err := Open(dir, trustedInfo(t, dir))
	must(t, err)
	defer reopened.Close()
	after, err := reopened.VerifyFileMutation(ctx, plan, mutationFixtureLimit)
	must(t, err)
	if !after.MatchesAfter(plan) || after.MatchesBefore(plan) || !os.SameFile(identity, trustedInfo(t, target)) {
		t.Fatalf("rename did not retain the original file: %+v", after)
	}
	missingMutationFile(t, source)
	assertDisk(t, target, string(data), 0640)
	assertNoStage(t, dir)
}

func TestFileMutationLateDestinationRemainsIntact(t *testing.T) {
	root, dir := fixture(t)
	ctx := context.Background()
	source, target := filepath.Join(dir, "source"), filepath.Join(dir, "target")
	must(t, os.WriteFile(source, []byte("original"), 0600))
	prepared, err := root.PrepareFileMutation(ctx, mutationRequest(t, root, "source", "target"), mutationFixtureLimit)
	must(t, err)
	defer prepared.Close()
	prepared.rename = func(sourceDir int, sourceName string, targetDir int, targetName string) error {
		must(t, os.WriteFile(target, []byte("late writer"), 0600))
		return renameTreeNoReplace(sourceDir, sourceName, targetDir, targetName)
	}
	result, err := prepared.Publish(ctx)
	if !errors.Is(err, os.ErrExist) || result.Effect != EffectUnknown {
		t.Fatalf("late collision receipt = %+v, %v", result, err)
	}
	observed, err := root.ObserveFileMutation(ctx, prepared.Plan(), mutationFixtureLimit)
	must(t, err)
	if observed.MatchesAfter(prepared.Plan()) || observed.MatchesBefore(prepared.Plan()) {
		t.Fatalf("mixed endpoints incorrectly matched: %+v", observed)
	}
	assertDisk(t, source, "original", 0600)
	assertDisk(t, target, "late writer", 0600)
}

func TestFileMutationDisplacedDifferentInodeWithSameBytes(t *testing.T) {
	root, dir := fixture(t)
	ctx := context.Background()
	source, original := filepath.Join(dir, "source"), filepath.Join(dir, "external-editor")
	target := filepath.Join(dir, "target")
	must(t, os.WriteFile(source, []byte("equal bytes"), 0600))
	oldIdentity := trustedInfo(t, source)
	prepared, err := root.PrepareFileMutation(ctx, mutationRequest(t, root, "source", "target"), mutationFixtureLimit)
	must(t, err)
	defer prepared.Close()
	prepared.rename = func(sourceDir int, sourceName string, targetDir int, targetName string) error {
		must(t, os.Rename(source, original))
		must(t, os.WriteFile(source, []byte("equal bytes"), 0600))
		return renameTreeNoReplace(sourceDir, sourceName, targetDir, targetName)
	}
	receipt, err := prepared.Publish(ctx)
	if !errors.Is(err, ErrDisplacedPreimage) || receipt.Effect != EffectUnknown {
		t.Fatalf("unexpected inode reported as success: %+v, %v", receipt, err)
	}
	plan := prepared.Plan()
	must(t, prepared.Close())
	missingMutationFile(t, source)
	assertDisk(t, target, "equal bytes", 0600)
	assertDisk(t, original, "equal bytes", 0600)
	if os.SameFile(oldIdentity, trustedInfo(t, target)) || !os.SameFile(oldIdentity, trustedInfo(t, original)) {
		t.Fatal("one of the conflicting files was lost")
	}
	observed, err := root.VerifyFileMutation(ctx, plan, mutationFixtureLimit)
	if !errors.Is(err, ErrConflict) || observed.MatchesAfter(plan) {
		t.Fatalf("reconciliation accepted a wrong inode: %+v, %v", observed, err)
	}
	assertNoStage(t, dir)
}

func TestFileMutationCancelAndSyncFailureEvidence(t *testing.T) {
	t.Run("before call", func(t *testing.T) {
		root, dir := fixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		must(t, os.WriteFile(filepath.Join(dir, "source"), []byte("keep"), 0600))
		p, err := root.PrepareFileMutation(ctx, mutationRequest(t, root, "source", "target"), mutationFixtureLimit)
		must(t, err)
		cancel()
		rc, err := p.Publish(ctx)
		if !errors.Is(err, context.Canceled) || rc.Effect != EffectUnchanged {
			t.Fatalf("cancelled rename = %+v, %v", rc, err)
		}
		must(t, p.Close())
		missingMutationFile(t, filepath.Join(dir, "target"))
		assertNoStage(t, dir)
		assertDisk(t, filepath.Join(dir, "source"), "keep", 0600)
	})
	t.Run("during call", func(t *testing.T) {
		root, dir := fixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		must(t, os.WriteFile(filepath.Join(dir, "source"), []byte("renamed"), 0600))
		p, err := root.PrepareFileMutation(ctx, mutationRequest(t, root, "source", "target"), mutationFixtureLimit)
		must(t, err)
		defer p.Close()
		p.rename = func(fd int, src string, dstfd int, dst string) error {
			err := renameTreeNoReplace(fd, src, dstfd, dst)
			cancel()
			return err
		}
		syncErr := errors.New("injected sync failure")
		root.io.sync = func(*os.File) error { return syncErr }
		rc, err := p.Publish(ctx)
		if !errors.Is(err, syncErr) || rc.Stage != StageSync || rc.Effect != EffectApplied {
			t.Fatalf("post-publish sync error = %+v, %v", rc, err)
		}
		plan := p.Plan()
		if observed, err := root.VerifyFileMutation(context.Background(), plan, mutationFixtureLimit); !errors.Is(err, syncErr) || !observed.MatchesAfter(plan) {
			t.Fatalf("reconciliation ignored sync error: %+v, %v", observed, err)
		}
	})
}

func TestFileMutationRejectsProtectedPathsDirectoriesAndLinkTargets(t *testing.T) {
	root, dir := fixture(t)
	ctx := context.Background()
	src, auth := filepath.Join(dir, "source"), filepath.Join(dir, "secure")
	t.Setenv("CODEX_HOME", auth)
	must(t, os.Mkdir(auth, 0700))
	must(t, os.WriteFile(filepath.Join(auth, "auth.json"), []byte("synthetic"), 0600))
	must(t, os.WriteFile(src, []byte("source"), 0600))
	must(t, os.Link(src, filepath.Join(dir, "existing")))
	must(t, os.Link(filepath.Join(auth, "auth.json"), filepath.Join(dir, "alias-credential")))
	must(t, os.Mkdir(filepath.Join(dir, "folder"), 0700))
	must(t, os.Symlink("folder", filepath.Join(dir, "sym")))
	must(t, os.Symlink("source", filepath.Join(dir, "symlink-source")))
	base := mutationRequest(t, root, "source", "target")
	for _, c := range []struct {
		source, target string
		want           error
	}{
		{"source", "existing", os.ErrExist},
		{"source", "secure/not-yet-present", ErrProtected},
		{"source", "sym/target", ErrNotDirectory},
		{"source", "missing/target", os.ErrNotExist},
		{"alias-credential", "target", ErrProtected},
		{"folder", "target", ErrNotRegular},
		{"symlink-source", "target", ErrNotRegular},
	} {
		req := base
		req.Source, req.Destination = c.source, c.target
		if plan, err := root.PrepareFileMutation(ctx, req, mutationFixtureLimit); !errors.Is(err, c.want) || plan != nil {
			t.Fatalf("prepare %s to %s = %v, want %v", c.source, c.target, err, c.want)
		}
	}
	assertDisk(t, src, "source", 0600)
	assertDisk(t, filepath.Join(auth, "auth.json"), "synthetic", 0600)
}

func TestFileMutationChecksFirstWritePhysicalStageAlias(t *testing.T) {
	root, dir := fixture(t)
	ctx := context.Background()
	const alias = ".workspacefs-ﬆaging"
	targetParent := filepath.Join(dir, "fresh")
	must(t, os.Mkdir(targetParent, 0700))
	must(t, os.WriteFile(filepath.Join(dir, "source"), []byte("keep"), 0600))
	missingMutationFile(t, filepath.Join(targetParent, stagingDirName))
	p, err := root.PrepareFileMutation(ctx, mutationRequest(t, root, "source", "fresh/"+alias), mutationFixtureLimit)
	canonical := trustedInfo(t, filepath.Join(targetParent, stagingDirName))
	candidate, statErr := os.Lstat(filepath.Join(targetParent, alias))
	if statErr == nil && os.SameFile(canonical, candidate) {
		if p != nil || !(errors.Is(err, ErrPath) || errors.Is(err, os.ErrExist)) {
			t.Fatalf("hidden namespace alias accepted: %v", err)
		}
		assertDisk(t, filepath.Join(dir, "source"), "keep", 0600)
		return
	}
	if !errors.Is(statErr, os.ErrNotExist) {
		must(t, statErr)
	}
	must(t, err)
	defer p.Close()
	_, err = p.Publish(ctx)
	must(t, err)
	assertDisk(t, filepath.Join(targetParent, alias), "keep", 0600)
}

func TestFileMutationDetectsSourceRecreatedWhileSyncing(t *testing.T) {
	root, dir := fixture(t)
	ctx := context.Background()
	source := filepath.Join(dir, "source")
	target := filepath.Join(dir, "target")
	must(t, os.WriteFile(source, []byte("old inode"), 0600))
	p, err := root.PrepareFileMutation(ctx, mutationRequest(t, root, "source", "target"), mutationFixtureLimit)
	must(t, err)
	defer p.Close()
	recreated := false
	root.io.sync = func(file *os.File) error {
		if !recreated {
			must(t, os.WriteFile(source, []byte("new source"), 0600))
			recreated = true
		}
		return file.Sync()
	}
	rc, err := p.Publish(ctx)
	if !errors.Is(err, ErrConflict) || rc.Effect != EffectUnknown {
		t.Fatalf("source reappeared during sync: %+v, %v", rc, err)
	}
	assertDisk(t, source, "new source", 0600)
	assertDisk(t, target, "old inode", 0600)
	if observed, err := root.VerifyFileMutation(ctx, p.Plan(), mutationFixtureLimit); !errors.Is(err, ErrConflict) || observed.MatchesAfter(p.Plan()) {
		t.Fatalf("reconciliation accepted recreated source: %+v, %v", observed, err)
	}
}

func TestFileMutationDeleteOutOfWorktreeQuarantineAndRecovery(t *testing.T) {
	root, dir := fixture(t)
	ctx := context.Background()
	quarantine := filepath.Join(filepath.Dir(dir), "quarantine-out")
	sub := filepath.Join(dir, "sub")
	must(t, os.Mkdir(sub, 0700))
	sourceRel := "sub/victim.bin"
	sourcePath := filepath.Join(dir, sourceRel)
	data := []byte{0xde, 0xad, 0xbe, 0xef, 1, 2, 3}
	must(t, os.WriteFile(sourcePath, data, 0640))
	origInfo := trustedInfo(t, sourcePath)

	snap, err := root.ReadChunk(ctx, sourceRel, 0, 1, "")
	must(t, err)

	for _, badQ := range []string{
		"",
		"relative/path",
		filepath.Join(dir, ".inside-q"),
		dir,
		filepath.Dir(dir),
	} {
		if _, err := root.PrepareFileMutation(ctx, FileMutationRequest{
			Kind: FileMutationDelete, Source: sourceRel, QuarantineRoot: badQ, ExpectedRevision: snap.Revision,
		}, mutationFixtureLimit); err == nil {
			t.Fatalf("accepted unsafe quarantine root %q", badQ)
		}
	}

	p, err := root.PrepareFileMutation(ctx, FileMutationRequest{
		Kind: FileMutationDelete, Source: sourceRel, QuarantineRoot: quarantine, ExpectedRevision: snap.Revision,
	}, mutationFixtureLimit)
	must(t, err)
	plan := p.Plan()
	if plan.Kind != FileMutationDelete || plan.Stage == nil || plan.Stage.Container.Path == "" {
		t.Fatalf("unexpected delete plan: %+v", plan)
	}

	receipt, err := p.Publish(ctx)
	must(t, err)
	if receipt.Stage != StageDone || receipt.Effect != EffectApplied || receipt.BeforeSHA256 != digest(string(data)) ||
		receipt.AfterSHA256 != "" || receipt.RecoveryPath != plan.Stage.Container.Path {
		t.Fatalf("delete receipt = %+v", receipt)
	}
	must(t, p.CloseRetainingStage())

	missingMutationFile(t, sourcePath)
	assertNoStage(t, dir)
	assertNoStage(t, sub)

	opts := FileMutationObserveOptions{QuarantineRoot: quarantine}
	after, err := root.VerifyFileMutationWithOptions(ctx, plan, mutationFixtureLimit, opts)
	must(t, err)
	if !after.MatchesAfter(plan) || after.MatchesBefore(plan) || after.Stage == nil {
		t.Fatalf("retained delete stage did not verify: %+v", after)
	}
	quarantinedSlot := filepath.Join(quarantine, plan.Stage.Container.Path, plan.Stage.Slot)
	if !os.SameFile(origInfo, trustedInfo(t, quarantinedSlot)) {
		t.Fatalf("quarantine did not hold original inode")
	}

	must(t, os.WriteFile(sourcePath, data, 0640))
	if third, err := root.ObserveFileMutationWithOptions(ctx, plan, mutationFixtureLimit, opts); err != nil || third.MatchesAfter(plan) || third.MatchesBefore(plan) {
		t.Fatalf("third state matched unexpectedly: %+v %v", third, err)
	}
	must(t, os.Remove(sourcePath))

	must(t, root.CleanupMutationStage(ctx, plan, quarantine))
	if entries, err := os.ReadDir(quarantine); err != nil || len(entries) != 0 {
		t.Fatalf("quarantine container leaked after cleanup: %v %v", entries, err)
	}
}

func TestFileMutationDeleteCloseBeforePublishRemovesStage(t *testing.T) {
	root, dir := fixture(t)
	ctx := context.Background()
	quarantine := filepath.Join(filepath.Dir(dir), "quarantine-unpublished")
	sourcePath := filepath.Join(dir, "keep.txt")
	must(t, os.WriteFile(sourcePath, []byte("keep me"), 0600))
	snap, err := root.ReadChunk(ctx, "keep.txt", 0, 1, "")
	must(t, err)

	p, err := root.PrepareFileMutation(ctx, FileMutationRequest{
		Kind: FileMutationDelete, Source: "keep.txt", QuarantineRoot: quarantine, ExpectedRevision: snap.Revision,
	}, mutationFixtureLimit)
	must(t, err)
	must(t, p.Close())

	assertDisk(t, sourcePath, "keep me", 0600)
	if entries, err := os.ReadDir(quarantine); err != nil || len(entries) != 0 {
		t.Fatalf("unpublished close left stage dirs: %v %v", entries, err)
	}
}

func TestFileMutationDeleteHappyPathCleanupPublishedStage(t *testing.T) {
	root, dir := fixture(t)
	ctx := context.Background()
	quarantine := filepath.Join(filepath.Dir(dir), "quarantine-done")
	sourcePath := filepath.Join(dir, "gone.txt")
	must(t, os.WriteFile(sourcePath, []byte("bye"), 0600))
	snap, err := root.ReadChunk(ctx, "gone.txt", 0, 1, "")
	must(t, err)

	p, err := root.PrepareFileMutation(ctx, FileMutationRequest{
		Kind: FileMutationDelete, Source: "gone.txt", QuarantineRoot: quarantine, ExpectedRevision: snap.Revision,
	}, mutationFixtureLimit)
	must(t, err)
	defer p.Close()

	rc, err := p.Publish(ctx)
	must(t, err)
	if rc.Stage != StageDone {
		t.Fatalf("receipt = %+v", rc)
	}
	must(t, p.CleanupPublishedStage())
	must(t, p.Close())
	missingMutationFile(t, sourcePath)
	if entries, err := os.ReadDir(quarantine); err != nil || len(entries) != 0 {
		t.Fatalf("CleanupPublishedStage leaked container: %v %v", entries, err)
	}
}

func TestFileMutationDeleteCrossDeviceAndRemountedVolumeMatching(t *testing.T) {
	root, dir := fixture(t)
	ctx := context.Background()
	quarantine := filepath.Join(filepath.Dir(dir), "quarantine-remount")
	sourcePath := filepath.Join(dir, "item.bin")
	data := []byte("volume item bytes")
	must(t, os.WriteFile(sourcePath, data, 0600))
	snap, err := root.ReadChunk(ctx, "item.bin", 0, 1, "")
	must(t, err)

	p, err := root.PrepareFileMutation(ctx, FileMutationRequest{
		Kind: FileMutationDelete, Source: "item.bin", QuarantineRoot: quarantine, ExpectedRevision: snap.Revision,
	}, mutationFixtureLimit)
	must(t, err)
	plan := p.Plan()
	rc, err := p.Publish(ctx)
	must(t, err)
	if rc.Stage != StageDone {
		t.Fatalf("publish = %+v", rc)
	}
	must(t, p.CloseRetainingStage())

	opts := FileMutationObserveOptions{QuarantineRoot: quarantine, ReadOnlyMount: true}
	obs, err := root.VerifyFileMutationWithOptions(ctx, plan, mutationFixtureLimit, opts)
	must(t, err)
	if !obs.MatchesAfter(plan) || obs.MatchesBefore(plan) {
		t.Fatalf("read-only verify failed: %+v", obs)
	}

	syntheticPlan := plan
	syntheticPlan.Root.Dev = plan.Root.Dev + 100
	syntheticPlan.SourceParent.Dev = syntheticPlan.Root.Dev
	syntheticPlan.SourceBefore.Dev = syntheticPlan.Root.Dev
	syntheticPlan.Stage = &FileMutationStage{
		Namespace: FileMutationDirectory{Path: plan.Stage.Namespace.Path, Dev: syntheticPlan.Root.Dev, Ino: plan.Stage.Namespace.Ino},
		Container: FileMutationDirectory{Path: plan.Stage.Container.Path, Dev: syntheticPlan.Root.Dev, Ino: plan.Stage.Container.Ino},
		Slot:      plan.Stage.Slot,
	}
	if _, err := root.ObserveFileMutationWithOptions(ctx, syntheticPlan, mutationFixtureLimit, FileMutationObserveOptions{QuarantineRoot: quarantine}); !errors.Is(err, ErrRootChanged) {
		t.Fatalf("strict dev check accepted mismatched device: %v", err)
	}
	remountOpts := FileMutationObserveOptions{QuarantineRoot: quarantine, AllowRemountedVolume: true, ReadOnlyMount: true}
	remountObs, err := root.VerifyFileMutationWithOptions(ctx, syntheticPlan, mutationFixtureLimit, remountOpts)
	must(t, err)
	if remountObs.MatchesAfter(syntheticPlan) || !remountObs.MatchesAfterWithDevice(syntheticPlan, root.RootDevice()) {
		t.Fatalf("remounted device matching unexpected: %+v", remountObs)
	}
	must(t, root.CleanupMutationStage(ctx, plan, quarantine))

	cross := &PreparedFileMutation{
		root: root,
		plan: FileMutationPlan{Kind: FileMutationDelete, SourceBefore: CreateTreeEffect{Dev: plan.Root.Dev + 1}},
	}
	err = cross.prepareQuarantine(quarantine)
	_ = cross.dirs.close()
	if !errors.Is(err, syscall.EXDEV) {
		t.Fatalf("cross-device quarantine err = %v, want EXDEV", err)
	}
}
