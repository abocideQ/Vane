package sub

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"strings"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
)

// ErrQRNotFound is returned when the image is valid but contains no readable QR code.
var ErrQRNotFound = errors.New("未识别到二维码，请更换更清晰的图片")

const (
	maxQRImageBytes  = 8 << 20
	maxQRImagePixels = 64_000_000 // protect against decompression bombs
)

// DecodeQRImage decodes the text payload of a QR code from PNG / JPEG / GIF
// image bytes. Everything happens locally in pure Go (gozxing); no network or
// external service is involved. The returned text is trimmed of surrounding
// whitespace.
func DecodeQRImage(data []byte) (text string, err error) {
	// gozxing is third-party image parsing code; never let a malformed image
	// panic the API server.
	defer func() {
		if r := recover(); r != nil {
			text = ""
			err = errors.New("二维码识别失败，图片格式可能不受支持")
		}
	}()
	if len(data) == 0 {
		return "", errors.New("图片内容为空")
	}
	if len(data) > maxQRImageBytes {
		return "", errors.New("图片过大（最大 8MB）")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("无法读取图片，仅支持 PNG / JPG / GIF: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > maxQRImagePixels {
		return "", errors.New("图片尺寸过大或无效")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("无法解析图片: %w", err)
	}
	bmp, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		return "", fmt.Errorf("初始化图像失败: %w", err)
	}
	reader := qrcode.NewQRCodeReader()
	result, err := reader.Decode(bmp, nil)
	if err != nil || result == nil {
		return "", ErrQRNotFound
	}
	text = strings.TrimSpace(result.GetText())
	if text == "" {
		return "", ErrQRNotFound
	}
	return text, nil
}
