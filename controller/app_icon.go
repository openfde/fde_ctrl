package controller

import (
	"context"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-ini/ini"
)

type iconDirectory struct {
	path      string
	subdir    string
	size      int
	scale     float64
	dirType   string
	minSize   int
	maxSize   int
	threshold int
	themeRank int
	dirOrder  int
}

type iconCandidate struct {
	path      string
	ext       string
	exact     bool
	distance  int64
	vector    bool
	extOrder  int
	themeRank int
	dirOrder  int
}

type iconResolver struct {
	logicalSize int
	scale       float64
	targetPx    int
	dirs        []iconDirectory
	pixmapDirs  []string
}

var sizeDirPattern = regexp.MustCompile(`^(\d+)(?:x(\d+))?(?:@(\d+)x)?$`)

func newIconResolver(pixmapDirs []string) *iconResolver {
	logicalSize := envPositiveInt("FDE_ICON_SIZE", 64)
	scale := detectIconScale()
	return &iconResolver{
		logicalSize: logicalSize,
		scale:       scale,
		targetPx:    int(math.Round(float64(logicalSize) * scale)),
		dirs:        buildIconDirectories(),
		pixmapDirs:  dedupeStrings(pixmapDirs),
	}
}

func (r *iconResolver) find(iconName string) (string, string, bool) {
	iconName = strings.TrimSpace(iconName)
	if iconName == "" {
		return "", "", false
	}
	if filepath.IsAbs(iconName) {
		if isRegularFile(iconName) {
			return iconName, strings.ToLower(filepath.Ext(iconName)), true
		}
		return "", "", false
	}

	exts := iconExtensions(iconName)
	base := trimIconExtension(iconName)
	candidates := make([]iconCandidate, 0, len(r.dirs)*len(exts)+len(r.pixmapDirs)*len(exts))

	if strings.Contains(base, "/") {
		candidates = append(candidates, r.pixmapCandidates(base, exts)...)
	} else {
		for _, dir := range r.dirs {
			exact := dir.matches(r.logicalSize, r.scale)
			distance := dir.distance(r.logicalSize, r.targetPx)
			for extOrder, ext := range exts {
				path := filepath.Join(dir.path, base+ext)
				if !isRegularFile(path) {
					continue
				}
				candidates = append(candidates, iconCandidate{
					path:      path,
					ext:       strings.ToLower(ext),
					exact:     exact,
					distance:  distance,
					vector:    isVectorIcon(ext),
					extOrder:  extOrder,
					themeRank: dir.themeRank,
					dirOrder:  dir.dirOrder,
				})
			}
		}
		candidates = append(candidates, r.pixmapCandidates(base, exts)...)
	}

	if len(candidates) == 0 {
		return "", "", false
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.exact != b.exact {
			return a.exact
		}
		if a.distance != b.distance {
			return a.distance < b.distance
		}
		if a.vector != b.vector {
			return a.vector
		}
		if a.extOrder != b.extOrder {
			return a.extOrder < b.extOrder
		}
		if a.themeRank != b.themeRank {
			return a.themeRank < b.themeRank
		}
		if a.dirOrder != b.dirOrder {
			return a.dirOrder < b.dirOrder
		}
		return a.path < b.path
	})
	return candidates[0].path, candidates[0].ext, true
}

func (r *iconResolver) pixmapCandidates(base string, exts []string) []iconCandidate {
	candidates := make([]iconCandidate, 0, len(r.pixmapDirs)*len(exts))
	for _, dir := range r.pixmapDirs {
		for extOrder, ext := range exts {
			path := filepath.Join(dir, base+ext)
			if !isRegularFile(path) {
				continue
			}
			candidates = append(candidates, iconCandidate{
				path:      path,
				ext:       strings.ToLower(ext),
				exact:     false,
				distance:  int64(1) << 62,
				vector:    isVectorIcon(ext),
				extOrder:  extOrder,
				themeRank: math.MaxInt32,
				dirOrder:  extOrder,
			})
		}
	}
	return candidates
}

