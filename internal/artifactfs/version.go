//go:build unix

package artifactfs

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

var ErrRange = errors.New("成果分块范围无效")

type VersionPage struct {
	Data     []byte
	Encoding string
}

func (s *Store) openVersion(ctx context.Context, version domain.ArtifactVersion, observer io.Writer) (*os.File, error) {
	if version.Size < 0 || version.Size > s.maxBytes {
		return nil, ErrCorrupt
	}
	file, err := s.openBlob(ctx, version.BlobHash, observer)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || info.Size() != version.Size {
		return nil, errors.Join(ErrCorrupt, err, file.Close())
	}
	if err := ctx.Err(); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}

func (s *Store) ValidateVersion(ctx context.Context, version domain.ArtifactVersion) error {
	file, err := s.openVersion(ctx, version, nil)
	if err != nil {
		return err
	}
	return file.Close()
}

func (s *Store) ReadVersionPage(ctx context.Context, version domain.ArtifactVersion, offset int64, length int, forceBase64 bool) (VersionPage, error) {
	if offset < 0 || length <= 0 || (version.Size >= 0 && offset > version.Size) {
		return VersionPage{}, ErrRange
	}
	var encoding versionEncoding
	var observer io.Writer
	if !forceBase64 {
		observer = &encoding
	}
	file, err := s.openVersion(ctx, version, observer)
	if err != nil {
		return VersionPage{}, err
	}
	defer file.Close()
	data := make([]byte, min(int64(length), version.Size-offset))
	_, readErr := file.ReadAt(data, offset)
	if err := ctx.Err(); err != nil {
		return VersionPage{}, err
	}
	if readErr != nil {
		return VersionPage{}, errors.Join(ErrCorrupt, readErr)
	}
	if !forceBase64 && !encoding.binary && encoding.size == 0 {
		end := len(data) - incompleteUTF8(data)
		if (end > 0 || len(data) == 0) && utf8.Valid(data[:end]) {
			return VersionPage{Data: data[:end], Encoding: "utf-8"}, nil
		}
	}
	return VersionPage{Data: data, Encoding: "base64"}, nil
}

func incompleteUTF8(data []byte) int {
	for at := len(data) - 1; at >= max(0, len(data)-utf8.UTFMax+1); at-- {
		if utf8.RuneStart(data[at]) {
			if !utf8.FullRune(data[at:]) {
				return len(data) - at
			}
			break
		}
	}
	return 0
}

type versionEncoding struct {
	tail   [utf8.UTFMax]byte
	size   int
	binary bool
}

func (encoding *versionEncoding) Write(p []byte) (int, error) {
	n := len(p)
	if encoding.binary || bytes.IndexByte(p, 0) >= 0 {
		encoding.binary = true
		return n, nil
	}
	if encoding.size != 0 {
		for len(p) != 0 && !utf8.FullRune(encoding.tail[:encoding.size]) {
			encoding.tail[encoding.size] = p[0]
			encoding.size++
			p = p[1:]
		}
		if !utf8.FullRune(encoding.tail[:encoding.size]) {
			return n, nil
		}
		if !utf8.Valid(encoding.tail[:encoding.size]) {
			encoding.binary = true
			return n, nil
		}
	}
	end := len(p) - incompleteUTF8(p)
	encoding.binary = !utf8.Valid(p[:end])
	encoding.size = copy(encoding.tail[:], p[end:])
	return n, nil
}

func (s *Store) ReadVersion(version domain.ArtifactVersion) (domain.ArtifactContent, error) {
	reader, err := s.openVersion(context.Background(), version, nil)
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
