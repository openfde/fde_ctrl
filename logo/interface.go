package logo

import (
	"fde_ctrl/conf"
	"fde_ctrl/logger"
	"image"
	"image/color"
	"image/draw"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"


	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

var (
	embeddedFontOnce sync.Once
	embeddedFont     *opentype.Font
)

func getEmbeddedFont() *opentype.Font {
	embeddedFontOnce.Do(func() {
		ft, err := opentype.Parse(embeddedFontData)
		if err != nil {
			logger.Error("parse_embedded_font_failed", nil, err)
			return
		}
		embeddedFont = ft
	})
	return embeddedFont
}

type Logo interface {
	// SetUpgrading()
	Show()
	Dismiss()
}





func ShowLogo(xdgSessionType string) {
	var logo Logo
	if xdgSessionType == "wayland" {
		logo = &WaylandLogo{}
	} else {
		logo = &X11Logo{}
	}
	logo.Show()
}

func DismissLogo(xdgSessionType string) {
	var logo Logo
	if xdgSessionType == "wayland" {
		logo = &WaylandLogo{}
	} else {
		logo = &X11Logo{}
	}
	logo.Dismiss()
}

func setDensity(density int) {
	cmd := exec.Command("fde_fs", "-density", strconv.Itoa(density))
	output, err := cmd.CombinedOutput()
	if err != nil {
		logger.Error("set density failed", map[string]interface{}{
			"density": density,
			"output":  string(output),
		}, err)
	} else {
		logger.Warn("set density %d success\n", density)
	}
}

const waydroidDataKey = `session_defaults["waydroid_data"]`

// shouldSkipDensity 读取 waydroid 配置中的 waydroid_data 路径，
// 末尾为 openfde17 时不再设置 density；openfde、openfde14 等仍按原逻辑设置。
func shouldSkipDensity() bool {
	const configFile = "/usr/lib/waydroid/tools/config/__init__.py"
	data, err := os.ReadFile(configFile)
	if err != nil {
		logger.Warn("read_waydroid_config_for_density_failed", err)
		return false
	}

	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		if !strings.HasPrefix(strings.TrimSpace(line), waydroidDataKey) {
			continue
		}

		expr := strings.TrimSpace(line)
		for j := i + 1; j < len(lines) && strings.HasSuffix(strings.TrimSpace(expr), `\`); j++ {
			expr = strings.TrimSuffix(strings.TrimSpace(expr), `\`) + " " + strings.TrimSpace(lines[j])
		}

		value := strings.TrimRight(strings.TrimSpace(expr), `"'`)
		logger.Info("waydroid_data_for_density", value)
		return strings.HasSuffix(value, "openfde17")
	}
	return false
}

const ENV_OPENFDE_UPGRADING = conf.EnvOpenfdeUpgrading

func SetUpgrading() {
	os.Setenv(ENV_OPENFDE_UPGRADING, "1")
}

// markSplashReady 在首帧绘出后通知主进程可以开始安装。
func markSplashReady() {
	conf.MarkSplashReady()
}


// FdeInstallProgressFile 由 deb postinst 逐行追加安装里程碑百分比（10/15/.../100）。
const FdeInstallProgressFile = "/tmp/fde_installing_process"

// readUpgradeProgress 取最后一行有效整数作为当前百分比；文件不存在时返回 known=false。
func readUpgradeProgress() (int, bool) {
	data, err := os.ReadFile(FdeInstallProgressFile)
	if err != nil {
		return 0, false
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		n, err := strconv.Atoi(strings.TrimSpace(lines[i]))
		if err == nil {
			if n < 0 {
				n = 0
			}
			if n > 100 {
				n = 100
			}
			return n, true
		}
	}
	return 0, false
}

// loadUpgradeBase 只解码一次背景图并居中平铺到屏幕尺寸，供动画帧复用。
func loadUpgradeBase(screenWidth, screenHeight int) *image.RGBA {
	f, err := os.Open("/usr/share/backgrounds/openfde.png")
	if err != nil {
		logger.Error("open_image", nil, err)
		return nil
	}
	defer f.Close()

	img, _, err := image.Decode(f)
	if err != nil {
		logger.Error("decode_image", nil, err)
		return nil
	}
	imgWidth := img.Bounds().Dx()
	imgHeight := img.Bounds().Dy()

	result := image.NewRGBA(image.Rect(0, 0, screenWidth, screenHeight))
	var sRGBBackgroundOfLogo color.RGBA = color.RGBA{61, 60, 54, 255}
	draw.Draw(result, result.Bounds(), &image.Uniform{sRGBBackgroundOfLogo}, image.Point{}, draw.Src)

	offsetX := (screenWidth - imgWidth) / 2
	offsetY := (screenHeight - imgHeight) / 2
	dstRect := image.Rect(offsetX, offsetY, offsetX+imgWidth, offsetY+imgHeight)
	draw.Draw(result, dstRect, img, img.Bounds().Min, draw.Over)
	return result
}

// CenterTileOpenFDE draws the OpenFDE logo centered on a screen-sized background.
func CenterTileOpenFDE(screenWidth, screenHeight int) image.Image {
	base := loadUpgradeBase(screenWidth, screenHeight)
	if base == nil {
		return nil
	}
	if os.Getenv(ENV_OPENFDE_UPGRADING) == "1" {
		return renderUpgradeFrame(base, 0)
	}
	return base
}

var upgradeFontCache sync.Map

func getUpgradeFont(fontSize float64) font.Face {
	key := int(fontSize)
	if v, ok := upgradeFontCache.Load(key); ok {
		return v.(font.Face)
	}
	face := loadFontFace(fontSize)
	upgradeFontCache.Store(key, face)
	return face
}

func loadFontFace(fontSize float64) font.Face {
	// 优先使用内嵌字体，完全不依赖宿主机安装的字体文件。
	if ft := getEmbeddedFont(); ft != nil {
		if f, err := opentype.NewFace(ft, &opentype.FaceOptions{
			Size:    fontSize,
			DPI:     72,
			Hinting: font.HintingFull,
		}); err == nil {
			return f
		}
	}
	// 兜底：opentype.Parse 不支持 .ttc 集合，仅尝试标准 .ttf/.otf。
	candidates := []string{
		"/usr/share/fonts/truetype/noto/NotoSansDisplay-Regular.ttf",
		"/usr/share/fonts/truetype/noto/NotoSans-Regular.ttf",
		"/usr/share/fonts/truetype/ubuntu/Ubuntu-R.ttf",
		"/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf",
		"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
		"/usr/share/fonts/truetype/noto/NotoSansCJK-Regular.ttc",
		"/usr/share/fonts/opentype/noto/NotoSansCJKsc-Regular.otf",
	}
	for _, p := range candidates {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		ft, err := opentype.Parse(data)
		if err != nil {
			continue
		}
		f, err := opentype.NewFace(ft, &opentype.FaceOptions{
			Size:    fontSize,
			DPI:     72,
			Hinting: font.HintingFull,
		})
		if err == nil {
			return f
		}
	}
	if ft, err := opentype.Parse(goregular.TTF); err == nil {
		if f, err := opentype.NewFace(ft, &opentype.FaceOptions{
			Size:    fontSize,
			DPI:     72,
			Hinting: font.HintingFull,
		}); err == nil {
			return f
		}
	}
	return basicfont.Face7x13
}

func drawTextWithShadow(dst *image.RGBA, text string, face font.Face, x, y int) {
	shadow := &font.Drawer{
		Dst:  dst,
		Src:  image.NewUniform(color.RGBA{32, 32, 32, 255}),
		Face: face,
		Dot:  fixed.P(x + 2, y + 2),
	}
	shadow.DrawString(text)
	d := &font.Drawer{
		Dst:  dst,
		Src:  image.NewUniform(color.RGBA{255, 255, 255, 255}),
		Face: face,
		Dot:  fixed.P(x, y),
	}
	d.DrawString(text)
}

// drawThinnedText 将文字绘到临时灰度掩码后做轻微腐蚀，使笔画约收细 10%，
// 再以不透明方式合成到 dst（阴影 + 白色正文），最终帧 alpha 恒为 255。
func drawThinnedText(dst *image.RGBA, text string, face font.Face, x, y int) {
	m := face.Metrics()
	ascent := int(float64(m.Ascent) / 64)
	descent := int(float64(m.Descent) / 64)
	if descent < 0 {
		descent = -descent
	}
	w := (&font.Drawer{Face: face}).MeasureString(text).Ceil() + 8
	h := ascent + descent + 8
	if w <= 8 || h <= 8 {
		return
	}
	mask := image.NewAlpha(image.Rect(0, 0, w, h))
	d := &font.Drawer{
		Dst:  mask,
		Src:  image.NewUniform(color.Alpha{A: 255}),
		Face: face,
		Dot:  fixed.P(4, 4+ascent),
	}
	d.DrawString(text)

	thin := image.NewAlpha(mask.Bounds())
	for py := 1; py < h-1; py++ {
		for px := 1; px < w-1; px++ {
			c := mask.AlphaAt(px, py).A
			mn := c
			for _, o := range [][2]int{{-1, 0}, {1, 0}, {0, -1}, {0, 1}} {
				if v := mask.AlphaAt(px+o[0], py+o[1]).A; v < mn {
					mn = v
				}
			}
			thin.SetAlpha(px, py, color.Alpha{A: uint8(float64(c)*0.25 + float64(mn)*0.75)})
		}
	}

	composite := func(ox, oy int, col color.RGBA) {
		b := dst.Bounds()
		for py := 0; py < h; py++ {
			ty := y - (4 + ascent) + py + oy
			if ty < b.Min.Y || ty >= b.Max.Y {
				continue
			}
			for px := 0; px < w; px++ {
				a := thin.AlphaAt(px, py).A
				if a == 0 {
					continue
				}
				tx := x - 4 + px + ox
				if tx < b.Min.X || tx >= b.Max.X {
					continue
				}
				blendOpaquePixel(dst.Pix, dst.PixOffset(tx, ty), col, float64(a)/255)
			}
		}
	}
	composite(2, 2, color.RGBA{32, 32, 32, 255})
	composite(0, 0, color.RGBA{255, 255, 255, 255})
}

// DrawInstallingText overlays centered bottom text with a subtle shadow.
func DrawInstallingText(src image.Image, text string, fontSize float64) *image.RGBA {
	b := src.Bounds()
	dst := image.NewRGBA(b)
	draw.Draw(dst, b, src, b.Min, draw.Src)
	face := getUpgradeFont(fontSize)
	w := (&font.Drawer{Face: face}).MeasureString(text).Round()
	x := (b.Dx() - w) / 2
	y := b.Dy() - int(fontSize*1.4)
	if y < int(fontSize) {
		y = b.Dy() / 2
	}
	drawTextWithShadow(dst, text, face, x, y)
	return dst
}

func mixRGBA(a, b color.RGBA, t float64) color.RGBA {
	return color.RGBA{
		R: uint8(float64(a.R)*(1-t) + float64(b.R)*t + 0.5),
		G: uint8(float64(a.G)*(1-t) + float64(b.G)*t + 0.5),
		B: uint8(float64(a.B)*(1-t) + float64(b.B)*t + 0.5),
		A: 255,
	}
}

// blendOpaquePixel 只在不透明底图上做颜色混合，保证结果 alpha 恒为 255。
func blendOpaquePixel(pix []byte, off int, c color.RGBA, alpha float64) {
	if alpha >= 1 {
		pix[off] = c.R
		pix[off+1] = c.G
		pix[off+2] = c.B
		pix[off+3] = 255
		return
	}
	if alpha <= 0 {
		return
	}
	inv := 1 - alpha
	pix[off] = uint8(float64(pix[off])*inv + float64(c.R)*alpha + 0.5)
	pix[off+1] = uint8(float64(pix[off+1])*inv + float64(c.G)*alpha + 0.5)
	pix[off+2] = uint8(float64(pix[off+2])*inv + float64(c.B)*alpha + 0.5)
	pix[off+3] = 255
}

// fillRoundedGradient 绘制带抗锯齿圆角与纵向渐变的矩形，Qt Fusion 风格进度条的基础图元。
func fillRoundedGradient(dst *image.RGBA, r image.Rectangle, radius int, grad func(float64) color.RGBA) {
	r = r.Intersect(dst.Bounds())
	w, h := r.Dx(), r.Dy()
	if w <= 0 || h <= 0 {
		return
	}
	if radius < 0 {
		radius = 0
	}
	if radius > w/2 {
		radius = w / 2
	}
	if radius > h/2 {
		radius = h / 2
	}
	left := float64(r.Min.X + radius)
	right := float64(r.Max.X - radius)
	top := float64(r.Min.Y + radius)
	bottom := float64(r.Max.Y - radius)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		c := grad((float64(y-r.Min.Y) + 0.5) / float64(h))
		cy := float64(y) + 0.5
		ny := math.Min(math.Max(cy, top), bottom)
		for x := r.Min.X; x < r.Max.X; x++ {
			coverage := 1.0
			if radius > 0 {
				cx := float64(x) + 0.5
				nx := math.Min(math.Max(cx, left), right)
				coverage = float64(radius) + 0.5 - math.Hypot(cx-nx, cy-ny)
				if coverage <= 0 {
					continue
				}
				if coverage > 1 {
					coverage = 1
				}
			}
			blendOpaquePixel(dst.Pix, dst.PixOffset(x, y), c, coverage)
		}
	}
}

