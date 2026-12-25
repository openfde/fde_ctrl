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

var (
	upgradeProgressMu  sync.Mutex
	upgradeProgressMax int
)

// readMonotonicUpgradeProgress 读取进度并做单调保护：
// 进度文件被清空或暂时回退时，显示值也不会从 95% 跳回 0%。
// reset 仅在新一轮 -show 的首帧（frame == 0）时重置最大值。
func readMonotonicUpgradeProgress(reset bool) (int, bool) {
	upgradeProgressMu.Lock()
	defer upgradeProgressMu.Unlock()
	if reset {
		upgradeProgressMax = 0
	}
	percent, known := readUpgradeProgress()
	if percent > upgradeProgressMax {
		upgradeProgressMax = percent
	}
	return upgradeProgressMax, known || upgradeProgressMax > 0
}

var (
	logoBoundsOnce    sync.Once
	logoImageHeight   = 188
	logoContentBottom = 175
)

// detectLogoBounds 检测背景 PNG 中 logo 实际内容底边，用于避免进度盘与中央 logo 重叠。
func detectLogoBounds(img image.Image) {
	logoBoundsOnce.Do(func() {
		b := img.Bounds()
		logoImageHeight = b.Dy()
		bottom := b.Dy()
		found := false
		for y := b.Max.Y - 1; y >= b.Min.Y && !found; y-- {
			for x := b.Min.X; x < b.Max.X; x++ {
				r, g, bl, a := img.At(x, y).RGBA()
				if a < 0x0a00 {
					continue
				}
				dr, dg, db := int(r>>8)-61, int(g>>8)-60, int(bl>>8)-54
				if dr < 0 {
					dr = -dr
				}
				if dg < 0 {
					dg = -dg
				}
				if db < 0 {
					db = -db
				}
				if dr+dg+db > 30 {
					bottom = y - b.Min.Y + 1
					found = true
					break
				}
			}
		}
		logoContentBottom = bottom
	})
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
	detectLogoBounds(img)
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

// drawThinnedText 将文字绘到临时灰度掩码后做轻度腐蚀收细笔画，
// thinWeight 越大收细越明显；再以不透明方式合成到 dst，最终帧 alpha 恒为 255。
func drawThinnedText(dst *image.RGBA, text string, face font.Face, x, y int, thinWeight float64, col color.RGBA) {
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
			thin.SetAlpha(px, py, color.Alpha{A: uint8(float64(c)*(1-thinWeight) + float64(mn)*thinWeight)})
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
	composite(0, 0, col)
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

// drawCapsuleLine 绘制带圆头与抗锯齿的短线段，用于环形刻度。
func drawCapsuleLine(dst *image.RGBA, x1, y1, x2, y2, halfW float64, c color.RGBA, alpha float64) {
	b := dst.Bounds()
	minX := int(math.Floor(math.Min(x1, x2) - halfW - 1))
	maxX := int(math.Ceil(math.Max(x1, x2) + halfW + 1))
	minY := int(math.Floor(math.Min(y1, y2) - halfW - 1))
	maxY := int(math.Ceil(math.Max(y1, y2) + halfW + 1))
	if minX < b.Min.X {
		minX = b.Min.X
	}
	if maxX > b.Max.X {
		maxX = b.Max.X
	}
	if minY < b.Min.Y {
		minY = b.Min.Y
	}
	if maxY > b.Max.Y {
		maxY = b.Max.Y
	}
	dx, dy := x2-x1, y2-y1
	l2 := dx*dx + dy*dy
	for y := minY; y < maxY; y++ {
		for x := minX; x < maxX; x++ {
			px, py := float64(x)+0.5, float64(y)+0.5
			t := 0.0
			if l2 > 0 {
				t = ((px-x1)*dx + (py-y1)*dy) / l2
				if t < 0 {
					t = 0
				} else if t > 1 {
					t = 1
				}
			}
			d := math.Hypot(px-(x1+t*dx), py-(y1+t*dy))
			cov := halfW + 0.5 - d
			if cov <= 0 {
				continue
			}
			if cov > 1 {
				cov = 1
			}
			blendOpaquePixel(dst.Pix, dst.PixOffset(x, y), c, alpha*cov)
		}
	}
}

const upgradeTickCount = 60

// renderUpgradeFrame 在缓存底图上叠加环形刻度进度盘，不再显示 "Upgrading" 文字。
// 刻度从正上方顺时针填充，中心显示大号百分比；已完成刻度上有一道往返亮波，
// 未拿到进度数据时由一圈巡回亮块提示安装仍在进行。
// 所有混合都在不透明底图上完成，最终帧每个像素 alpha 恒为 255，避免 X11 ARGB 混色杂线。
func renderUpgradeFrame(base *image.RGBA, frame int) *image.RGBA {
	b := base.Bounds()
	dst := image.NewRGBA(b)
	draw.Draw(dst, b, base, b.Min, draw.Src)
	if os.Getenv(ENV_OPENFDE_UPGRADING) != "1" {
		return dst
	}

	percent, known := readMonotonicUpgradeProgress(frame == 0)
	cx := float64(b.Dx()) / 2
	// 背景 logo 按原始像素居中绘制，这里按实际像素边界预留安全间距，
	// 保证小分辨率/高密度下进度盘也不会与中央 logo 重叠。
	logoBottom := (float64(b.Dy())-float64(logoImageHeight))/2 + float64(logoContentBottom)
	gap := math.Max(20, float64(b.Dy())*0.04)
	topLimit := logoBottom + gap
	bottomLimit := float64(b.Dy()) - gap
	outerMax := (bottomLimit - topLimit) / 2
	radius := math.Min(float64(b.Dy())*0.105, float64(b.Dx())*0.154)
	if outerMax > 0 && radius > outerMax/1.12 {
		radius = outerMax / 1.12
	}
	if radius < 12 {
		radius = 12
	}
	cy := (topLimit + bottomLimit) / 2
	tickLen := radius * 0.12
	if tickLen < 3 {
		tickLen = 3
	}
	halfW := radius * 0.014
	if halfW < 1.2 {
		halfW = 1.2
	}

	// 取 OpenFDE 主 logo 的橙红渐变（主色 #B63A1E，高光 #D45929），
	// 刻度与数字略提亮以保证在深色背景上的可读性。
	dialColor := color.RGBA{212, 89, 41, 255}
	pulseColor := color.RGBA{240, 138, 86, 255}
	remainColor := color.RGBA{232, 228, 220, 255}
	pctColor := color.RGBA{224, 107, 58, 255}

	completed := upgradeTickCount * percent / 100
	phase := frame % 24
	if phase > 12 {
		phase = 24 - phase
	}
	for i := 0; i < upgradeTickCount; i++ {
		angle := -math.Pi/2 + 2*math.Pi*float64(i)/upgradeTickCount
		length := tickLen
		if i == 0 || (known && i == completed-1 && completed > 0) {
			length = tickLen * 1.45
		}
		x1 := cx + radius*math.Cos(angle)
		y1 := cy + radius*math.Sin(angle)
		x2 := cx + (radius+length)*math.Cos(angle)
		y2 := cy + (radius+length)*math.Sin(angle)

		c := remainColor
		alpha := 0.42
		if i < completed {
			c = dialColor
			alpha = 0.95
			// 已完成刻度上的往返亮波：进度停滞时仍能看出安装在进行
			wavePos := float64(completed-1) * float64(phase) / 12
			d := float64(i) - wavePos
			pulse := math.Exp(-d*d/4) * 0.8
			if pulse > 0.02 {
				c = mixRGBA(c, pulseColor, math.Min(1, pulse))
			}
		} else if !known {
			// 尚无进度数据时，一段亮刻度顺时针巡回
			head := (frame * 2) % upgradeTickCount
			delta := float64(i - head)
			if delta < 0 {
				delta += upgradeTickCount
			}
			if delta < 6 {
				w := 1 - delta/6
				c = mixRGBA(remainColor, dialColor, w)
				alpha = 0.42 + 0.5*w
			}
		}
		drawCapsuleLine(dst, x1, y1, x2, y2, halfW, c, alpha)
	}

	// 未拿到进度文件时也始终显示数字，初始为 0%
	pctFace := getUpgradeFont(radius * 0.5)
	pctText := strconv.Itoa(percent) + "%"
	pctW := (&font.Drawer{Face: pctFace}).MeasureString(pctText).Round()
	pctX := int(cx) - pctW/2
	// font.Drawer 的 Dot.Y 是基线，字形上下范围为 [baseline-ascent, baseline+descent]，
	// 故基线 = 视觉中心 + (ascent - descent)/2。
	m := pctFace.Metrics()
	ascent := int(float64(m.Ascent) / 64)
	descent := int(float64(m.Descent) / 64)
	if descent < 0 {
		descent = -descent
	}
	pctY := int(cy) + (ascent-descent)/2
	drawThinnedText(dst, pctText, pctFace, pctX, pctY, 0.85, pctColor)
	return dst
}

const upgradeFrameInterval = 200 * time.Millisecond