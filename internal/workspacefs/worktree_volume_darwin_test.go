package workspacefs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const testVolumeUUID = "6B90D1E6-A433-4F86-9901-15C0AD15DB63"

type testVolumeDriver struct {
	mount        WorktreeVolumeMount
	uuid         string
	writes       int
	freeze       int
	createCount  int
	createErr    error
	detachErr    error
	roAttachErr  error
	afterROError bool
}

func (driver *testVolumeDriver) create(_ context.Context, path, _ string, _ int64) error {
	driver.createCount++
	if err := os.WriteFile(path, []byte("owned synthetic image"), 0600); err != nil {
		return err
	}
	return driver.createErr
}

func (driver *testVolumeDriver) observe(context.Context, WorktreeVolume) (WorktreeVolumeMount, string, error) {
	return driver.mount, driver.uuid, nil
}

func (driver *testVolumeDriver) attach(_ context.Context, _, _ string, readonly bool) error {
	if readonly {
		driver.freeze++
		if driver.roAttachErr != nil && !driver.afterROError {
			return driver.roAttachErr
		}
		driver.mount = WorktreeVolumeReadMount
		return driver.roAttachErr
	}
	driver.writes++
	driver.mount = WorktreeVolumeWriteMount
	return nil
}

func (driver *testVolumeDriver) detach(context.Context, string) error {
	if driver.detachErr != nil {
		return driver.detachErr
	}
	driver.mount = WorktreeVolumeNotMounted
	return nil
}

func volumeTestParent(t *testing.T) string {
	t.Helper()
	parent, err := os.MkdirTemp("/private/tmp", "aw-volume-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Remove(parent)
	})
	return parent
}

func TestWorktreeVolumeTransitionAndRecovery(t *testing.T) {
	parent := volumeTestParent(t)
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Join(parent, "volume-attempt")) })
	driver := &testVolumeDriver{mount: WorktreeVolumeNotMounted, uuid: testVolumeUUID}
	first, err := createWorktreeVolume(t.Context(), parent, "attempt", 256<<20, driver)
	if err != nil || first.Phase != WorktreeVolumeWritable || first.Mount != WorktreeVolumeWriteMount {
		t.Fatalf("first volume: %+v, %v", first, err)
	}
	again, err := createWorktreeVolume(t.Context(), parent, "attempt", 256<<20, driver)
	if err != nil || first != again || driver.createCount != 1 || driver.writes != 1 {
		t.Fatalf("retry: %+v, %v, create=%d write mounts=%d", again, err, driver.createCount, driver.writes)
	}
	if _, err := sealWorktreeVolume(t.Context(), parent, "attempt", "unrelated-generation", driver); !errors.Is(err, ErrWorktreeVolumeChanged) {
		t.Fatalf("stale generation: %v", err)
	}

	driver.detachErr = ErrWorktreeVolumeBusy
	busy, err := sealWorktreeVolume(t.Context(), parent, "attempt", first.Generation, driver)
	if !errors.Is(err, ErrWorktreeVolumeBusy) || busy.Phase != WorktreeVolumeSealing ||
		busy.Mount != WorktreeVolumeWriteMount || driver.freeze != 0 {
		t.Fatalf("busy: %+v, %v", busy, err)
	}
	if _, err := createWorktreeVolume(t.Context(), parent, "attempt", 256<<20, driver); !errors.Is(err, ErrWorktreeVolumeChanged) {
		t.Fatalf("reopening sealing volume: %v", err)
	}

	driver.detachErr = nil
	driver.roAttachErr = errors.New("response lost")
	driver.afterROError = true
	partial, err := sealWorktreeVolume(t.Context(), parent, "attempt", first.Generation, driver)
	if !errors.Is(err, ErrWorktreeVolumeUnknown) || partial.Phase != WorktreeVolumeSealed ||
		driver.mount != WorktreeVolumeReadMount {
		t.Fatalf("interrupted review attach: %+v, %v", partial, err)
	}
	adopted, err := sealWorktreeVolume(t.Context(), parent, "attempt", first.Generation, driver)
	if err != nil || adopted.Phase != WorktreeVolumeReview ||
		adopted.Mount != WorktreeVolumeReadMount || driver.freeze != 1 || driver.writes != 1 {
		t.Fatalf("review restart: %+v, %v", adopted, err)
	}
	if adopted.WritablePath == adopted.ReviewPath || adopted.VolumeUUID != testVolumeUUID {
		t.Fatalf("unexpected mounted identity: %+v", adopted)
	}
}