// renderUpgradeFrame 在缓存底图上叠加静态 "Upgrading" 标题与 Qt Fusion 风格进度条。
// 进度条包含圆角凹槽、纵向渐变圆角 chunk、斜面高光与缓慢扫过的柔和高光；
// frame 仅驱动高光位置，进度来源为 deb postinst 写入的进度文件。
// 所有混合都在不透明底图上完成，最终帧每个像素 alpha 恒为 255，避免 X11 ARGB 混色杂线。
func renderUpgradeFrame(base *image.RGBA, frame int) *image.RGBA {
	b := base.Bounds()
	dst := image.NewRGBA(b)
	draw.Draw(dst, b, base, b.Min, draw.Src)
	if os.Getenv(ENV_OPENFDE_UPGRADING) != "1" {
		return dst
	}

	fontSize := float64(b.Dy()) * 0.06
	if fontSize < 56 {
		fontSize = 56
	}
	// lift 让标题、进度条与百分比整体上移，给屏幕底部留出空间
	lift := int(fontSize * 0.8)
	face := getUpgradeFont(fontSize)
	const title = "Upgrading"
	titleY := b.Dy() - int(fontSize*2.35) - lift
	if titleY < int(fontSize) {
		titleY = b.Dy()/3 - lift/2
	}
	titleW := (&font.Drawer{Face: face}).MeasureString(title).Round()
	titleX := (b.Dx() - titleW) / 2
	drawThinnedText(dst, title, face, titleX, titleY)

	// 进度条：圆角外框 + 凹槽 + 渐变 chunk + 柔和高光
	percent, known := readUpgradeProgress()
	barW := b.Dx() / 2
	if barW > 720 {
		barW = 720
	}
	if barW < 240 {
		barW = 240
	}
	barH := b.Dy() / 60
	if barH < 10 {
		barH = 10
	}
	if barH > 20 {
		barH = 20
	}
	barX := (b.Dx() - barW) / 2
	barY := b.Dy() - int(fontSize*1.05) - lift
	if barY < titleY+int(fontSize*1.15) {
		barY = b.Dy() - barH - 16 - lift
	}
	barRadius := 6
	if barRadius > barH/2 {
		barRadius = barH / 2
	}
	bar := image.Rect(barX, barY, barX+barW, barY+barH)
	inner := image.Rect(barX+1, barY+1, barX+barW-1, barY+barH-1)

	borderTop := color.RGBA{154, 165, 177, 255}
	borderBottom := color.RGBA{116, 126, 138, 255}
	trackTop := color.RGBA{36, 40, 46, 255}
	trackBottom := color.RGBA{52, 57, 65, 255}
	fillTop := color.RGBA{108, 196, 255, 255}
	fillMid := color.RGBA{61, 155, 233, 255}
	fillBottom := color.RGBA{43, 127, 209, 255}
	fillHighlight := color.RGBA{184, 228, 255, 255}
	fillShade := color.RGBA{36, 105, 176, 255}
	accentColor := color.RGBA{220, 255, 246, 255}

	fillGrad := func(t float64) color.RGBA {
		if t < 0.5 {
			return mixRGBA(fillTop, fillMid, t*2)
		}
		return mixRGBA(fillMid, fillBottom, (t-0.5)*2)
	}
	trackGrad := func(t float64) color.RGBA { return mixRGBA(trackTop, trackBottom, t) }
	borderGrad := func(t float64) color.RGBA { return mixRGBA(borderTop, borderBottom, t) }

	fillRoundedGradient(dst, bar, barRadius, borderGrad)
	fillRoundedGradient(dst, inner, barRadius-1, trackGrad)

	innerW := inner.Dx()
	innerH := inner.Dy()
	fillRadius := innerH / 2
	drawChunk := func(chunk image.Rectangle) {
		r := fillRadius
		if r > chunk.Dx()/2 {
			r = chunk.Dx() / 2
		}
		fillRoundedGradient(dst, chunk, r, fillGrad)
		if chunk.Dx() > 2*r {
			for x := chunk.Min.X + r; x < chunk.Max.X-r; x++ {
				blendOpaquePixel(dst.Pix, dst.PixOffset(x, inner.Min.Y), fillHighlight, 0.85)
				blendOpaquePixel(dst.Pix, dst.PixOffset(x, inner.Max.Y-1), fillShade, 0.85)
			}
		}
	}

	if known && percent > 0 {
		fillW := innerW * percent / 100
		fillRect := image.Rect(inner.Min.X, inner.Min.Y, inner.Min.X+fillW, inner.Max.Y)
		drawChunk(fillRect)
		// 第二层动态：在 0..percent 已填充区间内，一段中间与蓝色条等高、
		// 两端收成圆润尖头的柳叶形亮段左右往返。
		segW := fillW / 5
		if segW < 18 {
			segW = 18
		}
		if segW > 28 {
			segW = 28
		}
		if segW > fillW {
			segW = fillW
		}
		travel := fillW - segW
		if travel >= 0 {
			phase := frame % 24
			if phase > 12 {
				phase = 24 - phase
			}
			cx := float64(fillRect.Min.X) + float64(segW)/2 + float64(travel)*float64(phase)/12
			halfSeg := float64(segW) / 2
			cy := float64(inner.Min.Y+inner.Max.Y) / 2
			halfBar := float64(innerH) / 2
			// 圆头亮段可以一路走到蓝色填充的两个末端，不再裁掉圆角端头的轨迹
			x0 := fillRect.Min.X
			x1 := fillRect.Max.X
			if low := int(cx - halfSeg); low > x0 {
				x0 = low
			}
			if high := int(cx + halfSeg) + 1; high < x1 {
				x1 = high
			}
			for x := x0; x < x1; x++ {
				u := (float64(x) + 0.5 - cx) / halfSeg
				if u < -1 || u > 1 {
					continue
				}
				// 椭圆收尖：中部达到蓝色条全高，两端平滑收成圆润尖头
				hh := halfBar * math.Sqrt(1-u*u)
				if hh < 0.5 {
					continue
				}
				y0 := int(math.Ceil(cy - hh - 0.5))
				y1 := int(math.Floor(cy + hh + 0.5))
				if y0 < inner.Min.Y {
					y0 = inner.Min.Y
				}
				if y1 > inner.Max.Y {
					y1 = inner.Max.Y
				}
				for y := y0; y < y1; y++ {
					cov := math.Min(1, hh-math.Abs(float64(y)+0.5-cy)+0.5)
					if cov <= 0 {
						continue
					}
					blendOpaquePixel(dst.Pix, dst.PixOffset(x, y), accentColor, 0.85*cov)
				}
			}
		}
	} else {
		// 尚无进度数据时，滑动一段圆角渐变亮块提示安装正在进行。
		chunkW := innerW / 5
		if chunkW < 48 {
			chunkW = 48
		}
		phase := frame % 20
		if phase >= 10 {
			phase = 20 - phase
		}
		cx := inner.Min.X + (innerW-chunkW)*phase/10
		drawChunk(image.Rect(cx, inner.Min.Y, cx+chunkW, inner.Max.Y))
	}

	// 百分比放到进度条上方居中；动态效果由进度条内的往返高光单独承担。
	if known {
		pctFace := getUpgradeFont(float64(barH) * 1.9)
		pctText := strconv.Itoa(percent) + "%"
		pctW := (&font.Drawer{Face: pctFace}).MeasureString(pctText).Round()
		pctX := (b.Dx() - pctW) / 2
		pctCenterY := (titleY + barY) / 2
		// font.Drawer 的 Dot.Y 是基线，字形上下范围为 [baseline-ascent, baseline+descent]，
		// 故基线 = 视觉中心 + (ascent - descent)/2。
		m := pctFace.Metrics()
		ascent := int(float64(m.Ascent) / 64)
		descent := int(float64(m.Descent) / 64)
		if descent < 0 {
			descent = -descent
		}
		pctY := pctCenterY + (ascent-descent)/2
		drawThinnedText(dst, pctText, pctFace, pctX, pctY)
	}
	return dst
}

const upgradeFrameInterval = 200 * time.Millisecond