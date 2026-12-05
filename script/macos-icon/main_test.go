package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteMacOSIcon(t *testing.T) {
	for _, test := range []struct {
		name    string
		width   int
		height  int
		wantErr bool
	}{
		{name: "square artwork", width: 64, height: 64},
		{name: "non-square artwork", width: 64, height: 32, wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			// 1. 制作一张带可识别颜色的原图，生成磁盘上的 ICNS。
			dir := t.TempDir()
			sourcePath, iconPath := filepath.Join(dir, "source.png"), filepath.Join(dir, "AppIcon.icns")
			artwork := image.NewNRGBA(image.Rect(0, 0, test.width, test.height))
			draw.Draw(artwork, artwork.Bounds(), image.NewUniform(color.NRGBA{R: 255, A: 255}), image.Point{}, draw.Src)
			var source bytes.Buffer
			if err := png.Encode(&source, artwork); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(sourcePath, source.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
			err := writeMacOSIcon(sourcePath, iconPath)
			if test.wantErr {
				if err == nil {
					t.Fatal("accepted non-square artwork")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}

			// 2. 解包 ICNS，核对普通和 Retina 档位以及对应的像素尺寸。
			data, err := os.ReadFile(iconPath)
			if err != nil {
				t.Fatal(err)
			}
			if len(data) < 8 || string(data[:4]) != "icns" || int(binary.BigEndian.Uint32(data[4:8])) != len(data) {
				t.Fatal("invalid ICNS header")
			}
			wantSizes := map[string]int{
				"ic04": 16, "ic11": 32, "ic05": 32, "ic12": 64, "ic07": 128,
				"ic13": 256, "ic08": 256, "ic14": 512, "ic09": 512, "ic10": 1024,
			}
			for chunks := data[8:]; len(chunks) > 0; {
				if len(chunks) < 8 {
					t.Fatal("incomplete ICNS entry")
				}
				kind, length := string(chunks[:4]), int(binary.BigEndian.Uint32(chunks[4:8]))
				if length <= 8 || length > len(chunks) || wantSizes[kind] == 0 {
					t.Fatalf("invalid ICNS entry %q (%d bytes)", kind, length)
				}
				payload := chunks[8:length]
				size := wantSizes[kind]
				delete(wantSizes, kind)
				chunks = chunks[length:]
				if kind == "ic04" || kind == "ic05" {
					if !bytes.HasPrefix(payload, []byte("ARGB")) {
						t.Fatalf("expected ARGB for %q", kind)
					}
					continue
				}
				icon, err := png.Decode(bytes.NewReader(payload))
				if err != nil {
					t.Fatalf("decode %q: %v", kind, err)
				}
				if icon.Bounds().Size() != image.Pt(size, size) {
					t.Errorf("%q bounds = %v, want %dx%d", kind, icon.Bounds(), size, size)
				}
				if size == 1024 {
					checkMacOSArtwork(t, icon)
				}
			}
			if len(wantSizes) != 0 {
				t.Errorf("missing ICNS entries: %v", wantSizes)
			}
		})
	}
}

// checkMacOSArtwork 核对成品的中心颜色、主体边缘、圆角和阴影。
func checkMacOSArtwork(t *testing.T, icon image.Image) {
	t.Helper()

	// 1. 测量四条边的主体起点、终点及相邻边距。
	for _, test := range []struct {
		point    image.Point
		isOpaque bool
	}{
		{image.Pt(512, 512), true},
		{image.Pt(100, 512), true}, {image.Pt(923, 512), true},
		{image.Pt(512, 100), true}, {image.Pt(512, 923), true},
		{image.Pt(99, 512), false}, {image.Pt(924, 512), false},
		{image.Pt(512, 99), false}, {image.Pt(512, 924), false},
	} {
		pixel := color.NRGBAModel.Convert(icon.At(test.point.X, test.point.Y)).(color.NRGBA)
		if test.isOpaque && pixel != (color.NRGBA{R: 255, A: 255}) || !test.isOpaque && pixel.A == 255 {
			t.Errorf("pixel at %v = %v, opaque artwork expected: %t", test.point, pixel, test.isOpaque)
		}
	}

	// 2. 检查圆角区域透空、下侧阴影较深且为黑色。
	for _, point := range []image.Point{{X: 100, Y: 100}, {X: 923, Y: 100}, {X: 100, Y: 923}, {X: 923, Y: 923}} {
		if _, _, _, alpha := icon.At(point.X, point.Y).RGBA(); alpha != 0 {
			t.Errorf("corner at %v is not transparent", point)
		}
	}
	_, _, _, topAlpha := icon.At(512, 95).RGBA()
	r, g, b, bottomAlpha := icon.At(512, 928).RGBA()
	if r != 0 || g != 0 || b != 0 || bottomAlpha <= topAlpha || bottomAlpha > 77*257 {
		t.Errorf("unexpected shadow: top alpha %d, bottom RGBA (%d, %d, %d, %d)", topAlpha, r, g, b, bottomAlpha)
	}
}
