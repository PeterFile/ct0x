//go:build unix

package artifactfs

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"os"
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