func (d iconDirectory) matches(logicalSize int, scale float64) bool {
	if math.Abs(d.scale-scale) > 0.001 {
		return false
	}
	switch d.dirType {
	case "fixed":
		return d.size == logicalSize
	case "scalable":
		return logicalSize >= d.minSize && logicalSize <= d.maxSize
	case "threshold":
		return logicalSize >= d.size-d.threshold && logicalSize <= d.size+d.threshold
	default:
		return false
	}
}

func (d iconDirectory) distance(logicalSize int, targetPx int) int64 {
	low, high := float64(d.minSize)*d.scale, float64(d.maxSize)*d.scale
	if d.dirType == "threshold" {
		low = float64(d.size-d.threshold) * d.scale
		high = float64(d.size+d.threshold) * d.scale
	}
	if d.dirType == "fixed" {
		return int64(math.Abs(float64(d.size)*d.scale - float64(targetPx)))
	}
	px := float64(targetPx)
	switch {
	case px < low:
		return int64(math.Round(low - px))
	case px > high:
		return int64(math.Round(px - high))
	default:
		return 0
	}
}

func buildIconDirectories() []iconDirectory {
	roots := iconThemeRoots()
	themePaths, themeNames := collectThemePaths(roots)
	themeOrder := buildThemeOrder(themeNames, themePaths)
	rankOf := make(map[string]int, len(themeOrder))
	for index, name := range themeOrder {
		rankOf[name] = index
	}

	dirs := make([]iconDirectory, 0, len(themeNames)*16)
	for index, name := range themeNames {
		themeRank, ok := rankOf[name]
		if !ok {
			themeRank = len(themeOrder) + index
		}
		themePath := themePaths[name]
		themeDirs := directoriesFromIndex(themePath, themeRank)
		if len(themeDirs) == 0 {
			themeDirs = directoriesByWalking(themePath, themeRank)
		}
		dirs = append(dirs, themeDirs...)
	}
	return dedupeIconDirectories(dirs)
}

func collectThemePaths(roots []string) (map[string]string, []string) {
	paths := make(map[string]string)
	names := make([]string, 0, len(roots)*16)
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			name := entry.Name()
			if _, exists := paths[name]; exists {
				continue
			}
			paths[name] = filepath.Join(root, name)
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return paths, names
}

func buildThemeOrder(names []string, paths map[string]string) []string {
	order := make([]string, 0, len(names))
	seen := make(map[string]bool, len(names))
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			return
		}
		if _, exists := paths[name]; !exists {
			return
		}
		seen[name] = true
		order = append(order, name)
	}

	var walk func(string)
	walk = func(name string) {
		if _, exists := paths[name]; !exists {
			return
		}
		if !seen[name] {
			add(name)
		}
		for _, parent := range themeInherits(paths[name]) {
			walk(parent)
		}
	}
	walk(detectDesktopTheme())
	if !seen["hicolor"] {
		add("hicolor")
	}
	for _, name := range names {
		if !seen[name] {
			add(name)
		}
	}
	return order
}

func directoriesFromIndex(themePath string, themeRank int) []iconDirectory {
	cfg, err := ini.Load(filepath.Join(themePath, "index.theme"))
	if err != nil {
		return nil
	}
	themeSection, err := cfg.GetSection("Icon Theme")
	if err != nil {
		return nil
	}
	subdirs := themeSection.Key("Directories").Strings(",")
	subdirs = append(subdirs, themeSection.Key("ScaledDirectories").Strings(",")...)

	dirs := make([]iconDirectory, 0, len(subdirs))
	for order, raw := range subdirs {
		subdir := strings.TrimSpace(raw)
		if subdir == "" {
			continue
		}
		meta := inferIconDirectory(subdir)
		if meta == nil {
			continue
		}
		if section, err := cfg.GetSection(subdir); err == nil {
			applyIconDirectorySection(meta, section)
		}
		meta.path = filepath.Join(themePath, filepath.FromSlash(subdir))
		meta.subdir = subdir
		meta.themeRank = themeRank
		meta.dirOrder = order
		dirs = append(dirs, *meta)
	}
	return dirs
}

