package artifactfs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"unicode/utf8"
)

var ErrRange = errors.New("文件分块范围无效")

type BlobPage struct {
	Data     []byte
	Encoding string
}

func (s *Store) openSizedBlob(ctx context.Context, blob Blob, observer io.Writer) (*os.File, error) {
	if blob.Size < 0 || blob.Size > s.maxBytes {
		return nil, ErrCorrupt
	}
	file, err := s.openBlob(ctx, blob.Hash, observer)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || info.Size() != blob.Size {
		return nil, errors.Join(ErrCorrupt, err, file.Close())
	}
	if err := ctx.Err(); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}

func (s *Store) ReadBlobPage(ctx context.Context, blob Blob, offset int64, length int, forceBase64 bool) (BlobPage, error) {
	if offset < 0 || length <= 0 || (blob.Size >= 0 && offset > blob.Size) {
		return BlobPage{}, ErrRange
	}
	var encoding blobEncoding
	var observer io.Writer
	if !forceBase64 {
		observer = &encoding
	}
	file, err := s.openSizedBlob(ctx, blob, observer)
	if err != nil {
		return BlobPage{}, err
	}
	defer file.Close()
	data := make([]byte, min(int64(length), blob.Size-offset))
	_, readErr := file.ReadAt(data, offset)
	if err := ctx.Err(); err != nil {
		return BlobPage{}, err
	}
	if readErr != nil {
		return BlobPage{}, errors.Join(ErrCorrupt, readErr)
	}
	if !forceBase64 && !encoding.binary && encoding.size == 0 {
		end := len(data) - incompleteUTF8(data)
		if (end > 0 || len(data) == 0) && utf8.Valid(data[:end]) {
			return BlobPage{Data: data[:end], Encoding: "utf-8"}, nil
		}
	}
	return BlobPage{Data: data, Encoding: "base64"}, nil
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

type blobEncoding struct {
	tail   [utf8.UTFMax]byte
	size   int
	binary bool
}

func (encoding *blobEncoding) Write(p []byte) (int, error) {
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
