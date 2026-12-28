package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"runtime"
	"strings"
	"testing"

	"github.com/skip2/go-qrcode"
)

func TestPairingCodeImages(t *testing.T) {
	text := strings.Repeat("fixture-1234", 56)
	data, err := qrcode.Encode(text, qrcode.Medium, 640)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if got, err := decodeCode(ctx, data); err != nil || got != text {
		t.Fatal("PNG 识别结果与原内容不符")
	}
	single, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	var photo bytes.Buffer
	if err := jpeg.Encode(&photo, single, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	if got, err := decodeCode(ctx, photo.Bytes()); err != nil || got != text {
		t.Fatal("JPEG 识别结果与原内容不符")
	}
	both := image.NewGray(image.Rect(0, 0, 1280, 640))
	for _, x := range []int{0, 640} {
		draw.Draw(both, single.Bounds().Add(image.Pt(x, 0)), single, image.Point{}, draw.Src)
	}
	var multiple bytes.Buffer
	if err := png.Encode(&multiple, both); err != nil {
		t.Fatal(err)
	}
	oversized := bytes.Clone(data)
	binary.BigEndian.PutUint32(oversized[16:], 8193)
	binary.BigEndian.PutUint32(oversized[29:], crc32.ChecksumIEEE(oversized[12:29]))
	for name, input := range map[string][]byte{
		"multiple": multiple.Bytes(), "dimensions": oversized, "length": make([]byte, maxCodePhoto+1),
		"invalid": []byte(text), "truncated": data[:len(data)/2],
	} {
		t.Run(name, func(t *testing.T) {
			got, err := decodeCode(ctx, input)
			if got != "" || err == nil || strings.Contains(err.Error(), text) {
				t.Fatal("应拒绝该图片，且不能回显内容")
			}
		})
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := decodeCode(cancelled, data); !errors.Is(err, context.Canceled) {
		t.Fatal("未处理已取消的扫码")
	}
	if runtime.GOOS != "android" && runtime.GOOS != "ios" {
		if code, err := scanCode(ctx); err == nil || code != "" {
			t.Fatal("桌面端应提示使用图片导入")
		}
	}
}
