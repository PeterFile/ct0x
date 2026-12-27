//go:build darwin

package provider

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"agentworkspace/internal/domain"
)

func osBoundaryCapability() (domain.BoundaryEnforcement, string) {
	if offlineSandboxAvailable() {
		return domain.BoundaryEnforced, ""
	}
	return domain.BoundaryUnavailable, "找不到 macOS Seatbelt 启动器"
}

func darwinUserReadTrees() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	relatives := []string{
		".local/bin", ".local/lib", ".local/share/fnm", ".local/share/mise", ".local/share/pnpm",
		".config/nvm",
		".nvm",
		".volta",
		".asdf",
		".fnm",
		".cargo",
		".bun",
		".deno",
		".npm",
		".cache",
		".agents",
		"Library/Caches/ms-playwright",
		"Library/Fonts",
		"Library/Preferences",
		"Library/Application Support/Google/Chrome/Crashpad",
		"Library/Application Support/Chromium/Crashpad",
	}
	var out []string
	for _, rel := range relatives {
		p := filepath.Join(home, rel)
		if _, err := os.Stat(p); err == nil {
			out = append(out, expandBoundaryPath(p)...)
		}
	}
	return out
}

func darwinBaseWriteTrees(includeTemp bool) []string {
	var candidates []string
	if includeTemp {
		candidates = []string{"/private/tmp", "/tmp", os.TempDir()}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates,
			filepath.Join(home, "Library/Application Support/Google/Chrome/Crashpad"),
			filepath.Join(home, "Library/Caches/ms-playwright/daemon"),
		)
	}
	return expandBoundaryPaths(candidates)
}

