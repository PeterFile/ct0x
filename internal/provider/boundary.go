package provider

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

type boundaryLaunch struct {
	LockSource      string
	DirectoryLock   string
	PolicyDir       string
	ExecutableFiles []executableFile
	ReadOnlyRoots   []string
	WritableRoots   []string
	ProtectedHomes  []string
}

type boundaryResult struct {
	gate        *workerGate
	session     func(*exec.Cmd) (*exec.Cmd, *workerGate)
	Enforcement domain.BoundaryEnforcement
	Reason      string
}

type normalizedBoundary struct {
	lockSource       string
	directoryLock    string
	origPath         string
	dataDir          string
	dataDirPaths     []string
	hostRepoRoot     string
	hostRepoPaths    []string
	projectWorkDir   string
	projectWorkPaths []string
	readOnlyRoots    []string
	writableRoots    []string
	protectedHomes   []string
	worktreeMarkers  []string
	installTrees     []string
	installFiles     []string
}

func boundaryCapability() (domain.BoundaryEnforcement, string) {
	return osBoundaryCapability()
}

func validateRunBoundary(b *domain.RunBoundary) error {
	if b == nil {
		return nil
	}
	checkPath := func(p string) bool {
		return p == "" || (filepath.IsAbs(p) && !strings.ContainsRune(p, 0))
	}
	if !checkPath(b.DataDir) || !checkPath(b.HostRepoRoot) || !checkPath(b.ProjectWorkDir) {
		return domain.Invalid
	}
	for _, list := range [][]string{b.ReadOnlyRoots, b.WritableRoots, b.ProtectedHomes} {
		for _, p := range list {
			if !checkPath(p) {
				return domain.Invalid
			}
		}
	}
	for i, marker := range b.WorktreeMarkers {
		root := filepath.Dir(marker)
		if !checkPath(marker) || marker != filepath.Join(root, ".git") ||
			i == 0 && root != b.ProjectWorkDir || i > 0 && !slices.Contains(b.WritableRoots, root) ||
			slices.Contains(b.WorktreeMarkers[:i], marker) {
			return domain.Invalid
		}
		real, err := filepath.EvalSymlinks(marker)
		if err != nil || real != marker {
			return domain.Invalid
		}
		info, err := os.Lstat(marker)
		if err != nil || !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
			return domain.Invalid
		}
	}
	return nil
}

func boundaryPathContains(root, path string) bool {
	if root == "" || path == "" {
		return false
	}
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}

func boundaryPathsOverlap(a, b string) bool {
	return boundaryPathContains(a, b) || boundaryPathContains(b, a)
}

func boundaryContainsAny(root string, targets []string) bool {
	for _, t := range targets {
		if boundaryPathContains(root, t) {
			return true
		}
	}
	return false
}

func boundaryContainedByAny(path string, roots []string) bool {
	for _, r := range roots {
		if boundaryPathContains(r, path) {
			return true
		}
	}
	return false
}

func expandBoundaryPath(raw string) []string {
	if raw == "" {
		return nil
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		abs = filepath.Clean(raw)
	}
	real := canonicalPath(abs)
	if real != "" && real != abs {
		return []string{abs, real}
	}
	return []string{abs}
}