func directoriesByWalking(themePath string, themeRank int) []iconDirectory {
	dirs := make([]iconDirectory, 0)
	order := 0
	filepath.WalkDir(themePath, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(themePath, path)
		if err != nil || rel == "." {
			return nil
		}
		if strings.Count(rel, string(os.PathSeparator)) > 2 {
			return filepath.SkipDir
		}
		meta := inferIconDirectory(filepath.ToSlash(rel))
		if meta == nil {
			return nil
		}
		meta.path = path
		meta.subdir = rel
		meta.themeRank = themeRank
		meta.dirOrder = order
		order++
		dirs = append(dirs, *meta)
		return nil
	})
	return dirs
}

func applyIconDirectorySection(meta *iconDirectory, section *ini.Section) {
	if value := section.Key("Size").MustInt(0); value > 0 {
		meta.size = value
	}
	if value := strings.ToLower(strings.TrimSpace(section.Key("Type").String())); value != "" {
		meta.dirType = value
	}
	if value, err := section.Key("Scale").Float64(); err == nil && value > 0 {
		meta.scale = value
	}
	if value := section.Key("MinSize").MustInt(0); value > 0 {
		meta.minSize = value
	}
	if value := section.Key("MaxSize").MustInt(0); value > 0 {
		meta.maxSize = value
	}
	if value := section.Key("Threshold").MustInt(0); value > 0 {
		meta.threshold = value
	}
	if value := section.Key("ScalableThreshold").MustInt(0); value > 0 && meta.dirType == "scalable" {
		meta.threshold = value
	}
	if meta.minSize == 0 {
		meta.minSize = meta.size
	}
	if meta.maxSize == 0 {
		meta.maxSize = meta.size
	}
}

func inferIconDirectory(subdir string) *iconDirectory {
	meta := &iconDirectory{scale: 1, dirType: "fixed", threshold: 2}
	found := false
	for _, part := range strings.Split(filepath.ToSlash(strings.Trim(subdir, "/")), "/") {
		if part == "scalable" {
			meta.dirType = "scalable"
			meta.size = 64
			meta.minSize = 1
			meta.maxSize = 4096
			found = true
			continue
		}
		matches := sizeDirPattern.FindStringSubmatch(part)
		if matches == nil {
			continue
		}
		size, err := strconv.Atoi(matches[1])
		if err != nil || size <= 0 {
			continue
		}
		meta.size = size
		meta.minSize = size
		meta.maxSize = size
		meta.dirType = "fixed"
		if matches[3] != "" {
			if scale, err := strconv.Atoi(matches[3]); err == nil && scale > 0 {
				meta.scale = float64(scale)
			}
		}
		found = true
	}
	if !found {
		return nil
	}
	return meta
}

func iconThemeRoots() []string {
	var roots []string
	if value := strings.TrimSpace(os.Getenv("FDE_ICON_ROOTS")); value != "" {
		roots = append(roots, filepath.SplitList(value)...)
	} else {
		if home, err := os.UserHomeDir(); err == nil {
			roots = append(roots, filepath.Join(home, ".icons"))
		}
		for _, dataDir := range filepath.SplitList(os.Getenv("XDG_DATA_DIRS")) {
			if dataDir != "" {
				roots = append(roots, filepath.Join(dataDir, "icons"))
			}
		}
		roots = append(roots, "/usr/local/share/icons", "/usr/share/icons")
	}
	return existingDirs(dedupeStrings(roots))
}

