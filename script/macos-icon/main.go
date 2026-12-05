package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"math"
	"os"

	xdraw "golang.org/x/image/draw"
)

// main 读取原图和输出路径，生成 macOS 图标文件。
func main() {
	// 1. 读取命令行参数。
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: macos-icon source.png AppIcon.icns")
		os.Exit(2)
	}

	// 2. 生成图标并报告错误。
	if err := writeMacOSIcon(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// writeMacOSIcon 读取方形 PNG，套用 macOS 图标模板并保存 ICNS。
func writeMacOSIcon(sourcePath, iconPath string) error {
	// 1. 读取方形原图。
	file, err := os.Open(sourcePath)
	if err != nil {
		return err
	}
	defer file.Close()
	source, err := png.Decode(file)
	if err != nil {
		return fmt.Errorf("decode %s: %w", sourcePath, err)
	}
	if bounds := source.Bounds(); bounds.Dx() != bounds.Dy() {
		return fmt.Errorf("%s: expected a square PNG, got %d×%d", sourcePath, bounds.Dx(), bounds.Dy())
	}

	// 2. 合成图标并编码所有尺寸。
	icon, err := encodeICNS(renderMacOSIcon(source))
	if err != nil {
		return err
	}

	// 3. 写出完整的 ICNS 文件。
	return os.WriteFile(iconPath, icon, 0o644)
}

// renderMacOSIcon 将原图裁成居中的圆角主体，在透明画布上合成阴影。
func renderMacOSIcon(source image.Image) *image.NRGBA {
	const (
		canvasSize    = 1024
		artworkSize   = 824
		artworkInset  = (canvasSize - artworkSize) / 2
		cornerRadius  = 185.4
		shadowOffsetY = 10
		shadowBlur    = 28.0
		shadowOpacity = 0.30
	)
	artworkBounds := image.Rect(artworkInset, artworkInset, canvasSize-artworkInset, canvasSize-artworkInset)

	// 1. 用像素中心到圆角轮廓的距离生成抗锯齿遮罩。
	mask := image.NewAlpha(artworkBounds)
	for y := artworkBounds.Min.Y; y < artworkBounds.Max.Y; y++ {
		dy := max(math.Abs(float64(y)+0.5-canvasSize/2)-(artworkSize/2-cornerRadius), 0)
		for x := artworkBounds.Min.X; x < artworkBounds.Max.X; x++ {
			dx := max(math.Abs(float64(x)+0.5-canvasSize/2)-(artworkSize/2-cornerRadius), 0)
			coverage := min(max(cornerRadius+0.5-math.Hypot(dx, dy), 0), 1)
			mask.Pix[mask.PixOffset(x, y)] = uint8(math.Round(255 * coverage))
		}
	}

	// 2. 将轮廓下移并作高斯模糊，生成半透明的黑色阴影。
	icon := image.NewNRGBA(image.Rect(0, 0, canvasSize, canvasSize))
	shadowMask := image.NewAlpha(icon.Bounds())
	draw.Draw(shadowMask, artworkBounds.Add(image.Pt(0, shadowOffsetY)), mask, artworkBounds.Min, draw.Src)
	blurShadow(icon, shadowMask, shadowBlur/2, shadowOpacity)

	// 3. 把原图缩放到主体区域，沿圆角遮罩盖在阴影上。
	artwork := image.NewNRGBA(artworkBounds)
	xdraw.CatmullRom.Scale(artwork, artworkBounds, source, source.Bounds(), draw.Src, nil)
	draw.DrawMask(icon, artworkBounds, artwork, artworkBounds.Min, mask, artworkBounds.Min, draw.Over)
	return icon
}

// blurShadow 将轮廓先横向、再纵向模糊，把黑色阴影的透明度写入画布。
func blurShadow(icon *image.NRGBA, mask *image.Alpha, sigma, opacity float64) {
	// 1. 对三倍标准差内的高斯权重归一化。
	radius := int(math.Ceil(3 * sigma))
	weights := make([]float64, 2*radius+1)
	var sum float64
	for i := range weights {
		distance := float64(i-radius) / sigma
		weights[i] = math.Exp(-0.5 * distance * distance)
		sum += weights[i]
	}
	for i := range weights {
		weights[i] /= sum
	}

	// 2. 横向卷积遮罩，画布外按透明处理。
	width, height := mask.Rect.Dx(), mask.Rect.Dy()
	horizontal := make([]float64, width*height)
	for y := range height {
		row := mask.Pix[y*width : (y+1)*width]
		for x := range width {
			var alpha float64
			for i := max(-radius, -x); i <= min(radius, width-1-x); i++ {
				alpha += float64(row[x+i]) * weights[i+radius]
			}
			horizontal[y*width+x] = alpha
		}
	}

	// 3. 纵向卷积并应用阴影不透明度。
	for y := range height {
		for x := range width {
			var alpha float64
			for i := max(-radius, -y); i <= min(radius, height-1-y); i++ {
				alpha += horizontal[(y+i)*width+x] * weights[i+radius]
			}
			icon.Pix[icon.PixOffset(x, y)+3] = uint8(math.Round(alpha * opacity))
		}
	}
}

// encodeICNS 将五种逻辑尺寸的普通和 Retina 图像写入一个 ICNS 容器。
func encodeICNS(icon *image.NRGBA) ([]byte, error) {
	// 1. 按 macOS iconutil 使用的尺寸类型编码 ARGB 或 PNG。
	var icns bytes.Buffer
	icns.WriteString("icns\x00\x00\x00\x00")
	for _, entry := range []struct {
		kind string
		size int
	}{
		{"ic04", 16}, {"ic11", 32}, // 16pt 与 16pt @2x
		{"ic05", 32}, {"ic12", 64}, // 32pt 与 32pt @2x
		{"ic07", 128}, {"ic13", 256}, // 128pt 与 128pt @2x
		{"ic08", 256}, {"ic14", 512}, // 256pt 与 256pt @2x
		{"ic09", 512}, {"ic10", 1024}, // 512pt 与 512pt @2x
	} {
		scaled := icon
		if entry.size != icon.Bounds().Dx() {
			scaled = image.NewNRGBA(image.Rect(0, 0, entry.size, entry.size))
			xdraw.CatmullRom.Scale(scaled, scaled.Bounds(), icon, icon.Bounds(), draw.Src, nil)
		}
		var payload bytes.Buffer
		if entry.kind == "ic04" || entry.kind == "ic05" {
			writeICNSARGB(&payload, scaled)
		} else if err := png.Encode(&payload, scaled); err != nil {
			return nil, fmt.Errorf("encode ICNS %s: %w", entry.kind, err)
		}
		icns.WriteString(entry.kind)
		icns.Write(binary.BigEndian.AppendUint32(nil, uint32(payload.Len()+8)))
		icns.Write(payload.Bytes())
	}

	// 2. 填入 ICNS 总长度。
	data := icns.Bytes()
	binary.BigEndian.PutUint32(data[4:8], uint32(len(data)))
	return data, nil
}

// writeICNSARGB 写出 macOS 读取的 16pt 和 32pt 标准倍率图像。
func writeICNSARGB(payload *bytes.Buffer, icon *image.NRGBA) {
	// 1. 按 A、R、G、B 的顺序分通道写入 ICNS RLE 原文块，每块最多 128 字节。
	payload.WriteString("ARGB")
	pixelCount := len(icon.Pix) / 4
	for _, channel := range []int{3, 0, 1, 2} {
		for start := 0; start < pixelCount; start += 128 {
			count := min(128, pixelCount-start)
			payload.WriteByte(byte(count - 1))
			for pixel := start; pixel < start+count; pixel++ {
				payload.WriteByte(icon.Pix[pixel*4+channel])
			}
		}
	}
}
