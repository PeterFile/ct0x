package artifactfs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
)

func (s *Store) PutChunk(ctx context.Context, data []byte) (Blob, error) {
	if err := ctx.Err(); err != nil {
		return Blob{}, err
	}
	if int64(len(data)) > s.maxBytes {
		return Blob{}, ErrTooLarge
	}
	hash := sha256.Sum256(data)
	blob := Blob{Hash: hex.EncodeToString(hash[:]), Size: int64(len(data))}
	existing, err := s.openSizedBlob(ctx, blob, nil)
	if errors.Is(err, os.ErrNotExist) {
		return s.Put(bytes.NewReader(data))
	}
	if err != nil {
		return Blob{}, err
	}
	return blob, existing.Close()
}
