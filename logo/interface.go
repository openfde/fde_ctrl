package logo

import (
	"image"
	"image/color"
	"image/draw"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"fde_ctrl/conf"
	"fde_ctrl/logger"
	"os/exec"


	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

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
	candidates := []string{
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

// renderUpgradeFrame 在缓存底图上叠加静态 "Upgrading" 标题与带轻微高光动效的进度条。
// frame 每帧递增，仅驱动进度条内的柔和高光；进度来源为 deb postinst 写入的进度文件。
// 所有叠加色均为完全不透明，并用 draw.Src 写入，避免 X11 ARGB pixmap 合成出现杂色线条。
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
	face := getUpgradeFont(fontSize)
	const title = "Upgrading"
	titleY := b.Dy() - int(fontSize*2.35)
	if titleY < int(fontSize) {
		titleY = b.Dy() / 3
	}
	titleW := (&font.Drawer{Face: face}).MeasureString(title).Round()
	titleX := (b.Dx() - titleW) / 2
	drawTextWithShadow(dst, title, face, titleX, titleY)

	// 进度条：先画完整不透明外框，再画内部底色，保证上下左右四边全部闭合。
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
	barY := b.Dy() - int(fontSize*1.05)
	if barY < titleY+int(fontSize*1.15) {
		barY = b.Dy() - barH - 16
	}
	borderW := 2
	bar := image.Rect(barX, barY, barX+barW, barY+barH)
	inner := image.Rect(barX+borderW, barY+borderW, barX+barW-borderW, barY+barH-borderW)
	borderColor := color.RGBA{210, 214, 220, 255}
	trackColor := color.RGBA{42, 46, 52, 255}
	fillColor := color.RGBA{86, 166, 226, 255}
	sheenColor := color.RGBA{150, 208, 245, 255}
	draw.Draw(dst, bar, &image.Uniform{borderColor}, image.Point{}, draw.Src)
	draw.Draw(dst, inner, &image.Uniform{trackColor}, image.Point{}, draw.Src)

	innerW := inner.Dx()
	if known && percent > 0 {
		fillW := innerW * percent / 100
		fillRect := image.Rect(inner.Min.X, inner.Min.Y, inner.Min.X+fillW, inner.Max.Y)
		draw.Draw(dst, fillRect, &image.Uniform{fillColor}, image.Point{}, draw.Src)
		// 只在进度条内加一道缓慢扫过的柔和亮带，标题保持完全静止。
		sheenW := innerW / 6
		if sheenW < 16 {
			sheenW = 16
		}
		travel := fillW + sheenW
		pos := (frame * 6) % travel
		sx0 := inner.Min.X + pos - sheenW
		if sx0 < inner.Min.X {
			sx0 = inner.Min.X
		}
		sx1 := sx0 + sheenW
		if sx1 > fillRect.Max.X {
			sx1 = fillRect.Max.X
		}
		if sx1 > sx0 {
			draw.Draw(dst, image.Rect(sx0, inner.Min.Y, sx1, inner.Max.Y), &image.Uniform{sheenColor}, image.Point{}, draw.Src)
		}
	} else {
		// 尚无进度数据时，滑动一段柔和亮块提示安装正在进行。
		chunkW := innerW / 5
		phase := frame % 20
		if phase >= 10 {
			phase = 20 - phase
		}
		cx := inner.Min.X + (innerW-chunkW)*phase/10
		draw.Draw(dst, image.Rect(cx, inner.Min.Y, cx+chunkW, inner.Max.Y), &image.Uniform{fillColor}, image.Point{}, draw.Src)
	}

	if known {
		pctText := strconv.Itoa(percent) + "%"
		pctFace := getUpgradeFont(float64(barH) * 1.8)
		pctW := (&font.Drawer{Face: pctFace}).MeasureString(pctText).Round()
		pctX := barX + barW + 12
		if pctX+pctW >= b.Dx() {
			pctX = barX + barW - pctW
		}
		drawTextWithShadow(dst, pctText, pctFace, pctX, barY-int(float64(barH)*0.2))
	}
	return dst
}

const upgradeFrameInterval = 200 * time.Millisecond