func TestWorktreeVolumeDoesNotReopenMissingWritableMount(t *testing.T) {
	parent := volumeTestParent(t)
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Join(parent, "volume-attempt")) })
	driver := &testVolumeDriver{mount: WorktreeVolumeNotMounted, uuid: testVolumeUUID}
	volume, err := createWorktreeVolume(t.Context(), parent, "attempt", 256<<20, driver)
	if err != nil {
		t.Fatal(err)
	}
	driver.detachErr = ErrWorktreeVolumeBusy
	if _, err := sealWorktreeVolume(t.Context(), parent, "attempt", volume.Generation, driver); !errors.Is(err, ErrWorktreeVolumeBusy) {
		t.Fatalf("busy: %v", err)
	}
	driver.mount = WorktreeVolumeNotMounted
	actual, err := sealWorktreeVolume(t.Context(), parent, "attempt", volume.Generation, driver)
	if !errors.Is(err, ErrWorktreeVolumeUnknown) || actual.Phase != WorktreeVolumeSealing ||
		driver.writes != 1 || driver.freeze != 0 {
		t.Fatalf("unconfirmed absence: %+v, %v, driver: %+v", actual, err, driver)
	}
	recovered, err := recoverWorktreeVolume(t.Context(), parent, "attempt", volume.Generation, driver)
	if err != nil || recovered.Phase != WorktreeVolumeSealed || recovered.Fence != WorktreeVolumeObservedDetached {
		t.Fatalf("explicit no-attachment recovery: %+v, %v", recovered, err)
	}
	if _, err := createWorktreeVolume(t.Context(), parent, "attempt", 256<<20, driver); !errors.Is(err, ErrWorktreeVolumeChanged) {
		t.Fatalf("reopened a fenced writable slot: %v", err)
	}
}

func TestWorktreeVolumeRecoversInterruptedImageCreationWithNewGeneration(t *testing.T) {
	parent := volumeTestParent(t)
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Join(parent, "volume-attempt")) })
	driver := &testVolumeDriver{mount: WorktreeVolumeNotMounted, uuid: testVolumeUUID, createErr: errors.New("lost response")}
	pending, err := createWorktreeVolume(t.Context(), parent, "attempt", 256<<20, driver)
	if !errors.Is(err, ErrWorktreeVolumeUnknown) || pending.Phase != WorktreeVolumeCreating {
		t.Fatalf("partial creation: %+v, %v", pending, err)
	}
	next, err := recoverWorktreeVolume(t.Context(), parent, "attempt", pending.Generation, driver)
	if err != nil || next.Phase != WorktreeVolumeCreating || next.Generation == pending.Generation ||
		next.ImagePath == pending.ImagePath || next.WritablePath == pending.WritablePath {
		t.Fatalf("new generation: %+v, %v", next, err)
	}
	if _, err := os.Stat(pending.ImagePath); err != nil {
		t.Fatalf("interrupted image not preserved: %v", err)
	}
	driver.createErr = nil
	current, err := createWorktreeVolume(t.Context(), parent, "attempt", 256<<20, driver)
	if err != nil || current.Phase != WorktreeVolumeWritable || current.Generation != next.Generation ||
		driver.createCount != 2 || driver.writes != 1 {
		t.Fatalf("fresh image after recovery: %+v, %v, driver=%+v", current, err, driver)
	}
}