func expandBoundaryPaths(lists ...[]string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, list := range lists {
		for _, raw := range list {
			for _, candidate := range expandBoundaryPath(raw) {
				if candidate != "" && !seen[candidate] {
					seen[candidate] = true
					out = append(out, candidate)
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

func canonicalBoundaryRoot(raw string) string {
	if raw == "" {
		return ""
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		abs = filepath.Clean(raw)
	}
	return canonicalPath(abs)
}

func normalizeBoundary(cmd *exec.Cmd, boundary *domain.RunBoundary, launch boundaryLaunch) normalizedBoundary {
	origPath := cmd.Path
	if origPath != "" && !filepath.IsAbs(origPath) {
		if resolved, err := exec.LookPath(origPath); err == nil {
			origPath = resolved
		}
	}
	projectWorkDir := boundary.ProjectWorkDir
	if projectWorkDir == "" {
		projectWorkDir = cmd.Dir
	}
	hostProtected, _ := workspacefs.NativeHostCredentialPaths()

	installTrees, installFiles := isolatedInstallRoots(launch.ExecutableFiles)
	if origPath != "" {
		realOrig := canonicalPath(origPath)
		installFiles = append(installFiles, origPath)
		if realOrig != origPath {
			installFiles = append(installFiles, realOrig)
		}
		if dir := filepath.Dir(realOrig); !isolatedBroadDir(dir) {
			installTrees = append(installTrees, dir)
		}
	}

	return normalizedBoundary{
		lockSource:       launch.LockSource,
		directoryLock:    launch.DirectoryLock,
		origPath:         origPath,
		dataDir:          canonicalBoundaryRoot(boundary.DataDir),
		dataDirPaths:     expandBoundaryPath(boundary.DataDir),
		hostRepoRoot:     canonicalBoundaryRoot(boundary.HostRepoRoot),
		hostRepoPaths:    expandBoundaryPath(boundary.HostRepoRoot),
		projectWorkDir:   canonicalBoundaryRoot(projectWorkDir),
		projectWorkPaths: expandBoundaryPath(projectWorkDir),
		readOnlyRoots:    expandBoundaryPaths(boundary.ReadOnlyRoots, launch.ReadOnlyRoots),
		writableRoots:    expandBoundaryPaths(boundary.WritableRoots, launch.WritableRoots),
		protectedHomes:   expandBoundaryPaths(boundary.ProtectedHomes, launch.ProtectedHomes, hostProtected),
		worktreeMarkers:  boundary.WorktreeMarkers,
		installTrees:     expandBoundaryPaths(installTrees),
		installFiles:     expandBoundaryPaths(installFiles),
	}
}

func (s normalizedBoundary) protectsDataParent(path string) bool {
	return path != s.dataDir && boundaryPathContains(path, s.dataDir)
}

func (s normalizedBoundary) grantedInsideData(path string) bool {
	if path == s.dataDir || !boundaryPathContains(s.dataDir, path) {
		return false
	}
	for _, protected := range s.protectedHomes {
		if boundaryPathContains(protected, path) && !s.protectsDataParent(protected) {
			return false
		}
	}
	return true
}

func (s normalizedBoundary) projectInsideData() bool {
	return s.dataDir != "" && s.projectWorkDir != "" && boundaryPathContains(s.dataDir, s.projectWorkDir)
}

func (s normalizedBoundary) hostContainsProject() bool {
	return s.hostRepoRoot != "" && s.projectWorkDir != "" && boundaryPathContains(s.hostRepoRoot, s.projectWorkDir)
}

func (s normalizedBoundary) denyHostRepo() bool {
	return s.hostRepoRoot != "" && (!s.hostContainsProject() || s.projectInsideData())
}

func wrapBoundaryCommand(cmd *exec.Cmd, boundary *domain.RunBoundary, launch boundaryLaunch) (boundaryResult, error) {
	if boundary == nil || cmd == nil {
		return boundaryResult{}, nil
	}
	spec := normalizeBoundary(cmd, boundary, launch)
	result, err := applyOSBoundary(cmd, spec, launch.PolicyDir)
	if err == nil && result.Enforcement != domain.BoundaryEnforced {
		err = domain.Problem{Code: domain.Unavailable, Message: result.Reason}
	}
	return result, err
}

func profileReadRoots(source string, names ...string) []string {
	if source == "" {
		return nil
	}
	var roots []string
	for _, name := range names {
		path := filepath.Join(source, name)
		if _, err := os.Stat(path); err == nil {
			roots = append(roots, path)
		}
	}
	return roots
}

func setEnvValue(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			continue
		}
		out = append(out, entry)
	}
	return append(out, prefix+value)
}