func ancestorLiterals(paths ...[]string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, list := range paths {
		for _, root := range list {
			if root == "" {
				continue
			}
			for parent := filepath.Dir(root); parent != "/" && parent != "."; parent = filepath.Dir(parent) {
				if !seen[parent] {
					seen[parent] = true
					out = append(out, parent)
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

func splitExistingFilesAndDirs(paths []string) (dirs, files []string) {
	for _, p := range paths {
		if p == "" {
			continue
		}
		info, err := os.Stat(p)
		if err == nil && !info.IsDir() {
			files = append(files, p)
		} else {
			dirs = append(dirs, p)
		}
	}
	return dirs, files
}

func buildDarwinBoundaryProfile(spec normalizedBoundary, policyPath string) string {
	home, _ := os.UserHomeDir()
	sysReadTrees := expandBoundaryPaths([]string{
		"/System",
		"/Library",
		"/usr",
		"/bin",
		"/sbin",
		"/private/etc",
		"/etc",
		"/dev",
		"/private/var/db/timezone",
		"/private/var/select",
		"/opt/homebrew",
		"/Applications",
	})
	denyHost := spec.denyHostRepo()
	projectInsideData := spec.projectInsideData()

	var safeInstallTrees []string
	for _, tree := range spec.installTrees {
		if len(spec.dataDirPaths) > 0 && boundaryPathsOverlap(tree, spec.dataDir) {
			continue
		}
		if boundaryContainsAny(tree, spec.protectedHomes) || boundaryContainedByAny(tree, spec.protectedHomes) {
			continue
		}
		if denyHost && boundaryPathsOverlap(tree, spec.hostRepoRoot) {
			continue
		}
		safeInstallTrees = append(safeInstallTrees, tree)
	}

	readTrees := append(slices.Clone(sysReadTrees), darwinUserReadTrees()...)
	readTrees = append(readTrees, safeInstallTrees...)
	readFiles := []string{
		"/",
		"/System/Volumes/Data",
		"/var",
		"/private/var",
		"/tmp",
		"/private/tmp",
		"/private/etc/localtime",
	}
	if home != "" {
		readFiles = append(readFiles, expandBoundaryPath(home)...)
	}
	readFiles = append(readFiles, spec.installFiles...)
	for _, tz := range []string{"/private/var/db/timezone/zoneinfo", "/private/etc/localtime"} {
		if real, err := filepath.EvalSymlinks(tz); err == nil {
			readFiles = append(readFiles, tz)
			if info, err := os.Stat(real); err == nil && info.IsDir() {
				readTrees = append(readTrees, real)
			} else {
				readFiles = append(readFiles, real)
			}
		}
	}
	readFiles = append(readFiles, ancestorLiterals(readTrees, readFiles, spec.projectWorkPaths, spec.readOnlyRoots, spec.writableRoots)...)

	baseWriteTrees := darwinBaseWriteTrees(len(spec.worktreeMarkers) == 0)

	var preDataWriteTrees, postDataWriteTrees []string
	if !projectInsideData {
		preDataWriteTrees = append(preDataWriteTrees, spec.projectWorkPaths...)
	} else {
		postDataWriteTrees = append(postDataWriteTrees, spec.projectWorkPaths...)
	}
	for _, rw := range spec.writableRoots {
		if spec.dataDir != "" && boundaryPathContains(rw, spec.dataDir) {
			preDataWriteTrees = append(preDataWriteTrees, rw)
		} else {
			postDataWriteTrees = append(postDataWriteTrees, rw)
		}
	}

	roDirs, roFiles := splitExistingFilesAndDirs(spec.readOnlyRoots)

	var dataParents, finalDenyWriteDirs []string
	protDirs, finalDenyWriteFiles := splitExistingFilesAndDirs(spec.protectedHomes)
	finalDenyWriteFiles = append(finalDenyWriteFiles, spec.worktreeMarkers...)
	for _, protected := range protDirs {
		if spec.protectsDataParent(protected) {
			dataParents = append(dataParents, protected)
		} else {
			finalDenyWriteDirs = append(finalDenyWriteDirs, protected)
		}
	}
	for _, ro := range roDirs {
		if !boundaryContainsAny(ro, postDataWriteTrees) && !boundaryContainsAny(ro, preDataWriteTrees) {
			finalDenyWriteDirs = append(finalDenyWriteDirs, ro)
		}
	}
	for _, ro := range roFiles {
		finalDenyWriteFiles = append(finalDenyWriteFiles, ro)
	}
	if policyPath != "" {
		finalDenyWriteFiles = append(finalDenyWriteFiles, expandBoundaryPath(policyPath)...)
	}

	authorizedAncestors := ancestorLiterals(spec.projectWorkPaths, spec.readOnlyRoots, spec.writableRoots, spec.installFiles)

	var b strings.Builder
	b.WriteString("(version 1)\n(deny default)\n")
	b.WriteString("(allow sysctl-read)\n")
	b.WriteString("(allow process-fork)\n")
	b.WriteString("(allow process-exec)\n")
	b.WriteString("(allow file-read-metadata)\n")
	b.WriteString("(allow process-info* (target same-sandbox))\n")
	b.WriteString("(allow signal (target same-sandbox))\n")
	b.WriteString("(allow mach-lookup)\n")
	b.WriteString("(allow mach-register)\n")
	b.WriteString("(allow mach-per-user-lookup)\n")
	b.WriteString("(allow ipc-posix-shm*)\n")
	b.WriteString("(allow ipc-posix-sem*)\n")
	b.WriteString("(allow iokit-open)\n")
	b.WriteString("(allow user-preference-read)\n")
	b.WriteString("(allow system-socket)\n")
	b.WriteString("(allow network*)\n")
	b.WriteString("(allow file-ioctl (subpath \"/dev\"))\n")

	darwinFileRule(&b, "allow", "file-read*", "subpath", readTrees)
	darwinFileRule(&b, "allow", "file-read*", "literal", readFiles)
	darwinFileRule(&b, "allow", "file-write*", "literal", []string{"/dev/null", "/dev/tty", "/dev/dtracehelper"})
	darwinFileRule(&b, "allow", "file-write*", "subpath", baseWriteTrees)

	if denyHost {
		darwinFileRule(&b, "deny", "file-read*", "subpath", spec.hostRepoPaths)
		darwinFileRule(&b, "deny", "file-write*", "subpath", spec.hostRepoPaths)
	}
	if len(preDataWriteTrees) > 0 {
		darwinFileRule(&b, "allow", "file-read*", "subpath", preDataWriteTrees)
		darwinFileRule(&b, "allow", "file-write*", "subpath", preDataWriteTrees)
	}
	if len(spec.dataDirPaths) > 0 {
		darwinFileRule(&b, "deny", "file-read*", "subpath", spec.dataDirPaths)
		darwinFileRule(&b, "deny", "file-write*", "subpath", spec.dataDirPaths)
	}
	darwinFileRule(&b, "allow", "file-read-metadata", "literal", authorizedAncestors)
	darwinFileRule(&b, "allow", "file-read*", "literal", spec.installFiles)
	if len(roDirs) > 0 {
		darwinFileRule(&b, "allow", "file-read*", "subpath", roDirs)
		darwinFileRule(&b, "deny", "file-write*", "subpath", roDirs)
	}
	if len(roFiles) > 0 {
		darwinFileRule(&b, "allow", "file-read*", "literal", roFiles)
		darwinFileRule(&b, "deny", "file-write*", "literal", roFiles)
	}
	if len(postDataWriteTrees) > 0 {
		darwinFileRule(&b, "allow", "file-read*", "subpath", postDataWriteTrees)
		darwinFileRule(&b, "allow", "file-write*", "subpath", postDataWriteTrees)
	}
	if len(dataParents) > 0 {
		darwinFileRule(&b, "deny", "file-write*", "subpath", dataParents)
		var grants []string
		for _, path := range postDataWriteTrees {
			if spec.grantedInsideData(path) {
				grants = append(grants, path)
			}
		}
		darwinFileRule(&b, "allow", "file-write*", "subpath", grants)
	}
	if len(finalDenyWriteDirs) > 0 {
		darwinFileRule(&b, "deny", "file-write*", "subpath", finalDenyWriteDirs)
	}
	if len(finalDenyWriteFiles) > 0 {
		darwinFileRule(&b, "deny", "file-write*", "literal", finalDenyWriteFiles)
	}
	if spec.directoryLock != "" {
		b.WriteString("(allow file-write* (require-all (vnode-type DIRECTORY) (literal " + strconv.Quote(spec.directoryLock) + ")))\n")
	}
	return b.String()
}

func darwinWorktreeTempDir(spec normalizedBoundary, policyDir string) (string, error) {
	run := canonicalBoundaryRoot(policyDir)
	if isolatedBroadDir(run) {
		return "", domain.Forbidden
	}
	for _, root := range spec.writableRoots {
		dir := canonicalBoundaryRoot(root)
		if !boundaryPathContains(run, dir) || boundaryContainedByAny(dir, spec.readOnlyRoots) ||
			boundaryContainedByAny(dir, spec.protectedHomes) && !spec.grantedInsideData(dir) {
			continue
		}
		return os.MkdirTemp(dir, "tmp-")
	}
	return "", domain.Forbidden
}

func applyOSBoundary(cmd *exec.Cmd, spec normalizedBoundary, policyDir string) (boundaryResult, error) {
	if !offlineSandboxAvailable() {
		return boundaryResult{Enforcement: domain.BoundaryUnavailable, Reason: "找不到 macOS Seatbelt 启动器"}, nil
	}
	if len(spec.worktreeMarkers) > 0 {
		tmp, err := darwinWorktreeTempDir(spec, policyDir)
		if err != nil {
			return boundaryResult{}, err
		}
		cmd.Env = setEnvValue(cmd.Environ(), "TMPDIR", tmp)
	}
	var origArgs []string
	if len(cmd.Args) > 1 {
		origArgs = append([]string(nil), cmd.Args[1:]...)
	}
	if policyDir != "" {
		policyPath := filepath.Join(policyDir, "boundary.sb")
		profile := buildDarwinBoundaryProfile(spec, policyPath)
		_ = os.Remove(policyPath)
		if err := os.WriteFile(policyPath, []byte(profile), 0400); err != nil {
			return boundaryResult{}, err
		}
		cmd.Path = darwinSandbox
		cmd.Args = append([]string{darwinSandbox, "-f", policyPath, spec.origPath}, origArgs...)
	} else {
		profile := buildDarwinBoundaryProfile(spec, "")
		cmd.Path = darwinSandbox
		cmd.Args = append([]string{darwinSandbox, "-p", profile, spec.origPath}, origArgs...)
	}
	return boundaryResult{Enforcement: domain.BoundaryEnforced}, nil
}
