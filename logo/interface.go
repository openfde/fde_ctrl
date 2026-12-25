package logo

import (
	_ "embed"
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

//go:embed fonts/Ubuntu-L.ttf
var embeddedFontData []byte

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
		"/usr/share/fonts/truetype/ubuntu/Ubuntu-L.ttf",
		"/usr/share/fonts/truetype/noto/NotoSansDisplay-Regular.ttf",
		"/usr/share/fonts/truetype/noto/NotoSans-Regular.ttf",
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

// measureTrackedText 计算带字距的文本宽度（不含最后一个字符后的字距）。
func measureTrackedText(text string, face font.Face, tracking int) int {
	w := 0
	for _, r := range text {
		adv, _ := face.GlyphAdvance(r)
		w += adv.Round()
	}
	if len([]rune(text)) > 1 {
		w += tracking * (len([]rune(text)) - 1)
	}
	return w
}

// drawTrackedTextWithShadow 逐字绘制带字距的标题，营造更舒展的现代排版观感。
func drawTrackedTextWithShadow(dst *image.RGBA, text string, face font.Face, x, y, tracking int) {
	drawTracked := func(spacing int, c color.RGBA) {
		d := &font.Drawer{
			Dst:  dst,
			Src:  image.NewUniform(c),
			Face: face,
			Dot:  fixed.P(x+spacing, y+spacing),
		}
		for _, r := range text {
			d.DrawString(string(r))
			adv, _ := face.GlyphAdvance(r)
			d.Dot.X += adv + fixed.I(tracking)
		}
	}
	drawTracked(2, color.RGBA{32, 32, 32, 255})
	drawTracked(0, color.RGBA{242, 245, 249, 255})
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
	titleTracking := int(fontSize * 0.14)
	titleW := measureTrackedText(title, face, titleTracking)
	titleX := (b.Dx() - titleW) / 2
	drawTrackedTextWithShadow(dst, title, face, titleX, titleY, titleTracking)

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
	accentColor := color.RGBA{124, 242, 214, 255}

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
		// 第二层动态：在 0..percent 已填充区间内，用另一种颜色做柔和光带往返流动，
		// 这样即使百分比长时间不动，也能看出安装仍在进行。
		bandW := fillW / 3
		if bandW < 36 {
			bandW = 36
		}
		if bandW > fillW {
			bandW = fillW
		}
		travel := fillW - bandW
		if travel > 0 {
			phase := frame % 24
			if phase > 12 {
				phase = 24 - phase
			}
			bx0 := fillRect.Min.X + travel*phase/12
			cr := fillRadius
			if cr > fillW/2 {
				cr = fillW / 2
			}
			x0 := fillRect.Min.X + cr
			x1 := fillRect.Max.X - cr
			if x0 < bx0 {
				x0 = bx0
			}
			if x1 > bx0+bandW {
				x1 = bx0 + bandW
			}
			if x1 > x0 {
				for x := x0; x < x1; x++ {
					alpha := math.Sin(math.Pi*float64(x-bx0)/float64(bandW)) * 0.65
					if alpha <= 0 {
						continue
					}
					for y := inner.Min.Y + 2; y < inner.Max.Y-2; y++ {
						blendOpaquePixel(dst.Pix, dst.PixOffset(x, y), accentColor, alpha)
					}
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
		pctFace := getUpgradeFont(float64(barH) * 1.6)
		pctText := strconv.Itoa(percent) + "%"
		pctW := (&font.Drawer{Face: pctFace}).MeasureString(pctText).Round()
		pctX := (b.Dx() - pctW) / 2
		pctCenterY := (titleY + barY) / 2
		// font.Drawer 的 Dot.Y 是基线，按字体度量把文字中心对齐到 pctCenterY
		m := pctFace.Metrics()
		ascent := int(float64(m.Ascent) / 64)
		descent := int(float64(m.Descent) / 64)
		pctY := pctCenterY + (ascent+descent)/2
		drawTextWithShadow(dst, pctText, pctFace, pctX, pctY)
	}
	return dst
}

const upgradeFrameInterval = 200 * time.Millisecond