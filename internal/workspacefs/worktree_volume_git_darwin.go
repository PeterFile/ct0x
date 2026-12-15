package workspacefs

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"agentworkspace/internal/domain"
)

type volumeCheckoutJournal struct {
	Source         string                `json:"source"`
	SourceIdentity volumeBackingIdentity `json:"source_identity"`
	Base           string                `json:"base"`
	Root           volumeBackingIdentity `json:"root"`
}

func MaterializeWorktreeVolume(ctx context.Context, parent string, attemptID domain.ID, generation, source, base string) (WorktreeVolumeCheckout, error) {
	return MaterializeWorktreeVolumeFrom(ctx, parent, attemptID, generation, source, base, nil)
}

func MaterializeWorktreeVolumeFrom(ctx context.Context, parent string, attemptID domain.ID, generation, source, base string, prior *WorktreeContinuation) (WorktreeVolumeCheckout, error) {
	if !commitID.MatchString(base) {
		return WorktreeVolumeCheckout{}, ErrWorktreeReviewChanged
	}
	control, err := openVolumeControl(parent, attemptID, false, darwinWorktreeVolumeDriver{run: runWorktreeVolumeTool})
	if err != nil {
		return WorktreeVolumeCheckout{}, err
	}
	defer control.lock.Close()
	volume, _, err := control.observe(ctx)
	if err != nil {
		return WorktreeVolumeCheckout{}, err
	}
	if volume.Generation != generation || volume.Phase != WorktreeVolumeWritable || volume.Mount != WorktreeVolumeWriteMount {
		return WorktreeVolumeCheckout{}, ErrWorktreeVolumeChanged
	}

	gitBinary, err := volumeAppleGit(ctx, control.dir)
	if err != nil {
		return WorktreeVolumeCheckout{}, err
	}
	source, identity, format, err := volumeSource(ctx, gitBinary, source, base, control.dir)
	if err != nil {
		return WorktreeVolumeCheckout{}, err
	}
	if prior != nil {
		if err := prior.checkSource(ctx, source, base); err != nil {
			return WorktreeVolumeCheckout{}, err
		}
	}
	if control.state.Checkout == nil {
		control.state.Checkout = &volumeCheckoutJournal{Source: source, SourceIdentity: identity, Base: base}
		if err := control.save(); err != nil {
			return WorktreeVolumeCheckout{}, err
		}
	} else if existing := control.state.Checkout; existing.Source != source || existing.SourceIdentity != identity || existing.Base != base {
		return WorktreeVolumeCheckout{}, ErrWorktreeVolumeChanged
	}
	destination := filepath.Join(volume.WritablePath, "checkout")
	if _, err := os.Lstat(destination); errors.Is(err, os.ErrNotExist) {
		if control.state.Checkout.Root != (volumeBackingIdentity{}) {
			return WorktreeVolumeCheckout{}, ErrWorktreeVolumeChanged
		}
		if err := buildVolumeCheckout(ctx, gitBinary, control.dir, volume.WritablePath, source, base, format, destination, prior); err != nil {
			return WorktreeVolumeCheckout{}, err
		}
	} else if err != nil {
		return WorktreeVolumeCheckout{}, err
	} else if prior != nil {
		return WorktreeVolumeCheckout{}, ErrWorktreeVolumeChanged
	}
	checked, err := checkVolumeCheckout(ctx, volume, volume.WritablePath, control.dir, *control.state.Checkout)
	if err != nil {
		return WorktreeVolumeCheckout{}, err
	}
	if control.state.Checkout.Root == (volumeBackingIdentity{}) {
		root, err := volumePathIdentity(checked.WorktreePath)
		if err != nil {
			return WorktreeVolumeCheckout{}, err
		}
		control.state.Checkout.Root = root
		if err := control.save(); err != nil {
			return WorktreeVolumeCheckout{}, err
		}
	}
	return checked, nil
}

func InspectWritableWorktreeVolumeCheckout(ctx context.Context, parent string, attemptID domain.ID, generation string) (WorktreeVolumeCheckout, error) {
	control, err := openVolumeControl(parent, attemptID, false, darwinWorktreeVolumeDriver{run: runWorktreeVolumeTool})
	if err != nil {
		return WorktreeVolumeCheckout{}, err
	}
	defer control.lock.Close()
	volume, _, err := control.observe(ctx)
	if err != nil {
		return WorktreeVolumeCheckout{}, err
	}
	checkout := control.state.Checkout
	if volume.Generation != generation || volume.Phase != WorktreeVolumeWritable || volume.Mount != WorktreeVolumeWriteMount ||
		checkout == nil || checkout.Root == (volumeBackingIdentity{}) {
		return WorktreeVolumeCheckout{}, ErrWorktreeVolumeChanged
	}
	return checkVolumeCheckout(ctx, volume, volume.WritablePath, control.dir, *checkout)
}

