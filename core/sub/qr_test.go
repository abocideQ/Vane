package sub

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
)

func makeQRPNG(t *testing.T, content string) []byte {
	t.Helper()
	writer := qrcode.NewQRCodeWriter()
	bm, err := writer.Encode(content, gozxing.BarcodeFormat_QR_CODE, 320, 320, nil)
	if err != nil {
		t.Fatalf("encode QR: %v", err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, bm); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestDecodeQRImage(t *testing.T) {
	cases := []string{
		"https://example.com/subscribe?token=abc123",
		"trojan://password@qr.example.com:443?sni=qr.example.com#QR-Node",
		"vless://11111111-1111-1111-1111-111111111111@us.example.com:443?security=tls#US-1\ntrojan://pw@hk.example.com:443#HK-1",
	}
	for _, content := range cases {
		img := makeQRPNG(t, content)
		got, err := DecodeQRImage(img)
		if err != nil {
			t.Fatalf("DecodeQRImage(%q): %v", content, err)
		}
		if got != content {
			t.Errorf("decoded %q, want %q", got, content)
		}
	}
}

func TestDecodeQRImageInvalidInputs(t *testing.T) {
	if _, err := DecodeQRImage(nil); err == nil {
		t.Errorf("empty image should fail")
	}
	if _, err := DecodeQRImage([]byte("not an image")); err == nil {
		t.Errorf("garbage bytes should fail")
	}
	// Valid PNG without any QR code.
	blank := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			blank.SetNRGBA(x, y, color.NRGBA{255, 255, 255, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, blank); err != nil {
		t.Fatal(err)
	}
	_, err := DecodeQRImage(buf.Bytes())
	if err == nil {
		t.Fatalf("blank image should not decode")
	}
	if !errors.Is(err, ErrQRNotFound) && !strings.Contains(err.Error(), "未识别到二维码") {
		t.Errorf("unexpected error for blank image: %v", err)
	}
}
