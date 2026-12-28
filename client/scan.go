package main

import (
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"runtime"

	"github.com/egoist/mygo/plugins/imagepicker"
	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/multi/qrcode/detector"
	"github.com/makiuchi-d/gozxing/qrcode/decoder"
)

const maxCodePhoto = 16 << 20

var errUnreadableCode = errors.New("未能识别配对码，请确保图片中只有一个清晰完整的二维码")

func scanCode(ctx context.Context) (string, error) {
	if runtime.GOOS != "ios" && runtime.GOOS != "android" {
		return "", errors.New("此设备请导入主机上的二维码图片")
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	path, err := imagepicker.Capture(context.WithoutCancel(ctx))
	if err != nil {
		return "", errors.New("无法打开相机，请检查相机权限或导入二维码图片")
	}
	if path == "" {
		return "", errors.New("已取消拍照")
	}
	defer os.Remove(path)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	file, err := os.Open(path)
	if err != nil {
		return "", errors.New("无法打开拍摄的图片，请重新拍照")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxCodePhoto+1))
	if err != nil {
		return "", errors.New("无法读取拍摄的图片，请重新拍照")
	}
	return decodeCode(ctx, data)
}

func decodeCode(ctx context.Context, data []byte) (string, error) {
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if len(data) > maxCodePhoto {
		return "", errors.New("二维码图片不能超过 16 MiB")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != "jpeg" && format != "png" {
		return "", errors.New("请选择 PNG 或 JPEG 格式的二维码图片")
	}
	if cfg.Width > 8192 || cfg.Height > 8192 || cfg.Width*cfg.Height > 25_000_000 {
		return "", errors.New("图片尺寸过大，请裁剪后再导入")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return "", errUnreadableCode
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return readSingleCode(ctx, img)
}

func readSingleCode(ctx context.Context, img image.Image) (text string, err error) {
	defer func() {
		if recover() != nil {
			text, err = "", errUnreadableCode
		}
	}()
	bitmap, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		return "", errUnreadableCode
	}
	matrix, err := bitmap.GetBlackMatrix()
	if err != nil {
		return "", errUnreadableCode
	}
	centers := 0
	candidates, err := detector.NewMultiDetector(matrix).DetectMulti(map[gozxing.DecodeHintType]any{
		gozxing.DecodeHintType_TRY_HARDER: true,
		gozxing.DecodeHintType_NEED_RESULT_POINT_CALLBACK: gozxing.ResultPointCallback(func(gozxing.ResultPoint) {
			centers++
			if centers > 64 {
				panic(errUnreadableCode)
			}
		}),
	})
	if err != nil {
		return "", errUnreadableCode
	}
	reader := decoder.NewDecoder()
	for _, candidate := range candidates {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		code, err := reader.DecodeWithoutHint(candidate.GetBits())
		if err != nil {
			continue
		}
		if text != "" || code.HasStructuredAppend() || code.GetText() == "" {
			return "", errUnreadableCode
		}
		text = code.GetText()
	}
	if text == "" {
		return "", errUnreadableCode
	}
	return text, nil
}