func InspectWorktreeVolumeSnapshot(ctx context.Context, parent string, attemptID domain.ID, generation string) (WorktreeVolumeSnapshot, error) {
	return withWorktreeVolumeSnapshot(ctx, parent, attemptID, generation, false, nil)
}

func VisitWorktreeVolumeDiff(ctx context.Context, parent string, attemptID domain.ID, generation string, live bool,
	inspect func(WorktreeVolumeSnapshot, WorktreeDiff) error,
) (WorktreeVolumeSnapshot, error) {
	return withWorktreeVolumeSnapshot(ctx, parent, attemptID, generation, live,
		func(snapshot WorktreeVolumeSnapshot, command func(...string) *exec.Cmd, _ string, _ volumeCheckoutJournal) error {
			return inspect(snapshot, WorktreeDiff{base: snapshot.BaseCommit, tree: snapshot.Tree, command: command})
		})
}

func withWorktreeVolumeSnapshot(ctx context.Context, parent string, attemptID domain.ID, generation string, live bool,
	consume func(WorktreeVolumeSnapshot, func(...string) *exec.Cmd, string, volumeCheckoutJournal) error,
) (WorktreeVolumeSnapshot, error) {
	control, err := openVolumeControl(parent, attemptID, false, darwinWorktreeVolumeDriver{run: runWorktreeVolumeTool})
	if err != nil {
		return WorktreeVolumeSnapshot{}, err
	}
	defer control.lock.Close()
	return control.withSnapshot(ctx, generation, live, consume)
}

func (control *volumeControl) withSnapshot(ctx context.Context, generation string, live bool,
	consume func(WorktreeVolumeSnapshot, func(...string) *exec.Cmd, string, volumeCheckoutJournal) error,
) (WorktreeVolumeSnapshot, error) {
	volume, _, err := control.observe(ctx)
	if err != nil {
		return WorktreeVolumeSnapshot{}, err
	}
	checkout := control.state.Checkout
	phase, mount, path := WorktreeVolumeReview, WorktreeVolumeReadMount, volume.ReviewPath
	if live {
		phase, mount, path = WorktreeVolumeWritable, WorktreeVolumeWriteMount, volume.WritablePath
	}
	if volume.Generation != generation || volume.Phase != phase || volume.Mount != mount || checkout == nil || checkout.Root == (volumeBackingIdentity{}) {
		return WorktreeVolumeSnapshot{}, ErrWorktreeVolumeChanged
	}
	work, err := checkVolumeCheckout(ctx, volume, path, control.dir, *checkout)
	if err != nil {
		return WorktreeVolumeSnapshot{}, err
	}
	return inspectVolumeGitSnapshot(ctx, work, control.dir, func(snapshot WorktreeVolumeSnapshot, command func(...string) *exec.Cmd, temp string) error {
		confirmed, _, err := control.observe(ctx)
		if err != nil || confirmed != volume {
			return errors.Join(ErrWorktreeVolumeChanged, err)
		}
		if consume != nil {
			return consume(snapshot, command, temp, *checkout)
		}
		return nil
	})
}

func WorktreeVolumeSourceBranch(ctx context.Context, source string) (string, error) {
	return worktreeBranch(ctx, source)
}

func PrepareWorktreeVolumeCommit(ctx context.Context, source, parent string, attemptID domain.ID, generation, snapshotID string, application domain.WorktreeApplication) (string, error) {
	if !commitID.MatchString(application.BaseCommit) || !commitID.MatchString(application.Tree) || len(snapshotID) != sha256.Size*2 {
		return "", ErrWorktreeReviewChanged
	}
	source, err := exactWorktreeRoot(ctx, source)
	if err != nil {
		return "", err
	}
	var commit string
	_, err = withWorktreeVolumeSnapshot(ctx, parent, attemptID, generation, false, func(snapshot WorktreeVolumeSnapshot, command func(...string) *exec.Cmd, scratch string, bound volumeCheckoutJournal) error {
		sourceIdentity, err := volumePathIdentity(source)
		if err != nil || source != bound.Source || sourceIdentity != bound.SourceIdentity ||
			snapshot.BaseCommit != application.BaseCommit || snapshot.Tree != application.Tree || snapshot.SnapshotIdentity != snapshotID {
			return errors.Join(ErrWorktreeReviewChanged, err)
		}
		commit, err = prepareReviewedWorktreeCommit(ctx, source, attemptID, application, func() error {
			return promoteVolumeObjects(ctx, source, command, scratch, application.Tree)
		})
		return err
	})
	if err != nil {
		return "", err
	}
	return commit, nil
}

