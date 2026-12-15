//go:build unix

package artifactfs

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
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
