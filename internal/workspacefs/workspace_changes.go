package workspacefs

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

const (
	gitEmptyTree          = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	defaultPreviewLines   = 6
	maxPreviewLineBytes   = 1024
	maxWorkspaceFileBytes = 512 << 10
)

func ExtractDiffPreview(patch string, maxLines int) *domain.DiffPreview {
	if patch == "" {
		return nil
	}
	if maxLines <= 0 {
		maxLines = defaultPreviewLines
	}
	rawLines := strings.Split(strings.TrimSuffix(patch, "\n"), "\n")
	var lastHunk []domain.DiffPreviewLine
	hunkCount := 0
	lastIncomplete := false
	for i := 0; i < len(rawLines); {
		line := strings.TrimSuffix(rawLines[i], "\r")
		oldStart, oldCount, newStart, newCount, ok := parseHunkHeader(line)
		if !ok {
			i++
			continue
		}
		i++
		oldLine, newLine := oldStart, newStart
		oldRem, newRem := oldCount, newCount
		var cur []domain.DiffPreviewLine
		incomplete := false
		for (oldRem > 0 || newRem > 0) && i < len(rawLines) {
			l := strings.TrimSuffix(rawLines[i], "\r")
			if strings.HasPrefix(l, `\`) {
				i++
				continue
			}
			switch {
			case len(l) > 0 && l[0] == '+' && newRem > 0:
				text, cut := previewLineText(l[1:])
				if cut {
					incomplete = true
				}
				cur = append(cur, domain.DiffPreviewLine{Kind: "add", NewLine: newLine, Text: text})
				newLine++
				newRem--
				i++
			case len(l) > 0 && l[0] == '-' && oldRem > 0:
				text, cut := previewLineText(l[1:])
				if cut {
					incomplete = true
				}
				cur = append(cur, domain.DiffPreviewLine{Kind: "del", OldLine: oldLine, Text: text})
				oldLine++
				oldRem--
				i++
			case len(l) > 0 && l[0] == ' ' && oldRem > 0 && newRem > 0:
				text, cut := previewLineText(l[1:])
				if cut {
					incomplete = true
				}
				cur = append(cur, domain.DiffPreviewLine{Kind: "context", OldLine: oldLine, NewLine: newLine, Text: text})
				oldLine++
				newLine++
				oldRem--
				newRem--
				i++
			case l == "" && oldRem > 0 && newRem > 0:
				cur = append(cur, domain.DiffPreviewLine{Kind: "context", OldLine: oldLine, NewLine: newLine, Text: ""})
				oldLine++
				newLine++
				oldRem--
				newRem--
				i++
			default:
				incomplete = true
				oldRem, newRem = 0, 0
			}
		}
		if oldRem > 0 || newRem > 0 {
			incomplete = true
		}
		if len(cur) > 0 {
			lastHunk = cur
			lastIncomplete = incomplete
			hunkCount++
		}
	}
	if len(lastHunk) == 0 {
		return nil
	}
	lastChange := -1
	for i := len(lastHunk) - 1; i >= 0; i-- {
		if lastHunk[i].Kind == "add" || lastHunk[i].Kind == "del" {
			lastChange = i
			break
		}
	}
	var selected []domain.DiffPreviewLine
	truncated := lastIncomplete || hunkCount > 1
	if lastChange < 0 {
		start := max(0, len(lastHunk)-maxLines)
		selected = lastHunk[start:]
		if start > 0 {
			truncated = true
		}
	} else {
		blockEnd := lastChange
		blockStart := lastChange
		for blockStart > 0 && lastHunk[blockStart-1].Kind != "context" {
			blockStart--
		}
		blockLen := blockEnd - blockStart + 1
		var start int
		if blockLen >= maxLines {
			start = blockEnd - maxLines + 1
			if blockLen > maxLines {
				truncated = true
			}
		} else {
			start = blockStart
			if start > 0 && lastHunk[start-1].Kind == "context" {
				start--
			}
		}
		for i := 0; i < start; i++ {
			if lastHunk[i].Kind == "add" || lastHunk[i].Kind == "del" {
				truncated = true
				break
			}
		}
		selected = lastHunk[start : blockEnd+1]
	}
	startLine := selected[0].NewLine
	if startLine == 0 {
		startLine = selected[0].OldLine
	}
	return &domain.DiffPreview{
		StartLine: startLine,
		Lines:     slices.Clone(selected),
		Truncated: truncated,
	}
}

func parseHunkHeader(line string) (oldStart, oldCount, newStart, newCount int, ok bool) {
	rest, found := strings.CutPrefix(line, "@@ -")
	if !found {
		return 0, 0, 0, 0, false
	}
	header, _, found := strings.Cut(rest, " @@")
	if !found {
		return 0, 0, 0, 0, false
	}
	oldPart, newPart, found := strings.Cut(header, " +")
	if !found {
		return 0, 0, 0, 0, false
	}
	oldStart, oldCount, ok = parseHunkRange(oldPart)
	if !ok {
		return 0, 0, 0, 0, false
	}
	newStart, newCount, ok = parseHunkRange(newPart)
	return oldStart, oldCount, newStart, newCount, ok
}

func parseHunkRange(spec string) (start, count int, ok bool) {
	rawStart, rawCount, hasComma := strings.Cut(spec, ",")
	start, err := strconv.Atoi(rawStart)
	if err != nil || start < 0 {
		return 0, 0, false
	}
	if !hasComma {
		return start, 1, true
	}
	count, err = strconv.Atoi(rawCount)
	if err != nil || count < 0 {
		return 0, 0, false
	}
	return start, count, true
}

func previewLineText(s string) (string, bool) {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	if len(s) <= maxPreviewLineBytes {
		return s, false
	}
	cut := maxPreviewLineBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}

type gitRawEntry struct {
	worktreeChange
	submodule bool
}

func GitBranchChanges(ctx context.Context, root string) (branch string, files []domain.WorkspaceFileChange, patches map[string]string, partial bool, err error) {
	canonical, _, identity, err := ResolveRoot(root)
	if err != nil {
		return "", nil, nil, false, err
	}
	common, err := ProjectGitCommon(canonical)
	if err != nil {
		return "", nil, nil, false, err
	}
	if common == "" {
		return "", nil, nil, false, ErrWorktreeUnavailable
	}
	if err := checkWorktreeFilters(ctx, canonical); err != nil {
		return "", nil, nil, false, err
	}
	branch = detectGitBranch(ctx, canonical)
	prefixOut, err := git(ctx, canonical, "rev-parse", "--show-prefix")
	if err != nil {
		return "", nil, nil, false, err
	}
	prefix := strings.TrimSuffix(prefixOut, "\n")

	base := "HEAD"
	if _, err := git(ctx, canonical, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err != nil {
		base = gitEmptyTree
		if empty, hashErr := git(ctx, canonical, "hash-object", "-t", "tree", "/dev/null"); hashErr == nil {
			if candidate := strings.TrimSpace(empty); commitID.MatchString(candidate) {
				base = candidate
			}
		}
	}

	files = []domain.WorkspaceFileChange{}
	patches = make(map[string]string)
	seen := make(map[string]bool)
	usedPatchBytes := 0

	out := gitOutput{limit: maxChangePatch + 512*1024}
	err = runWorktreeGit(worktreeGitCommand(ctx, canonical, "",
		"diff", "-O/dev/null", "--raw", "--numstat", "--patch", "-z", "--find-renames",
		"--no-ext-diff", "--no-textconv", "--no-color", "--word-diff=none",
		"--src-prefix=a/", "--dst-prefix=b/", "--ignore-submodules=all", base, "--", "."), &out)
	if err != nil {
		return "", nil, nil, false, err
	}
	if out.truncated {
		partial = true
	}

	if raw := out.buffer.String(); raw != "" {
		entries, rest, rawPartial, parseErr := parseGitRawSection(raw)
		if parseErr != nil {
			return "", nil, nil, false, parseErr
		}
		if rawPartial {
			partial = true
		}
		stats, body, hasBody := strings.Cut(rest, "\x00\x00")
		if !hasBody && !out.truncated && len(entries) > 0 {
			return "", nil, nil, false, ErrWorktreeGitOutput
		}
		for _, entry := range entries {
			var fc domain.FileChange
			fc.WorktreeDiffFile = entry.worktreeChange.file()
			if stats != "" {
				nextStats, statErr := readFileStats(stats, &fc)
				if statErr != nil {
					if out.truncated {
						fc.Partial = true
						partial = true
						stats = ""
					} else {
						return "", nil, nil, false, statErr
					}
				} else {
					stats = nextStats
				}
			} else if out.truncated {
				fc.Partial = true
				partial = true
			}

			segments := 1
			if entry.code == 'T' {
				segments = 2
			}
			end := 0
			for range segments {
				if end == len(body) {
					fc.Partial = true
					break
				}
				if next := strings.Index(body[end:], "\ndiff --git "); next >= 0 {
					end += next + 1
				} else {
					end = len(body)
					if out.truncated {
						fc.Partial = true
					}
				}
			}
			patch := strings.ToValidUTF8(body[:end], "\uFFFD")
			body = body[end:]

			if entry.submodule {
				continue
			}
			relPath := entry.path
			relOldPath := entry.oldPath
			if prefix != "" {
				var ok bool
				relPath, ok = strings.CutPrefix(relPath, prefix)
				if !ok {
					continue
				}
				if relOldPath != "" {
					if trimmed, ok := strings.CutPrefix(relOldPath, prefix); ok {
						relOldPath = trimmed
					} else {
						relOldPath = ""
					}
				}
			}
			if !validPath(relPath, false) || privateChangePath(relPath) || (relOldPath != "" && privateChangePath(relOldPath)) {
				continue
			}
			if len(files) >= maxChangeFiles {
				partial = true
				continue
			}
			seen[relPath] = true
			if usedPatchBytes+len(patch) > maxChangePatch {
				patch = ""
				fc.Partial = true
				partial = true
			} else {
				usedPatchBytes += len(patch)
			}
			action := domain.LiveChangeEdited
			switch entry.code {
			case 'A':
				action = domain.LiveChangeCreated
			case 'D':
				action = domain.LiveChangeDeleted
			}
			relEntry := worktreeChange{code: entry.code, oldPath: relOldPath, path: relPath}
			var preview *domain.DiffPreview
			if !fc.Binary && patch != "" {
				patches[relPath] = patch
				preview = ExtractDiffPreview(patch, defaultPreviewLines)
			} else if patch != "" {
				patches[relPath] = patch
			}
			partial = partial || fc.Partial
			files = append(files, domain.WorkspaceFileChange{
				Key:       relEntry.key(),
				Path:      relPath,
				OldPath:   relOldPath,
				Action:    action,
				Additions: fc.Additions,
				Deletions: fc.Deletions,
				Binary:    fc.Binary,
				Partial:   fc.Partial,
				Preview:   preview,
			})
		}
	}

	untrackedOut, err := git(ctx, canonical, "ls-files", "--others", "--exclude-standard", "-z", "--", ".")
	if err != nil {
		return "", nil, nil, false, err
	}
	if untrackedOut != "" {
		pinned, err := Open(canonical, identity)
		if err != nil {
			return "", nil, nil, false, err
		}
		defer pinned.Close()
		budget := patchBudget{remaining: max(0, maxChangePatch-usedPatchBytes), cells: 16 << 20}
		for relPath := range strings.SplitSeq(untrackedOut, "\x00") {
			if err := ctx.Err(); err != nil {
				return "", nil, nil, false, err
			}
			relPath = strings.TrimPrefix(relPath, "./")
			if relPath == "" || seen[relPath] || !validPath(relPath, false) || privateChangePath(relPath) {
				continue
			}
			if len(files) >= maxChangeFiles {
				partial = true
				break
			}
			data, mode, tooLarge, ok, readErr := readUntrackedFile(ctx, pinned.root, relPath)
			if readErr != nil || !ok {
				continue
			}
			seen[relPath] = true
			wc := worktreeChange{code: 'A', path: relPath}
			fc := domain.FileChange{WorktreeDiffFile: wc.file()}
			if tooLarge {
				fc.Partial = true
			} else if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
				fc.Binary = true
			} else {
				modeStr := "100644"
				if mode&0111 != 0 {
					modeStr = "100755"
				}
				budget.textPatch(&fc, nil, data, "", modeStr)
				if len(fc.Patch) > budget.remaining {
					fc.Patch, fc.Partial = "", true
				} else {
					budget.remaining -= len(fc.Patch)
				}
			}
			var preview *domain.DiffPreview
			if fc.Patch != "" {
				patches[relPath] = fc.Patch
				if !fc.Binary {
					preview = ExtractDiffPreview(fc.Patch, defaultPreviewLines)
				}
			}
			partial = partial || fc.Partial
			files = append(files, domain.WorkspaceFileChange{
				Key:       fc.Key,
				Path:      relPath,
				Action:    domain.LiveChangeCreated,
				Additions: fc.Additions,
				Deletions: 0,
				Binary:    fc.Binary,
				Partial:   fc.Partial,
				Preview:   preview,
			})
		}
	}

	slices.SortFunc(files, func(a, b domain.WorkspaceFileChange) int { return cmp.Compare(a.Path, b.Path) })
	return branch, files, patches, partial, nil
}

func detectGitBranch(ctx context.Context, root string) string {
	if out, err := git(ctx, root, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
		if b := strings.TrimSpace(out); b != "" {
			return b
		}
	}
	if out, err := git(ctx, root, "rev-parse", "--short", "HEAD"); err == nil {
		if b := strings.TrimSpace(out); b != "" {
			return b
		}
	}
	return "HEAD"
}

func parseGitRawSection(raw string) ([]gitRawEntry, string, bool, error) {
	var entries []gitRawEntry
	rest := raw
	for len(rest) > 0 && rest[0] == ':' {
		header, afterHeader, ok := strings.Cut(rest, "\x00")
		if !ok {
			return entries, "", true, nil
		}
		fields := strings.Fields(header)
		if len(fields) != 5 || !strings.HasPrefix(fields[0], ":") {
			return nil, "", false, ErrWorktreeGitOutput
		}
		p, afterPath, ok := strings.Cut(afterHeader, "\x00")
		if !ok || p == "" {
			return entries, "", true, nil
		}
		entry := gitRawEntry{
			worktreeChange: worktreeChange{code: fields[4][0], path: p},
			submodule:      fields[0] == ":160000" || fields[1] == "160000",
		}
		rest = afterPath
		if entry.code == 'R' || entry.code == 'C' {
			entry.oldPath = p
			newPath, afterNew, ok := strings.Cut(rest, "\x00")
			if !ok || newPath == "" {
				return entries, "", true, nil
			}
			entry.path = newPath
			rest = afterNew
		}
		entries = append(entries, entry)
	}
	return entries, rest, false, nil
}

func readUntrackedFile(ctx context.Context, root *os.Root, relPath string) (data []byte, mode os.FileMode, tooLarge bool, ok bool, err error) {
	parent, err := openDirAt(root, path.Dir(relPath))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrNotDirectory) || errors.Is(err, ErrPath) {
			return nil, 0, false, false, nil
		}
		return nil, 0, false, false, err
	}
	defer parent.Close()
	base := path.Base(relPath)
	info, err := parent.Lstat(base)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, 0, false, false, nil
		}
		return nil, 0, false, false, err
	}
	ns, err := namespaceInfo(parent, ".")
	if err != nil || reservedEntry(base, info, ns) || !info.Mode().IsRegular() {
		return nil, 0, false, false, err
	}
	if info.Size() > maxSampleBytes {
		return nil, info.Mode(), true, true, nil
	}
	f, err := parent.OpenFile(base, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ELOOP) {
			return nil, 0, false, false, nil
		}
		return nil, 0, false, false, err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !actual.Mode().IsRegular() || !os.SameFile(info, actual) {
		return nil, 0, false, false, nil
	}
	buf, err := io.ReadAll(io.LimitReader(nativeInventoryReader{ctx: ctx, src: f}, maxSampleBytes+1))
	if err != nil {
		return nil, 0, false, false, err
	}
	if len(buf) > maxSampleBytes {
		return nil, actual.Mode(), true, true, nil
	}
	return buf, actual.Mode(), false, true, nil
}

func ValidWorkspaceFilePath(name string) bool {
	return validPath(name, false) && !privateChangePath(name)
}

func ReadWorkspaceFile(ctx context.Context, root, resourceKey, relPath string) (content string, binary, deleted, truncated bool, err error) {
	if err := ctx.Err(); err != nil {
		return "", false, false, false, err
	}
	if !ValidWorkspaceFilePath(relPath) {
		return "", false, false, false, ErrPath
	}
	canonical, key, identity, err := ResolveRoot(root)
	if err != nil {
		return "", false, false, false, err
	}
	if resourceKey != "" && key != resourceKey {
		return "", false, false, false, ErrRootChanged
	}
	pinned, err := Open(canonical, identity)
	if err != nil {
		return "", false, false, false, err
	}
	defer pinned.Close()

	parent, err := openDirAt(pinned.root, path.Dir(relPath))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, true, false, pinned.checkRoot()
		}
		return "", false, false, false, err
	}
	defer parent.Close()

	base := path.Base(relPath)
	info, err := parent.Lstat(base)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, true, false, pinned.checkRoot()
		}
		return "", false, false, false, err
	}
	ns, err := namespaceInfo(parent, ".")
	if err != nil {
		return "", false, false, false, err
	}
	if reservedEntry(base, info, ns) || !info.Mode().IsRegular() {
		return "", false, false, false, ErrPath
	}

	f, err := parent.OpenFile(base, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, true, false, pinned.checkRoot()
		}
		if errors.Is(err, syscall.ELOOP) {
			return "", false, false, false, ErrPath
		}
		return "", false, false, false, err
	}
	defer f.Close()

	actual, err := f.Stat()
	if err != nil || !actual.Mode().IsRegular() || !os.SameFile(info, actual) {
		return "", false, false, false, errors.Join(ErrConflict, err)
	}
	data, err := io.ReadAll(io.LimitReader(nativeInventoryReader{ctx: ctx, src: f}, maxWorkspaceFileBytes+1))
	if err != nil {
		return "", false, false, false, err
	}
	if err := pinned.checkRoot(); err != nil {
		return "", false, false, false, err
	}
	content, binary, truncated = workspaceFileText(data)
	return content, binary, false, truncated, nil
}

func workspaceFileText(data []byte) (content string, binary, truncated bool) {
	if len(data) > maxWorkspaceFileBytes {
		truncated = true
		data = data[:maxWorkspaceFileBytes]
		cut := len(data)
		for cut > 0 && cut > len(data)-utf8.UTFMax && !utf8.RuneStart(data[cut-1]) {
			cut--
		}
		if cut > 0 && cut > len(data)-utf8.UTFMax && !utf8.FullRune(data[cut-1:]) {
			data = data[:cut-1]
		}
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return "", true, truncated
	}
	return string(data), false, truncated
}