func promoteVolumeObjects(ctx context.Context, source string, command func(...string) *exec.Cmd, temp, tree string) error {
	file, err := os.CreateTemp(temp, "approved.pack-")
	if err != nil {
		return err
	}
	defer file.Close()
	pack := command("pack-objects", "--stdout", "--revs", "--local", "--no-sparse", "--quiet")
	pack.Stdin = strings.NewReader(tree + "\n")
	if err := runWorktreeGit(pack, struct{ io.Writer }{file}); err != nil {
		return err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	unpack := worktreeGitCommand(ctx, source, "", "unpack-objects", "-q", "--strict")
	unpack.Stdin = file
	if err := runWorktreeGit(unpack, io.Discard); err != nil {
		return err
	}
	verify := worktreeGitCommand(ctx, source, "", "rev-list", "--quiet", "--objects", "--no-object-names", "--missing=error", tree)
	return runWorktreeGit(verify, io.Discard)
}

func volumeSource(ctx context.Context, gitBinary, source, base, scratch string) (string, volumeBackingIdentity, string, error) {
	source, _, _, err := ResolveRoot(source)
	if err != nil {
		return "", volumeBackingIdentity{}, "", err
	}
	common := filepath.Join(source, ".git")
	if err := checkVolumeDirectory(common); err != nil {
		return "", volumeBackingIdentity{}, "", errors.Join(ErrWorktreeUnavailable, err)
	}
	objects := filepath.Join(common, "objects")
	if err := checkVolumeDirectory(objects); err != nil {
		return "", volumeBackingIdentity{}, "", err
	}
	if _, err := os.Lstat(filepath.Join(objects, "info", "alternates")); !errors.Is(err, os.ErrNotExist) {
		return "", volumeBackingIdentity{}, "", errors.Join(ErrWorktreeUnavailable, err)
	}
	sourceGit := func(args ...string) (string, error) {
		return worktreeGitResult(volumeSourceGit(ctx, gitBinary, source, scratch, args...))
	}
	top, err := sourceGit("rev-parse", "--show-toplevel")
	if err != nil || strings.TrimSpace(top) != source {
		return "", volumeBackingIdentity{}, "", errors.Join(ErrWorktreeUnavailable, err)
	}
	actual, err := sourceGit("rev-parse", "--verify", base+"^{commit}")
	if err != nil || strings.TrimSpace(actual) != base {
		return "", volumeBackingIdentity{}, "", errors.Join(ErrWorktreeReviewChanged, err)
	}
	format, err := sourceGit("rev-parse", "--show-object-format")
	format = strings.TrimSpace(format)
	if err != nil || (format != "sha1" && format != "sha256") {
		return "", volumeBackingIdentity{}, "", errors.Join(ErrWorktreeUnavailable, err)
	}
	identity, err := volumePathIdentity(source)
	return source, identity, format, err
}

func buildVolumeCheckout(ctx context.Context, gitBinary, scratch, volume, source, base, format, destination string, prior *WorktreeContinuation) error {
	stage, err := os.MkdirTemp(volume, ".checkout-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	mirror := filepath.Join(stage, "mirror")
	work, err := os.CreateTemp(scratch, "base-pack-")
	if err != nil {
		return err
	}
	defer os.Remove(work.Name())
	defer work.Close()
	if _, err := worktreeGitResult(volumeGit(ctx, stage, scratch, "init", "--bare", "--template=", "--object-format="+format, "--", mirror)); err != nil {
		return err
	}
	pack := volumeSourceGit(ctx, gitBinary, source, scratch, "pack-objects", "--stdout", "--revs", "--quiet")
	pack.Stdin = strings.NewReader(base + "\n")
	if err := runWorktreeGit(pack, struct{ io.Writer }{work}); err != nil {
		return err
	}
	if _, err := work.Seek(0, io.SeekStart); err != nil {
		return err
	}
	index := volumeGit(ctx, mirror, scratch, "index-pack", "--stdin", "--strict")
	index.Stdin = work
	if _, err := worktreeGitResult(index); err != nil {
		return err
	}
	if err := checkWorktreeLFS(func(args ...string) *exec.Cmd {
		return volumeGit(ctx, mirror, scratch, args...)
	}, base); err != nil {
		return err
	}
	if _, err := worktreeGitResult(volumeGit(ctx, mirror, scratch, "worktree", "add", "--relative-paths", "--detach",
		"--", filepath.Join(stage, "worktree"), base)); err != nil {
		return err
	}
	if prior != nil {
		temp, err := os.MkdirTemp(scratch, "resume-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(temp)
		if err := os.Mkdir(filepath.Join(temp, "objects"), 0700); err != nil {
			return err
		}
		command := volumeIndexCommand(func(args ...string) *exec.Cmd { return volumeGit(ctx, filepath.Join(stage, "worktree"), temp, args...) }, temp, mirror)
		if err := prior.restore(base, command); err != nil {
			return err
		}
	}
	if err := os.Rename(stage, destination); err != nil {
		return err
	}
	return syncVolumeDirectory(volume)
}

func checkVolumeCheckout(ctx context.Context, volume WorktreeVolume, mount, scratch string, expected volumeCheckoutJournal) (WorktreeVolumeCheckout, error) {
	base := filepath.Join(mount, "checkout")
	path, mirror := filepath.Join(base, "worktree"), filepath.Join(base, "mirror")
	for _, directory := range []string{base, path, mirror, filepath.Join(mirror, "objects")} {
		if err := checkVolumeDirectory(directory); err != nil {
			return WorktreeVolumeCheckout{}, err
		}
	}
	identity, err := volumePathIdentity(path)
	if err != nil || (expected.Root != (volumeBackingIdentity{}) && identity != expected.Root) {
		return WorktreeVolumeCheckout{}, errors.Join(ErrWorktreeVolumeChanged, err)
	}
	marker := filepath.Join(path, ".git")
	info, err := os.Lstat(marker)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1024 {
		return WorktreeVolumeCheckout{}, errors.Join(ErrWorktreeVolumeChanged, err)
	}
	file, err := os.ReadFile(marker)
	prefix, found := strings.CutPrefix(strings.TrimSpace(string(file)), "gitdir: ")
	if err != nil || !found || filepath.IsAbs(prefix) ||
		!strings.HasPrefix(filepath.Clean(filepath.Join(path, prefix)), mirror+string(os.PathSeparator)) {
		return WorktreeVolumeCheckout{}, errors.Join(ErrWorktreeVolumeChanged, err)
	}
	details, err := worktreeGitResult(volumeGit(ctx, path, scratch, "rev-parse", "--path-format=absolute",
		"--show-toplevel", "--git-common-dir", "HEAD", "--abbrev-ref", "HEAD"))
	if err != nil || strings.TrimSpace(details) != strings.Join([]string{path, mirror, expected.Base, "HEAD"}, "\n") {
		return WorktreeVolumeCheckout{}, errors.Join(ErrWorktreeReviewChanged, err)
	}
	registered, err := worktreeGitResult(volumeGit(ctx, mirror, scratch, "worktree", "list", "--porcelain", "-z"))
	if err != nil || !strings.Contains("\x00"+registered, "\x00worktree "+path+"\x00") {
		return WorktreeVolumeCheckout{}, errors.Join(ErrWorktreeVolumeChanged, err)
	}
	roots := struct {
		Generation string
		UUID       string
		Identity   volumeBackingIdentity
	}{volume.Generation, volume.VolumeUUID, identity}
	fingerprint, err := json.Marshal(roots)
	if err != nil {
		return WorktreeVolumeCheckout{}, err
	}
	return WorktreeVolumeCheckout{Volume: volume, WorktreePath: path, MirrorPath: mirror,
		BaseCommit: expected.Base, RootIdentity: fmt.Sprintf("%x", sha256.Sum256(fingerprint))}, nil
}

func inspectVolumeGitSnapshot(ctx context.Context, checked WorktreeVolumeCheckout, scratch string,
	consume func(WorktreeVolumeSnapshot, func(...string) *exec.Cmd, string) error,
) (WorktreeVolumeSnapshot, error) {
	temp, err := os.MkdirTemp(scratch, "review-")
	if err != nil {
		return WorktreeVolumeSnapshot{}, err
	}
	defer os.RemoveAll(temp)
	objects := filepath.Join(temp, "objects")
	if err := os.Mkdir(objects, 0700); err != nil {
		return WorktreeVolumeSnapshot{}, err
	}
	gitBinary, err := volumeAppleGit(ctx, scratch)
	if err != nil {
		return WorktreeVolumeSnapshot{}, err
	}
	snapshotGit := scopedVolumeSnapshotGit(ctx, gitBinary, checked, temp)
	flags := gitIndexFlags{start: true}
	if err := runWorktreeGit(snapshotGit("ls-files", "-v", "-z"), &flags); err != nil {
		return WorktreeVolumeSnapshot{}, err
	}
	if flags.hidden {
		return WorktreeVolumeSnapshot{}, ErrWorktreeDirty
	}
	command := volumeIndexCommand(snapshotGit, temp, checked.MirrorPath)
	for _, args := range [][]string{{"read-tree", checked.BaseCommit}, {"add", "-A", "--", "."}} {
		if _, err := worktreeGitResult(command(args...)); err != nil {
			return WorktreeVolumeSnapshot{}, err
		}
	}
	tree, err := worktreeGitResult(command("write-tree"))
	tree = strings.TrimSpace(tree)
	if err != nil || !commitID.MatchString(tree) {
		return WorktreeVolumeSnapshot{}, errors.Join(ErrWorktreeReviewChanged, err)
	}
	if err := checkWorktreeLFS(command, tree); err != nil {
		return WorktreeVolumeSnapshot{}, err
	}
	var paths []string
	diff := WorktreeDiff{base: checked.BaseCommit, tree: tree, command: command}
	validPaths := true
	if err := diff.walkChanges(false, func(change worktreeChange) {
		validPaths = validPaths && utf8.ValidString(change.path)
		paths = append(paths, change.path)
	}); err != nil {
		return WorktreeVolumeSnapshot{}, err
	}
	if !validPaths {
		return WorktreeVolumeSnapshot{}, ErrWorktreeReviewChanged
	}
	snapshotKey := fmt.Sprintf("%s:%s:%s", checked.RootIdentity, checked.BaseCommit, tree)
	snapshot := WorktreeVolumeSnapshot{WorktreeVolumeCheckout: checked, Head: checked.BaseCommit, Tree: tree, Paths: paths,
		SnapshotIdentity: fmt.Sprintf("%x", sha256.Sum256([]byte(snapshotKey)))}
	if err := consume(snapshot, command, temp); err != nil {
		return WorktreeVolumeSnapshot{}, err
	}
	return snapshot, nil
}

func volumeIndexCommand(git func(...string) *exec.Cmd, temp, mirror string) func(...string) *exec.Cmd {
	return func(args ...string) *exec.Cmd {
		cmd := git(args...)
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+filepath.Join(temp, "index"), "GIT_OBJECT_DIRECTORY="+filepath.Join(temp, "objects"),
			"GIT_ALTERNATE_OBJECT_DIRECTORIES="+strconv.Quote(filepath.Join(mirror, "objects")))
		return cmd
	}
}

func scopedVolumeSnapshotGit(ctx context.Context, binary string, checked WorktreeVolumeCheckout, temp string) func(...string) *exec.Cmd {
	var profile strings.Builder
	profile.WriteString("(version 1)\n(deny default)\n(allow sysctl-read)\n(allow process-fork)\n(allow process-info* (target same-sandbox))\n(allow signal (target same-sandbox))\n(allow file-read-metadata)\n(allow file-read* (literal \"/\") (literal \"/System/Volumes/Data\"))\n")
	fmt.Fprintf(&profile, "(allow process-exec (literal %q))\n", binary)
	for _, path := range []string{"/System", "/Library/Apple/System/Library", "/usr/lib", "/usr/share/icu", "/private/etc", checked.WorktreePath, checked.MirrorPath, temp} {
		fmt.Fprintf(&profile, "(allow file-read* (subpath %q))\n", path)
	}
	for _, path := range []string{binary, checked.WorktreePath, checked.MirrorPath, temp, "/dev/null", "/dev/urandom"} {
		for path != "/" {
			fmt.Fprintf(&profile, "(allow file-read-metadata (literal %q))\n", path)
			path = filepath.Dir(path)
		}
	}
	fmt.Fprintf(&profile, "(allow file-read* (literal %q) (literal \"/dev/null\") (literal \"/dev/urandom\"))\n", binary)
	fmt.Fprintf(&profile, "(allow file-write* (subpath %q) (literal \"/dev/null\"))\n", temp)
	return func(args ...string) *exec.Cmd {
		git := volumeGit(ctx, checked.WorktreePath, temp, args...)
		cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", append([]string{"-p", profile.String(), binary}, git.Args[1:]...)...)
		cmd.Env = git.Env
		return cmd
	}
}

func volumePathIdentity(path string) (volumeBackingIdentity, error) {
	var stat unix.Stat_t
	if err := unix.Lstat(path, &stat); err != nil {
		return volumeBackingIdentity{}, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFDIR || stat.Ino == 0 || stat.Btim.Sec <= 0 {
		return volumeBackingIdentity{}, ErrWorktreeVolumeChanged
	}
	return volumeBackingIdentity{Inode: stat.Ino, Birth: stat.Btim.Sec, Nanos: stat.Btim.Nsec}, nil
}

func checkVolumeDirectory(path string) error {
	_, err := volumePathIdentity(path)
	return err
}

func volumeGit(ctx context.Context, path, scratch string, args ...string) *exec.Cmd {
	prefix := []string{"--no-replace-objects", "-C", path,
		"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "core.attributesFile=/dev/null",
		"-c", "core.excludesFile=/dev/null", "-c", "core.autocrlf=false", "-c", "submodule.recurse=false",
		"-c", "protocol.allow=never", "-c", "core.usereplacerefs=false"}
	cmd := exec.CommandContext(ctx, "/usr/bin/git", append(prefix, args...)...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "HOME=" + scratch, "TMPDIR=" + scratch,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1",
		"GIT_TERMINAL_PROMPT=0", "GIT_GRAFT_FILE=/dev/null", "GIT_ATTR_NOSYSTEM=1", "GIT_ALLOW_PROTOCOL="}
	return cmd
}

func volumeAppleGit(ctx context.Context, scratch string) (string, error) {
	cmd := exec.CommandContext(ctx, "/usr/bin/xcrun", "--find", "git")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "HOME=" + scratch}
	output, err := worktreeGitResult(cmd)
	if err != nil {
		return "", err
	}
	path := strings.TrimSpace(output)
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", ErrWorktreeUnavailable
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(resolved)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return "", errors.Join(ErrWorktreeUnavailable, err)
	}
	return resolved, nil
}

func volumeSourceGit(ctx context.Context, binary, path, scratch string, args ...string) *exec.Cmd {
	git := volumeGit(ctx, path, scratch, args...)
	git.Args[0] = binary
	profile := "(version 1)\n(deny default)\n(allow sysctl-read)\n(allow process-fork)\n(allow process-info* (target same-sandbox))\n(allow signal (target same-sandbox))\n(allow file-read-metadata)\n" +
		"(allow file-write* (literal \"/dev/null\"))\n" +
		"(allow file-read* (literal \"/System/Volumes/Data\"))\n" +
		"(allow process-exec (literal " + strconv.Quote(binary) + ") (subpath \"/usr/bin\") (subpath \"/bin\"))\n"
	binDir := filepath.Dir(binary)
	if binDir != "/" && binDir != "/usr/bin" && binDir != "/bin" {
		profile += "(allow file-read* (subpath " + strconv.Quote(binDir) + "))\n"
		profile += "(allow process-exec (subpath " + strconv.Quote(binDir) + "))\n"
		if filepath.Base(binDir) == "bin" {
			toolRoot := filepath.Dir(binDir)
			if toolRoot != "/" && toolRoot != "/usr" && toolRoot != "/usr/local" {
				profile += "(allow file-read* (subpath " + strconv.Quote(toolRoot) + "))\n"
				profile += "(allow process-exec (subpath " + strconv.Quote(toolRoot) + "))\n"
			}
		}
	}
	for _, root := range []string{"/System", "/Library/Apple/System/Library", "/usr", "/private/etc", "/dev", path} {
		profile += "(allow file-read* (subpath " + strconv.Quote(root) + "))\n"
	}
	for _, name := range []string{path, binary} {
		for {
			profile += "(allow file-read* (literal " + strconv.Quote(name) + "))\n"
			if name == "/" {
				break
			}
			name = filepath.Dir(name)
		}
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", append([]string{"-p", profile}, git.Args...)...)
	cmd.Env = git.Env
	return cmd
}
