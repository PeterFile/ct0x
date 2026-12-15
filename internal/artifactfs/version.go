//go:build unix

package artifactfs

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

func (s *Store) ValidateVersion(ctx context.Context, version domain.ArtifactVersion) error {
	file, err := s.openSizedBlob(ctx, Blob{Hash: version.BlobHash, Size: version.Size}, nil)
	if err != nil {
		return err
	}
	return file.Close()
}

func (s *Store) ReadVersionPage(ctx context.Context, version domain.ArtifactVersion, offset int64, length int, forceBase64 bool) (BlobPage, error) {
	return s.ReadBlobPage(ctx, Blob{Hash: version.BlobHash, Size: version.Size}, offset, length, forceBase64)
}

func (s *Store) ReadVersion(version domain.ArtifactVersion) (domain.ArtifactContent, error) {
	reader, err := s.openSizedBlob(context.Background(), Blob{Hash: version.BlobHash, Size: version.Size}, nil)
	if err != nil {
		return domain.ArtifactContent{}, err
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, version.Size+1))
	if err != nil {
		return domain.ArtifactContent{}, err
	}
	if int64(len(data)) != version.Size {
		return domain.ArtifactContent{}, ErrCorrupt
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return domain.ArtifactContent{Version: version, Content: base64.StdEncoding.EncodeToString(data), Encoding: "base64"}, nil
	}
	return domain.ArtifactContent{Version: version, Content: string(data), Encoding: "utf-8"}, nil
}

func (s *Store) DiffVersions(base, next domain.ArtifactVersion) (domain.ArtifactDiff, error) {
	if base.ArtifactID == "" || base.ArtifactID != next.ArtifactID || base.ID == "" || next.ID == "" {
		return domain.ArtifactDiff{}, errors.New("只能比较同一成果的完整版本")
	}
	before, err := s.ReadVersion(base)
	if err != nil {
		return domain.ArtifactDiff{}, err
	}
	after, err := s.ReadVersion(next)
	if err != nil {
		return domain.ArtifactDiff{}, err
	}
	result := domain.ArtifactDiff{BaseVersionID: base.ID, VersionID: next.ID}
	if before.Content == after.Content && before.Encoding == after.Encoding {
		return result, nil
	}
	if before.Encoding != "utf-8" || after.Encoding != "utf-8" {
		result.Diff = fmt.Sprintf("二进制内容已变更 (%s → %s)", base.BlobHash, next.BlobHash)
		return result, nil
	}
	old, new := strings.SplitAfter(before.Content, "\n"), strings.SplitAfter(after.Content, "\n")
	if old[len(old)-1] == "" {
		old = old[:len(old)-1]
	}
	if new[len(new)-1] == "" {
		new = new[:len(new)-1]
	}
	start := 0
	for start < min(len(old), len(new)) && old[start] == new[start] {
		start++
	}
	i, j := len(old), len(new)
	for i > start && j > start && old[i-1] == new[j-1] {
		i, j = i-1, j-1
	}
	var diff strings.Builder
	oldStart, newStart := start+1, start+1
	if i == start {
		oldStart--
	}
	if j == start {
		newStart--
	}
	fmt.Fprintf(&diff, "--- base\n+++ version\n@@ -%d,%d +%d,%d @@\n", oldStart, i-start, newStart, j-start)
	for idx, lines := range [][]string{old[start:i], new[start:j]} {
		for _, line := range lines {
			diff.WriteByte("-+"[idx])
			diff.WriteString(line)
			if !strings.HasSuffix(line, "\n") {
				diff.WriteString("\n\\ No newline at end of file\n")
			}
		}
	}
	result.Diff = diff.String()
	return result, nil
}