func dedupeIconDirectories(dirs []iconDirectory) []iconDirectory {
	seen := make(map[string]bool, len(dirs))
	result := make([]iconDirectory, 0, len(dirs))
	for _, dir := range dirs {
		if seen[dir.path] {
			continue
		}
		seen[dir.path] = true
		result = append(result, dir)
	}
	return result
}

func dedupeStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	return result
}

func existingDirs(values []string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		if info, err := os.Stat(value); err == nil && info.IsDir() {
			result = append(result, value)
		}
	}
	return result
}

func envPositiveInt(key string, fallback int) int {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		if parsed, err := strconv.Atoi(value); err == nil && parsed > 0 {
			return parsed
		}
	}
	return fallback
}

func detectIconScale() float64 {
	if value := envFloat("FDE_ICON_SCALE"); value > 0 {
		return value
	}

	scale := 1.0
	update := func(value float64) {
		if value > scale {
			scale = value
		}
	}
	for _, key := range []string{"QT_SCALE_FACTOR", "GDK_SCALE"} {
		if value := envFloat(key); value > 1 {
			update(value)
		}
	}
	if dpi := x11DPI(); dpi > 96 {
		update(dpi / 96)
	}
	gsettings := [][2]string{
		{"org.gnome.desktop.interface", "scaling-factor"},
		{"org.mate.interface", "window-scaling-factor"},
	}
	for _, setting := range gsettings {
		if output, ok := runWithTimeout(500*time.Millisecond, "gsettings", "get", setting[0], setting[1]); ok {
			if value := parseFloatToken(output); value > 1 {
				update(value)
			}
		}
	}
	if value := kdeScaleFactor(); value > 1 {
		update(value)
	}
	return scale
}

func envFloat(key string) float64 {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return 0
	}
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil || parsed <= 0 {
		return 0
	}
	return parsed
}

func x11DPI() float64 {
	if os.Getenv("DISPLAY") == "" {
		return 0
	}
	output, ok := runWithTimeout(800*time.Millisecond, "xrdb", "-query")
	if !ok {
		return 0
	}
	for _, line := range strings.Split(output, "\n") {
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 || !strings.EqualFold(strings.TrimSpace(parts[0]), "Xft.dpi") {
			continue
		}
		value, err := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
		if err == nil && value > 0 {
			return value
		}
	}
	return 0
}

func parseFloatToken(output string) float64 {
	fields := strings.Fields(output)
	for i := len(fields) - 1; i >= 0; i-- {
		token := strings.ReplaceAll(strings.Trim(fields[i], "()"), ",", ".")
		if value, err := strconv.ParseFloat(token, 64); err == nil && value > 0 {
			return value
		}
	}
	return 0
}

func kdeScaleFactor() float64 {
	home, err := os.UserHomeDir()
	if err != nil {
		return 0
	}
	cfg, err := ini.Load(filepath.Join(home, ".config", "kdeglobals"))
	if err != nil {
		return 0
	}
	section, err := cfg.GetSection("KScreen")
	if err != nil {
		return 0
	}
	value := section.Key("ScaleFactor").String()
	value, err = strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(value), ",", "."), 64)
	if err != nil || value <= 0 {
		return 0
	}
	return value
}

func runWithTimeout(timeout time.Duration, name string, args ...string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	output, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		return "", false
	}
	return string(output), true
}

func iconExtensions(iconName string) []string {
	if ext := filepath.Ext(iconName); ext != "" {
		return []string{ext}
	}
	return []string{".png", ".svg", ".xpm", ".jpg", ".jpeg", ".svgz"}
}

func trimIconExtension(iconName string) string {
	if ext := filepath.Ext(iconName); ext != "" {
		return strings.TrimSuffix(iconName, ext)
	}
	return iconName
}

func isVectorIcon(ext string) bool {
	switch strings.ToLower(ext) {
	case ".svg", ".svgz":
		return true
	default:
		return false
	}
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
