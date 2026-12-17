package workspacefs

import (
	"context"
	"strconv"
	"strings"

	"agentworkspace/internal/domain"
)

func WorktreeSourceChanges(ctx context.Context, source, base string) (map[string]bool, error) {
	if base != "" {
		current, err := ResolveWorktreeBase(ctx, source)
		if err != nil {
			return nil, err
		}
		if current != base {
			return nil, ErrWorktreeReviewChanged
		}
	}
	changed, _, err := projectStatus(ctx, source, nil)
	return changed, err
}

func ProjectViewInputs(ctx context.Context, source string) (existing map[string]bool, ignored []string, err error) {
	common, err := ProjectGitCommon(source)
	if err != nil || common == "" {
		return nil, nil, err
	}
	prefix, err := git(ctx, source, "rev-parse", "--show-prefix")
	if err != nil {
		return nil, nil, err
	}
	prefix = strings.TrimSuffix(prefix, "\n")
	return projectStatus(ctx, source, &prefix)
}

func projectStatus(ctx context.Context, source string, prefix *string) (map[string]bool, []string, error) {
	if err := checkWorktreeFilters(ctx, source); err != nil {
		return nil, nil, err
	}
	if err := checkWorktreeIndex(ctx, source); err != nil {
		return nil, nil, err
	}
	args := []string{"status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all", "--ignore-submodules=all"}
	if prefix != nil {
		args = append(args, "--ignored=matching", "--", ".")
	}
	raw, err := git(ctx, source, args...)
	if err != nil {
		return nil, nil, err
	}
	changed := make(map[string]bool)
	var ignored []string
	for raw != "" {
		entry, rest, ok := strings.Cut(raw, "\x00")
		if !ok || len(entry) < 4 || entry[2] != ' ' {
			return nil, nil, ErrWorktreeGitOutput
		}
		name := entry[3:]
		if prefix != nil && entry[:2] == "!!" && strings.HasPrefix(*prefix, name) {
			paths, err := git(ctx, source, "ls-files", "--others", "--ignored", "--exclude-standard", "-z")
			if err != nil {
				return nil, nil, err
			}
			for path := range strings.SplitSeq(paths, "\x00") {
				if path != "" {
					changed[path] = true
				}
			}
			raw = rest
			continue
		}
		if prefix != nil {
			name, ok = strings.CutPrefix(name, *prefix)
			if !ok {
				return nil, nil, ErrWorktreeGitOutput
			}
		}
		if entry[:2] == "!!" {
			ignored = append(ignored, strings.TrimSuffix(name, "/"))
		} else {
			changed[name] = true
		}
		raw = rest
	}
	return changed, ignored, nil
}

func (diff WorktreeDiff) Changes(existing map[string]bool) ([]domain.FileChange, bool, error) {
	var entries []worktreeChange
	var partial bool
	err := diff.walkChanges(true, func(change worktreeChange) {
		if len(entries) == 512 {
			partial = true
			return
		}
		entries = append(entries, change)
	})
	if err != nil || len(entries) == 0 {
		return nil, false, err
	}

	out := gitOutput{limit: 4 << 20}
	if err := runWorktreeGit(diff.patchCommand([]string{"--numstat", "-z", "--patch"}), &out); err != nil {
		return nil, false, err
	}
	stats, body, ok := strings.Cut(out.buffer.String(), "\x00\x00")
	if !ok && !out.truncated {
		return nil, false, ErrWorktreeGitOutput
	}

	changes := make([]domain.FileChange, 0, len(entries))
	for _, entry := range entries {
		item := domain.FileChange{WorktreeDiffFile: entry.file()}
		if existing != nil {
			preexisting := existing[item.Path] || existing[item.OldPath]
			item.Preexisting = &preexisting
		}
		stats, err = readFileStats(stats, &item)
		if err != nil {
			return nil, false, err
		}
		segments := 1
		if entry.code == 'T' {
			segments = 2
		}
		end := 0
		for range segments {
			if end == len(body) {
				item.Partial = true
				break
			}
			if next := strings.Index(body[end:], "\ndiff --git "); next >= 0 {
				end += next + 1
			} else {
				end = len(body)
				item.Partial = out.truncated
			}
		}
		item.Patch = strings.ToValidUTF8(body[:end], "�")
		body = body[end:]
		changes = append(changes, item)
	}
	return changes, partial || out.truncated, nil
}

func readFileStats(stats string, item *domain.FileChange) (string, error) {
	additions, rest, _ := strings.Cut(stats, "\t")
	deletions, rest, _ := strings.Cut(rest, "\t")
	path, rest, _ := strings.Cut(rest, "\x00")
	if path == "" && item.OldPath != "" {
		var oldPath string
		oldPath, rest, _ = strings.Cut(rest, "\x00")
		if oldPath != item.OldPath {
			return "", ErrWorktreeGitOutput
		}
		path, rest, _ = strings.Cut(rest, "\x00")
	}
	if path != item.Path {
		return "", ErrWorktreeGitOutput
	}
	if additions == "-" && deletions == "-" {
		item.Binary = true
		return rest, nil
	}
	var err error
	item.Additions, err = strconv.Atoi(additions)
	if err != nil {
		return "", ErrWorktreeGitOutput
	}
	item.Deletions, err = strconv.Atoi(deletions)
	if err != nil {
		return "", ErrWorktreeGitOutput
	}
	return rest, nil
}
