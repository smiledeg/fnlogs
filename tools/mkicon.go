// 生成日志中心图标：圆角方块渐变 + 三条日志行 + 状态点
// 用法: go run mkicon.go <输出目录>
package main

import (
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

const S = 4 // 超采样

func insideRoundRect(x, y, x0, y0, x1, y1, r float64) bool {
	if x < x0 || x > x1 || y < y0 || y > y1 {
		return false
	}
	cx := math.Min(math.Max(x, x0+r), x1-r)
	cy := math.Min(math.Max(y, y0+r), y1-r)
	dx, dy := x-cx, y-cy
	return dx*dx+dy*dy <= r*r
}

func blend(dst *image.RGBA, x, y int, c color.RGBA, a float64) {
	if a <= 0 {
		return
	}
	if a > 1 {
		a = 1
	}
	i := dst.PixOffset(x, y)
	sa := a * float64(c.A) / 255
	da := float64(dst.Pix[i+3]) / 255
	outA := sa + da*(1-sa)
	if outA <= 0 {
		return
	}
	src := [3]uint8{c.R, c.G, c.B}
	for k := 0; k < 3; k++ {
		dst.Pix[i+k] = uint8((float64(src[k])*sa + float64(dst.Pix[i+k])*da*(1-sa)) / outA)
	}
	dst.Pix[i+3] = uint8(outA * 255)
}

func render(size int) *image.RGBA {
	n := size * S
	img := image.NewRGBA(image.Rect(0, 0, n, n))
	pad := float64(n) * 0.045
	r := float64(n) * 0.23
	x0, y0 := pad, pad
	x1, y1 := float64(n)-pad, float64(n)-pad

	c1 := color.RGBA{0x4f, 0x8d, 0xff, 255}
	c2 := color.RGBA{0x22, 0xc3, 0xb4, 255}

	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			fx, fy := float64(x)+0.5, float64(y)+0.5
			if !insideRoundRect(fx, fy, x0, y0, x1, y1, r) {
				continue
			}
			t := (fx + fy) / (2 * float64(n))
			c := color.RGBA{
				uint8(float64(c1.R) + (float64(c2.R)-float64(c1.R))*t),
				uint8(float64(c1.G) + (float64(c2.G)-float64(c1.G))*t),
				uint8(float64(c1.B) + (float64(c2.B)-float64(c1.B))*t),
				255,
			}
			// 顶部高光
			if fy < y0+float64(n)*0.35 {
				c = blendWhite(c, 0.10*(1-(fy-y0)/(float64(n)*0.35)))
			}
			img.Set(x, y, c)
		}
	}

	// 三条日志行（白色圆角条）
	white := color.RGBA{255, 255, 255, 255}
	bars := []struct{ x0, x1, y, h float64 }{
		{0.24, 0.76, 0.30, 0.075},
		{0.24, 0.60, 0.44, 0.075},
		{0.24, 0.55, 0.58, 0.075},
	}
	for _, b := range bars {
		bx0 := (b.x0) * float64(n)
		bx1 := (b.x1) * float64(n)
		by := (b.y) * float64(n)
		bh := (b.h) * float64(n)
		rr := bh / 2
		for y := int(by) - 2; y < int(by+bh)+2; y++ {
			for x := int(bx0) - 2; x < int(bx1)+2; x++ {
				if insideRoundRect(float64(x)+0.5, float64(y)+0.5, bx0, by, bx1, by+bh, rr) {
					blend(img, x, y, white, 0.94)
				}
			}
		}
	}

	// 右下状态点
	cx, cy := 0.705*float64(n), 0.655*float64(n)
	cr := 0.072 * float64(n)
	for y := int(cy-cr) - 2; y <= int(cy+cr)+2; y++ {
		for x := int(cx-cr) - 2; x <= int(cx+cr)+2; x++ {
			dx, dy := float64(x)+0.5-cx, float64(y)+0.5-cy
			if dx*dx+dy*dy <= cr*cr {
				blend(img, x, y, color.RGBA{0xff, 0xff, 0xff, 255}, 0.96)
			}
		}
	}

	// 降采样
	out := image.NewRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var r8, g8, b8, a8 uint32
			for dy := 0; dy < S; dy++ {
				for dx := 0; dx < S; dx++ {
					i := img.PixOffset(x*S+dx, y*S+dy)
					al := uint32(img.Pix[i+3])
					r8 += uint32(img.Pix[i]) * al
					g8 += uint32(img.Pix[i+1]) * al
					b8 += uint32(img.Pix[i+2]) * al
					a8 += al
				}
			}
			if a8 == 0 {
				continue
			}
			cnt := uint32(S * S)
			out.Set(x, y, color.RGBA{
				uint8(r8 / a8), uint8(g8 / a8), uint8(b8 / a8), uint8(a8 / cnt),
			})
		}
	}
	return out
}

func blendWhite(c color.RGBA, t float64) color.RGBA {
	r := float64(c.R) + (255-float64(c.R))*t
	g := float64(c.G) + (255-float64(c.G))*t
	b := float64(c.B) + (255-float64(c.B))*t
	return color.RGBA{uint8(r), uint8(g), uint8(b), c.A}
}

func save(img *image.RGBA, path string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

func main() {
	dir := "."
	if len(os.Args) > 1 {
		dir = os.Args[1]
	}
	for _, size := range []int{64, 128, 256} {
		img := render(size)
		name := filepath.Join(dir, "icon_"+itoa(size)+".png")
		if err := save(img, name); err != nil {
			panic(err)
		}
		println("wrote", name)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