func TestWorktreeVolumeRejectsReplacedBacking(t *testing.T) {
	parent := volumeTestParent(t)
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Join(parent, "volume-attempt")) })
	driver := &testVolumeDriver{mount: WorktreeVolumeNotMounted, uuid: testVolumeUUID}
	volume, err := createWorktreeVolume(t.Context(), parent, "attempt", 256<<20, driver)
	if err != nil {
		t.Fatal(err)
	}
	moved := volume.ImagePath + ".moved"
	if err := os.Rename(volume.ImagePath, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(volume.ImagePath, []byte("different synthetic image"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := sealWorktreeVolume(t.Context(), parent, "attempt", volume.Generation, driver); !errors.Is(err, ErrWorktreeVolumeChanged) {
		t.Fatalf("backing replacement: %v", err)
	}
	if driver.freeze != 0 || driver.mount != WorktreeVolumeWriteMount {
		t.Fatalf("acted on the replacement image: %+v", driver)
	}
}

func TestFindVolumeAttachmentRejectsConflicts(t *testing.T) {
	volume := WorktreeVolume{ImagePath: "/private/tmp/image", WritablePath: "/private/tmp/write", ReviewPath: "/private/tmp/review"}
	wrap := func(items string) []byte {
		return []byte(`<plist version="1.0"><dict><key>images</key><array>` + items + `</array></dict></plist>`)
	}
	volumeRow := func(image, mount string) string {
		return fmt.Sprintf(`<dict><key>image-path</key><string>%s</string><key>system-entities</key><array><dict>
<key>dev-entry</key><string>/dev/disk9s1</string><key>mount-point</key><string>%s</string></dict></array></dict>`, image, mount)
	}
	matching := volumeRow(volume.ImagePath, volume.WritablePath)
	if actual, err := findVolumeAttachment(wrap(matching), volume); err != nil || actual.path != volume.WritablePath {
		t.Fatalf("known attachment: %+v, %v", actual, err)
	}
	for _, test := range []struct {
		raw  string
		want error
	}{
		{volumeRow("/private/tmp/foreign", volume.WritablePath), ErrWorktreeVolumeChanged},
		{volumeRow(volume.ImagePath, "/private/tmp/foreign"), ErrWorktreeVolumeChanged},
		{matching + matching, ErrWorktreeVolumeChanged},
		{`<dict><key>image-path</key><string>/private/tmp/image</string><key>system-entities</key><array/></dict>`, ErrWorktreeVolumeUnknown},
	} {
		if _, err := findVolumeAttachment(wrap(test.raw), volume); !errors.Is(err, test.want) {
			t.Fatalf("wanted %v from %s, got %v", test.want, test.raw, err)
		}
	}
}

func TestDarwinWorktreeVolumeReal(t *testing.T) {
	if os.Getenv("AW_TEST_DARWIN_VOLUME") != "1" {
		t.Skip("set AW_TEST_DARWIN_VOLUME=1 to test a freshly created synthetic APFS image")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	parent := volumeTestParent(t)
	t.Logf("private image parent: %s", parent)
	var volume WorktreeVolume
	t.Cleanup(func() {
		if volume.Generation == "" {
			return
		}
		recoverCtx, stop := context.WithTimeout(context.Background(), 35*time.Second)
		defer stop()
		sealed, err := SealWorktreeVolume(recoverCtx, parent, "synthetic", volume.Generation)
		if err == nil {
			_, err = UnmountWorktreeVolumeReview(recoverCtx, parent, "synthetic", sealed.Generation)
		}
		if err != nil {
			t.Errorf("synthetic image preserved for recovery: %s: %v", parent, err)
			return
		}
		if !t.Failed() {
			if err := os.RemoveAll(filepath.Join(parent, "volume-synthetic")); err != nil {
				t.Errorf("remove detached synthetic image directory: %v", err)
			}
		}
	})
	created, err := CreateWorktreeVolume(ctx, parent, "synthetic", 256<<20)
	volume = created
	if err != nil {
		t.Fatalf("create: %+v, %v", volume, err)
	}

	source := filepath.Join(parent, "fixture-source")
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	git := func(repo string, args ...string) string {
		t.Helper()
		args = append([]string{"-C", repo, "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false",
			"-c", "user.name=Workspace Fixture", "-c", "user.email=fixture@example.invalid"}, args...)
		cmd := exec.CommandContext(ctx, "/usr/bin/git", args...)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + parent, "GIT_CONFIG_NOSYSTEM=1",
			"GIT_CONFIG_GLOBAL=/dev/null", "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0"}
		result, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, result, err)
		}
		return strings.TrimSpace(string(result))
	}
	git(source, "init", "-q")
	var content strings.Builder
	for number := 1; number <= 60; number++ {
		fmt.Fprintf(&content, "fixture line %02d\n", number)
	}
	if err := os.WriteFile(filepath.Join(source, "payload.txt"), []byte(content.String()), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, ".gitattributes"), []byte("payload.txt filter=fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git(source, "add", "--", "payload.txt", ".gitattributes")
	git(source, "commit", "-qm", "fixture base")
	head := git(source, "rev-parse", "HEAD")
	git(source, "config", "filter.fixture.smudge", "touch "+filepath.Join(parent, "filter-executed"))
	sourceRegistry := git(source, "worktree", "list", "--porcelain")
	checkout, err := MaterializeWorktreeVolume(ctx, parent, "synthetic", volume.Generation, source, head)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := MaterializeWorktreeVolume(ctx, parent, "synthetic", volume.Generation, source, head)
	if err != nil || replay != checkout || checkout.RootIdentity == "" {
		t.Fatalf("materialized retry: %+v, %v", replay, err)
	}
	writable, err := InspectWritableWorktreeVolumeCheckout(ctx, parent, "synthetic", volume.Generation)
	if err != nil || writable != checkout {
		t.Fatalf("writable checkout inspection: %+v, %v", writable, err)
	}
	if _, err := InspectWritableWorktreeVolumeCheckout(ctx, parent, "synthetic", "unrelated-generation"); !errors.Is(err, ErrWorktreeVolumeChanged) {
		t.Fatalf("wrong writable generation: %v", err)
	}
	if _, err := os.Stat(filepath.Join(parent, "filter-executed")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source filter ran: %v", err)
	}
	if git(source, "rev-parse", "HEAD") != head || git(source, "worktree", "list", "--porcelain") != sourceRegistry {
		t.Fatal("source repository modified")
	}
	file := filepath.Join(checkout.WorktreePath, "payload.txt")
	if err := os.WriteFile(file, []byte(strings.Replace(content.String(), "fixture line 05", "changed near the start", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	handle, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	busy, err := SealWorktreeVolume(ctx, parent, "synthetic", volume.Generation)
	if !errors.Is(err, ErrWorktreeVolumeBusy) || busy.Phase != WorktreeVolumeSealing ||
		busy.Mount != WorktreeVolumeWriteMount {
		t.Fatalf("volume with open write handle: %+v, %v", busy, err)
	}
	if _, err := handle.WriteString("synthetic edit while busy\n"); err != nil {
		t.Fatal(err)
	}
	if err := handle.Sync(); err != nil {
		t.Fatal(err)
	}
	if err := handle.Close(); err != nil {
		t.Fatal(err)
	}
	sealed, err := SealWorktreeVolume(ctx, parent, "synthetic", volume.Generation)
	if err != nil || sealed.Phase != WorktreeVolumeReview || sealed.Mount != WorktreeVolumeReadMount ||
		sealed.VolumeUUID != volume.VolumeUUID || sealed.ReviewPath == volume.WritablePath {
		t.Fatalf("seal: %+v, %v", sealed, err)
	}
	if _, err := os.OpenFile(file, os.O_WRONLY, 0); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("retired write path: %v", err)
	}
	if _, err := InspectWritableWorktreeVolumeCheckout(ctx, parent, "synthetic", volume.Generation); !errors.Is(err, ErrWorktreeVolumeChanged) {
		t.Fatalf("sealed generation became writable: %v", err)
	}
	var patch strings.Builder
	snapshot, err := VisitWorktreeVolumeDiff(ctx, parent, "synthetic", volume.Generation, false, func(_ WorktreeVolumeSnapshot, diff WorktreeDiff) error {
		return diff.WritePatch(&patch)
	})
	if err != nil || snapshot.Head != head || snapshot.RootIdentity != checkout.RootIdentity ||
		snapshot.WorktreePath == checkout.WorktreePath || !commitID.MatchString(snapshot.Tree) ||
		snapshot.SnapshotIdentity == "" || strings.Count(patch.String(), "\n@@ ") != 2 ||
		!strings.Contains(patch.String(), "synthetic edit while busy") || !strings.Contains(patch.String(), "changed near the start") {
		t.Fatalf("review snapshot: %+v, %v", snapshot, err)
	}
	var againPatch strings.Builder
	again, err := VisitWorktreeVolumeDiff(ctx, parent, "synthetic", volume.Generation, false, func(_ WorktreeVolumeSnapshot, diff WorktreeDiff) error {
		return diff.WritePatch(&againPatch)
	})
	if err != nil || again.SnapshotIdentity != snapshot.SnapshotIdentity || againPatch.String() != patch.String() {
		t.Fatalf("snapshot retry: %+v, %v", again, err)
	}
	if file, err := os.OpenFile(filepath.Join(snapshot.WorktreePath, "payload.txt"), os.O_WRONLY, 0); !errors.Is(err, unix.EROFS) {
		if file != nil {
			_ = file.Close()
		}
		t.Fatalf("readonly file: %v", err)
	}
	if list := git(snapshot.MirrorPath, "worktree", "list", "--porcelain"); !strings.Contains(list, "worktree "+snapshot.WorktreePath+"\n") {
		t.Fatalf("reattached worktree registry: %s", list)
	}
	t.Logf("fixture snapshot: uuid=%s root=%s base=%s tree=%s snapshot=%s hunks=%d",
		sealed.VolumeUUID, snapshot.RootIdentity, snapshot.Head, snapshot.Tree, snapshot.SnapshotIdentity, strings.Count(patch.String(), "\n@@ "))
	resolved, err := InspectWorktreeVolume(ctx, parent, "synthetic")
	if err != nil || resolved != sealed {
		t.Fatalf("review inspection: %+v, %v", resolved, err)
	}
	detached, err := UnmountWorktreeVolumeReview(ctx, parent, "synthetic", volume.Generation)
	if err != nil || detached.Phase != WorktreeVolumeSealed || detached.Mount != WorktreeVolumeNotMounted {
		t.Fatalf("review detach: %+v, %v", detached, err)
	}
	remounted, err := SealWorktreeVolume(ctx, parent, "synthetic", volume.Generation)
	if err != nil || remounted != sealed {
		t.Fatalf("recovered review: %+v, %v", remounted, err)
	}
	git(source, "config", "--remove-section", "filter.fixture")
	branch := git(source, "symbolic-ref", "HEAD")
	if _, err := PrepareWorktreeVolumeCommit(ctx, source, parent, "synthetic", volume.Generation,
		strings.Repeat("0", 64), reviewApplication(branch, head, snapshot.Tree)); !errors.Is(err, ErrWorktreeReviewChanged) {
		t.Fatalf("invalid snapshot identity: %v", err)
	}
	pinned, err := PrepareWorktreeVolumeCommit(ctx, source, parent, "synthetic", volume.Generation,
		snapshot.SnapshotIdentity, reviewApplication(branch, head, snapshot.Tree))
	if err != nil || !commitID.MatchString(pinned) || git(source, "rev-parse", "HEAD") != head {
		t.Fatalf("prepare compare-and-swap commit without touching the target ref: %s, %v", pinned, err)
	}
	pinnedRetry, err := PrepareWorktreeVolumeCommit(ctx, source, parent, "synthetic", volume.Generation,
		snapshot.SnapshotIdentity, reviewApplication(branch, head, snapshot.Tree))
	if err != nil || pinnedRetry != pinned {
		t.Fatalf("prepare retry: %s %v", pinnedRetry, err)
	}
	if err := os.WriteFile(filepath.Join(source, "uncommitted.txt"), []byte("keep this uncommitted file\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ApplyWorktreeCommit(ctx, source, branch, head, pinned); !errors.Is(err, ErrWorktreeUnapplied) ||
		git(source, "rev-parse", "HEAD") != head {
		t.Fatalf("dirty target should remain unchanged: %v", err)
	}
	if err := os.Remove(filepath.Join(source, "uncommitted.txt")); err != nil {
		t.Fatal(err)
	}
	if err := ApplyWorktreeCommit(ctx, source, branch, head, pinned); err != nil {
		t.Fatalf("apply approved snapshot: %v", err)
	}
	if git(source, "rev-parse", "HEAD", "HEAD^{tree}", "HEAD^") != strings.Join([]string{pinned, snapshot.Tree, head}, "\n") ||
		git(source, "status", "--porcelain") != "" {
		t.Fatal("applied branch and checkout must exactly match the reviewed tree")
	}
	t.Logf("fixture application: commit=%s parent=%s tree=%s", pinned, head, snapshot.Tree)
	t.Logf("fixture volume UUID %s, busy and read-only review round trip verified", sealed.VolumeUUID)
}
