package logo

import (
	"image"
	"image/color"
	"image/draw"
	"math"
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
		Src:  image.NewUniform(color.RGBA{0, 0, 0, 180}),
		Face: face,
		Dot:  fixed.P(x+2, y+2),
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

// renderUpgradeFrame 在缓存底图上叠加旋转指示器、动态 "Upgrading..." 标题与进度条。
// frame 每帧递增，由调用方以固定间隔驱动；进度来源为 deb postinst 写入的进度文件。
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
	dots := strings.Repeat(".", (frame/3)%4)
	title := "Upgrading" + dots
	titleY := b.Dy() - int(fontSize*2.35)
	if titleY < int(fontSize) {
		titleY = b.Dy() / 3
	}
	titleW := (&font.Drawer{Face: face}).MeasureString(title).Round()
	titleX := (b.Dx() - titleW) / 2

	// 标题左侧的 8 点旋转指示器
	spinnerR := int(fontSize * 0.32)
	spinnerCX := titleX - spinnerR - int(fontSize*0.7)
	spinnerCY := titleY - int(fontSize*0.35)
	if spinnerCX > spinnerR {
		r := 3
		if fontSize > 80 {
			r = 5
		}
		for k := 0; k < 8; k++ {
			angle := float64(k) * 3.141592653589793 / 4
			px := spinnerCX + int(float64(spinnerR)*math.Cos(angle))
			py := spinnerCY + int(float64(spinnerR)*math.Sin(angle))
			col := color.RGBA{120, 120, 120, 255}
			if k == frame%8 {
				col = color.RGBA{255, 255, 255, 255}
			}
			draw.Draw(dst, image.Rect(px-r, py-r, px+r, py+r), &image.Uniform{col}, image.Point{}, draw.Over)
		}
	}
	drawTextWithShadow(dst, title, face, titleX, titleY)

	// 进度条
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
	bar := image.Rect(barX, barY, barX+barW, barY+barH)
	draw.Draw(dst, bar, &image.Uniform{color.RGBA{35, 35, 35, 230}}, image.Point{}, draw.Over)
	fill := color.RGBA{77, 163, 255, 255}
	if known {
		fw := barW * percent / 100
		if fw > 0 {
			draw.Draw(dst, image.Rect(barX, barY, barX+fw, barY+barH), &image.Uniform{fill}, image.Point{}, draw.Over)
		}
	} else {
		// 尚无进度数据时显示往返滑动的不确定进度块
		chunkW := barW / 5
		phase := frame % 20
		if phase >= 10 {
			phase = 20 - phase
		}
		cx := barX + (barW-chunkW)*phase/10
		draw.Draw(dst, image.Rect(cx, barY, cx+chunkW, barY+barH), &image.Uniform{fill}, image.Point{}, draw.Over)
	}
	// 边框与百分比文字
	border := color.RGBA{200, 200, 200, 160}
	draw.Draw(dst, image.Rect(barX, barY, barX+barW, barY+1), &image.Uniform{border}, image.Point{}, draw.Over)
	draw.Draw(dst, image.Rect(barX, barY+barH-1, barX+barW, barY+barH), &image.Uniform{border}, image.Point{}, draw.Over)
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