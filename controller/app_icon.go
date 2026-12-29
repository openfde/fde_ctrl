package controller

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-ini/ini"
)

const (
	iconThemeRoot     = "/usr/share/icons"
	defaultIconName   = "application-x-desktop"
	preferredIconSize = 64
)

// iconExtensions is probed in this order for every candidate directory.
// SVG comes first, matching ukui-menu's fallback behaviour.
var iconExtensions = []string{"svg", "svgz", "png", "xpm", "jpg", "jpeg"}

// fallbackThemes keeps the distro-specific themes that were in the original
// defaultIconThemes list (UOS/Ubuntu/etc.) so icons that only exist there are
// still found. They are tried after the detected theme and its Inherits chain.
var fallbackThemes = []string{
	"ukui-icon-theme-default",
	"bloom",
	"hicolor",
	"gnome",
	"bloom-dark",
	"Papirus",
	"Adwaita",
	"Yaru",
	"Humanity",
}

// fallbackIconSubdirs mirrors the fixed fallback order used by ukui-menu after
// XdgIcon::fromTheme fails, applied under every icon root.
var fallbackIconSubdirs = []string{
	"hicolor/scalable/apps",
	"hicolor/128x128/apps",
	"hicolor/96x96/apps",
	"hicolor/64x64/apps",
	"hicolor/48x48/apps",
	"hicolor/32x32/apps",
	"hicolor/scalable/mimetypes",
	"hicolor/64x64/mimetypes",
	"hicolor/48x48/mimetypes",
	"hicolor/32x32/mimetypes",
	"hicolor/16x16/mimetypes",
}

type themeDirectory struct {
	name    string
	size    int
	scale   int
	kind    string
	minSize int
	maxSize int
	order   int
}

type iconTheme struct {
	name        string
	dirs        []string
	directories []themeDirectory
	inherits    []string
}

// iconResolver implements UKUI-style two-layer icon lookup:
//  1. precise theme lookup via index.theme (current theme -> Inherits -> hicolor)
//  2. fixed UKUI fallback paths
//  3. final fallback to application-x-desktop
//
// Parsed themes, a filename index of all icon roots and resolved icon names
// are cached so each icon name is resolved at most once per scan and theme
// directory probing is avoided on the hot path.
type iconResolver struct {
	mu             sync.Mutex
	roots          []string
	fallbackDirs   []string
	themes         map[string]*iconTheme
	chain          []string
	resolved       map[string]string
	walkIndex      map[string][]string
	walkIndexBuilt bool
}

var (
	iconResolverOnce   sync.Once
	sharedIconResolver *iconResolver
)

func getIconResolver() *iconResolver {
	iconResolverOnce.Do(func() {
		sharedIconResolver = newIconResolver()
	})
	return sharedIconResolver
}

func newIconResolver() *iconResolver {
	roots := iconSearchRoots()
	r := &iconResolver{
		roots:        roots,
		fallbackDirs: buildFallbackDirs(roots),
		themes:       make(map[string]*iconTheme),
		resolved:     make(map[string]string),
	}
	r.chain = r.buildThemeChain()
	r.buildWalkIndex()
	return r
}

// iconSearchRoots returns installed icon roots in XDG lookup order. User roots
// come first so user-installed icons override system icons.
func iconSearchRoots() []string {
	roots := make([]string, 0, 8)
	seen := make(map[string]bool, 8)
	add := func(path string) {
		if path == "" {
			return
		}
		path = filepath.Clean(path)
		if seen[path] {
			return
		}
		seen[path] = true
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			roots = append(roots, path)
		}
	}

	home, _ := os.UserHomeDir()
	if dataHome := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); dataHome != "" {
		add(filepath.Join(dataHome, "icons"))
	} else if home != "" {
		add(filepath.Join(home, ".local", "share", "icons"))
	}
	if home != "" {
		add(filepath.Join(home, ".icons"))
	}

	dataDirs := os.Getenv("XDG_DATA_DIRS")
	if strings.TrimSpace(dataDirs) == "" {
		dataDirs = "/usr/local/share:/usr/share"
	}
	for _, dir := range filepath.SplitList(dataDirs) {
		if dir != "" {
			add(filepath.Join(dir, "icons"))
		}
	}
	add("/usr/local/share/icons")
	add(iconThemeRoot)
	return roots
}

func buildFallbackDirs(roots []string) []string {
	dirs := make([]string, 0, len(roots)*len(fallbackIconSubdirs)+3)
	seen := make(map[string]bool)
	add := func(path string) {
		path = filepath.Clean(path)
		if path == "" || seen[path] {
			return
		}
		seen[path] = true
		dirs = append(dirs, path)
	}
	for _, root := range roots {
		for _, sub := range fallbackIconSubdirs {
			add(filepath.Join(root, sub))
		}
	}
	add(iconPixmapPath)
	add(iconKylinCenterPath)
	for _, root := range roots {
		add(root)
	}
	return dirs
}

// resolveForApp resolves an icon name, then falls back to the desktop-file icon.
func (r *iconResolver) resolveForApp(name string) string {
	if path := r.resolve(name); path != "" {
		return path
	}
	return r.resolve(defaultIconName)
}

// resolve returns the path of the icon matching name, or "" when not found.
func (r *iconResolver) resolve(name string) string {
	name = filepath.Base(strings.TrimSpace(name))
	if name == "" || name == "." || name == "/" {
		return ""
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if cached, ok := r.resolved[name]; ok {
		return cached
	}

	var path string
	if r.walkIndexBuilt {
		// Once the full filename index exists, use it for lookups instead of
		// probing every theme directory with stat.
		path = r.lookupIndexExact(name)
		if path == "" {
			path = r.lookupExactWithExtensionFallback(name)
			if path != "" {
				r.addWalkIndexPath(name, path)
			}
		}
		if path == "" {
			path = r.lookupByName(name)
		}
	} else {
		path = r.lookupExactWithExtensionFallback(name)
		if path == "" {
			// Last resort: icons installed under non-standard paths (e.g.
			// hicolor/64/64/aps/) that index.theme and the UKUI fallback list
			// do not declare. Built once on demand, then cached by name.
			path = r.lookupByName(name)
		}
	}
	// Cache misses too, so repeated scans do not re-probe every theme and
	// fallback directory for the same missing icon. Cache is cleared when a
	// rescan is requested.
	r.resolved[name] = path
	return path
}

func (r *iconResolver) lookupExact(name string) string {
	path := r.lookupTheme(name)
	if path == "" {
		path = r.lookupFallback(name)
	}
	return path
}

// invalidateLookups clears caches that can go stale when icons are installed
// or removed. Theme metadata stays cached because themes rarely change while
// the session is running.
func (r *iconResolver) invalidateLookups() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.resolved = make(map[string]string)
	// Keep walkIndex across rescans: it is independent of lookup caches and
	// rebuilding it is the most expensive part of a cold start. Newly
	// installed icons are still found via lookupExact() below and added to
	// the index, while deleted candidates are skipped by bestWalkCandidate().
}

func (r *iconResolver) lookupExactWithExtensionFallback(name string) string {
	path := r.lookupExact(name)
	if path != "" {
		return path
	}
	// A few desktop files keep the extension inside Icon=. Only strip real
	// icon extensions; icon names such as "org.gnome.Calculator" contain dots
	// that are part of the name.
	if ext := filepath.Ext(name); isIconExtension(ext) {
		base := strings.TrimSuffix(name, ext)
		if base != "" && base != name {
			path = r.lookupExact(base)
			if path != "" {
				r.resolved[base] = path
			}
		}
	}
	return path
}

func (r *iconResolver) lookupIndexExact(name string) string {
	base := strings.ToLower(name)
	if ext := filepath.Ext(base); isIconExtension(ext) {
		base = strings.TrimSuffix(base, ext)
	}
	if base == "" {
		return ""
	}
	if paths := r.walkIndex[base]; len(paths) > 0 {
		return r.bestWalkCandidate(paths)
	}
	return ""
}

func (r *iconResolver) addWalkIndexPath(name, path string) {
	if !r.walkIndexBuilt {
		return
	}
	base := strings.ToLower(name)
	if ext := filepath.Ext(base); isIconExtension(ext) {
		base = strings.TrimSuffix(base, ext)
	}
	if base == "" {
		return
	}
	for _, existing := range r.walkIndex[base] {
		if existing == path {
			return
		}
	}
	r.walkIndex[base] = append(r.walkIndex[base], path)
}

// lookupByName builds a filename->paths index of the icon roots the first time
// an icon cannot be found by exact paths, then reuses it for all later misses.
// Candidate paths for the same name are scored so the best theme/size wins
// instead of whichever file happens to be walked first.
func (r *iconResolver) lookupByName(name string) string {
	if !r.walkIndexBuilt {
		r.buildWalkIndex()
	}
	base := strings.ToLower(name)
	if ext := filepath.Ext(base); isIconExtension(ext) {
		base = strings.TrimSuffix(base, ext)
	}
	if base == "" {
		return ""
	}
	if paths := r.walkIndex[base]; len(paths) > 0 {
		return r.bestWalkCandidate(paths)
	}

	// The old reader matched with strings.Contains(path, Icon=), so an Icon=
	// value that is only a substring of the file name (e.g. "qaxbrowser"
	// matching "qaxbrowser-safe.png") used to resolve. Reproduce that here,
	// preferring the closest key.
	bestKey := ""
	for key := range r.walkIndex {
		if strings.Contains(key, base) && (bestKey == "" || len(key) < len(bestKey) || (len(key) == len(bestKey) && key < bestKey)) {
			bestKey = key
		}
	}
	if bestKey == "" {
		for key := range r.walkIndex {
			if strings.Contains(base, key) && (bestKey == "" || len(key) > len(bestKey) || (len(key) == len(bestKey) && key < bestKey)) {
				bestKey = key
			}
		}
	}
	if bestKey == "" {
		return ""
	}
	return r.bestWalkCandidate(r.walkIndex[bestKey])
}

func (r *iconResolver) buildWalkIndex() {
	r.walkIndexBuilt = true
	r.walkIndex = make(map[string][]string)
	seenDirs := make(map[string]bool)
	roots := make([]string, 0, len(r.roots)+2)
	roots = append(roots, r.roots...)
	roots = append(roots, iconPixmapPath, iconKylinCenterPath)

	var walkDir func(dir, realDir string)
	walkDir = func(dir, realDir string) {
		if realDir == "" || seenDirs[realDir] {
			return
		}
		seenDirs[realDir] = true
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, entry := range entries {
			name := entry.Name()
			fullPath := dir + string(filepath.Separator) + name
			fileType := entry.Type()
			ext := filepath.Ext(name)
			isIconName := isIconExtension(ext)
			if fileType&os.ModeSymlink != 0 {
				// Most symlinks in icon themes are icon aliases. Only stat
				// symlinks that are not icon files to discover directory
				// symlinks (e.g. Humanity/apps@2 -> apps).
				if !isIconName {
					info, err := os.Stat(fullPath)
					if err != nil {
						continue
					}
					if info.IsDir() {
						realChild, err := filepath.EvalSymlinks(fullPath)
						if err != nil {
							realChild = fullPath
						}
						walkDir(fullPath, realChild)
					}
					continue
				}
			} else if entry.IsDir() {
				walkDir(fullPath, filepath.Join(realDir, name))
				continue
			} else if fileType != 0 && !fileType.IsRegular() {
				continue
			}
			if !isIconName {
				continue
			}
			key := strings.ToLower(strings.TrimSuffix(name, ext))
			if key == "" {
				continue
			}
			r.walkIndex[key] = append(r.walkIndex[key], fullPath)
		}
	}

	for _, root := range roots {
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			continue
		}
		realRoot, err := filepath.EvalSymlinks(root)
		if err != nil || realRoot == "" {
			realRoot = filepath.Clean(root)
		}
		walkDir(root, realRoot)
	}
}

func (r *iconResolver) bestWalkCandidate(paths []string) string {
	best := ""
	bestScore := 0
	for _, path := range paths {
		if !isRegularFile(path) {
			continue
		}
		score := r.iconPathScore(path)
		if best == "" || score < bestScore || (score == bestScore && path < best) {
			best = path
			bestScore = score
		}
	}
	return best
}

func (r *iconResolver) iconPathScore(path string) int {
	rel := path
	rootRank := len(r.roots) + 10
	for index, root := range r.roots {
		if candidateRel, err := filepath.Rel(root, path); err == nil && candidateRel != "." && candidateRel != ".." && !strings.HasPrefix(candidateRel, ".."+string(filepath.Separator)) {
			rel = candidateRel
			rootRank = index
			break
		}
	}

	parts := strings.Split(filepath.ToSlash(rel), "/")
	themeRank := len(r.chain) + 10
	if len(parts) >= 2 {
		themeName := parts[0]
		chainRank := -1
		for index, candidateTheme := range r.chain {
			if candidateTheme == themeName {
				chainRank = index
				break
			}
		}
		if chainRank >= 0 {
			themeRank = chainRank
			dirName := strings.Join(parts[1:len(parts)-1], "/")
			dirRank := 9000
			if theme := r.theme(themeName); theme != nil {
				for index, dir := range theme.directories {
					if dir.name == dirName {
						dirRank = index
						break
					}
				}
			}
			extRank := iconExtensionRank(filepath.Ext(path))
			if extRank < 0 {
				extRank = len(iconExtensions)
			}
			return themeRank*10000000 + dirRank*1000 + rootRank*100 + extRank
		}
	}

	// Non-chain themes and pixmap/kylin fallback paths use a generic heuristic
	// based on directory name, size and extension.
	score := themeRank*10000000 + rootRank*100000
	dirParts := parts
	if len(dirParts) > 0 {
		dirParts = dirParts[:len(dirParts)-1]
	}
	sizeFound := false
	hasApps := false
	for _, segment := range dirParts {
		lower := strings.ToLower(segment)
		if strings.Contains(lower, "symbolic") {
			score += 200000
		}
		if lower == "apps" || lower == "applications" {
			hasApps = true
		}
		if size, scale, ok := parseDirectorySize(segment); ok {
			diff := size - preferredIconSize
			if diff < 0 {
				diff = -diff
			}
			score += diff + 1
			if scale > 1 {
				score += (scale - 1) * 1000
			}
			sizeFound = true
		} else if lower == "scalable" {
			sizeFound = true
		}
	}
	if !sizeFound {
		score += 5000
	}
	if hasApps {
		score -= 100
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
	for index, candidateExt := range iconExtensions {
		if candidateExt == ext {
			score += index * 2
			break
		}
	}
	return score
}

func iconExtensionRank(ext string) int {
	ext = strings.ToLower(strings.TrimPrefix(ext, "."))
	for index, candidate := range iconExtensions {
		if candidate == ext {
			return index
		}
	}
	return -1
}

func isIconExtension(ext string) bool {
	switch strings.ToLower(ext) {
	case ".svg", ".svgz", ".png", ".xpm", ".jpg", ".jpeg":
		return true
	}
	return false
}

func (r *iconResolver) lookupTheme(name string) string {
	for _, themeName := range r.chain {
		theme := r.theme(themeName)
		if theme == nil {
			continue
		}
		for _, dir := range theme.directories {
			for _, baseDir := range theme.dirs {
				for _, ext := range iconExtensions {
					candidate := filepath.Join(baseDir, dir.name, name+"."+ext)
					if isRegularFile(candidate) {
						return candidate
					}
				}
			}
		}
	}
	return ""
}

func (r *iconResolver) lookupFallback(name string) string {
	for _, dir := range r.fallbackDirs {
		for _, ext := range iconExtensions {
			candidate := filepath.Join(dir, name+"."+ext)
			if isRegularFile(candidate) {
				return candidate
			}
		}
	}
	return ""
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func (r *iconResolver) theme(name string) *iconTheme {
	if cached, ok := r.themes[name]; ok {
		return cached
	}
	theme := loadIconTheme(name, r.roots)
	r.themes[name] = theme
	return theme
}

func (r *iconResolver) buildThemeChain() []string {
	chain := make([]string, 0, 16)
	visited := make(map[string]bool, 16)

	appendThemes := func(start []string) {
		queue := append([]string{}, start...)
		for len(queue) > 0 && len(chain) < 24 {
			name := cleanThemeValue(queue[0])
			queue = queue[1:]
			if name == "" || visited[name] {
				continue
			}
			visited[name] = true
			chain = append(chain, name)
			if theme := r.theme(name); theme != nil {
				queue = append(queue, theme.inherits...)
			}
		}
	}

	// Resolve the active theme and its Inherits chain before trying generic
	// fallback themes, so a theme's real icons are preferred over hicolor.
	appendThemes([]string{detectIconTheme()})
	appendThemes(fallbackThemes)
	if !visited["hicolor"] {
		chain = append(chain, "hicolor")
	}
	return chain
}

func detectIconTheme() string {
	if theme := cleanThemeValue(os.Getenv("XDG_ICON_THEME")); theme != "" {
		return theme
	}
	if theme := cleanThemeValue(os.Getenv("UKUI_ICON_THEME")); theme != "" {
		return theme
	}
	if theme := detectGTKThemeFromFiles(userGTKSettingsFiles()); theme != "" {
		return theme
	}
	if theme := detectIconThemeFromGsettings(); theme != "" {
		return theme
	}
	if theme := detectGTKThemeFromFiles([]string{
		"/etc/gtk-3.0/settings.ini",
		"/etc/gtk-4.0/settings.ini",
	}); theme != "" {
		return theme
	}
	return "ukui-icon-theme-default"
}

func userGTKSettingsFiles() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	return []string{
		filepath.Join(home, ".config", "gtk-3.0", "settings.ini"),
		filepath.Join(home, ".config", "gtk-4.0", "settings.ini"),
	}
}

func detectGTKThemeFromFiles(paths []string) string {
	for _, path := range paths {
		cfg, err := ini.Load(path)
		if err != nil {
			continue
		}
		if theme := cleanThemeValue(cfg.Section("Settings").Key("gtk-icon-theme-name").String()); theme != "" {
			return theme
		}
	}
	return ""
}

func detectIconThemeFromGsettings() string {
	if _, err := exec.LookPath("gsettings"); err != nil {
		return ""
	}
	queries := [][2]string{
		{"org.ukui.style", "icon-theme-name"},
		{"org.gnome.desktop.interface", "icon-theme"},
		{"org.mate.interface", "icon-theme"},
	}
	// Bound the whole fallback probe instead of allowing each query to block
	// independently when the session bus is unavailable.
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	for _, query := range queries {
		if ctx.Err() != nil {
			break
		}
		output, err := exec.CommandContext(ctx, "gsettings", "get", query[0], query[1]).Output()
		if err != nil {
			continue
		}
		if theme := cleanThemeValue(string(output)); theme != "" {
			return theme
		}
	}
	return ""
}

func loadIconTheme(name string, roots []string) *iconTheme {
	theme := &iconTheme{name: name}
	var cfg *ini.File
	for _, root := range roots {
		dir := filepath.Join(root, name)
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		theme.dirs = append(theme.dirs, dir)
		if cfg == nil {
			if parsed, err := ini.Load(filepath.Join(dir, "index.theme")); err == nil {
				cfg = parsed
			}
		}
	}
	if len(theme.dirs) == 0 {
		return nil
	}
	if cfg == nil {
		return theme
	}

	section := cfg.Section("Icon Theme")
	theme.inherits = splitThemeList(section.Key("Inherits").String())

	seenDirs := make(map[string]bool)
	directoryNames := make([]string, 0, 32)
	for _, list := range []string{
		section.Key("Directories").String(),
		section.Key("ScaledDirectories").String(),
	} {
		for _, dirName := range splitThemeList(list) {
			if !seenDirs[dirName] {
				seenDirs[dirName] = true
				directoryNames = append(directoryNames, dirName)
			}
		}
	}
	for index, dirName := range directoryNames {
		entry := themeDirectory{name: dirName, order: index}
		if dirSection, err := cfg.GetSection(dirName); err == nil && dirSection != nil {
			entry.size, _ = strconv.Atoi(dirSection.Key("Size").String())
			entry.scale, _ = strconv.Atoi(dirSection.Key("Scale").String())
			entry.minSize, _ = strconv.Atoi(dirSection.Key("MinSize").String())
			entry.maxSize, _ = strconv.Atoi(dirSection.Key("MaxSize").String())
			entry.kind = strings.ToLower(strings.TrimSpace(dirSection.Key("Type").String()))
		}
		if entry.size == 0 || entry.scale <= 1 {
			if size, scale, ok := parseDirectorySize(dirName); ok {
				if entry.size == 0 {
					entry.size = size
				}
				if entry.scale <= 0 {
					entry.scale = scale
				}
				if entry.kind == "" && strings.Contains(strings.ToLower(dirName), "scalable") {
					entry.kind = "scalable"
				}
			}
		}
		if entry.scale <= 0 {
			entry.scale = 1
		}
		theme.directories = append(theme.directories, entry)
	}
	sort.SliceStable(theme.directories, func(i, j int) bool {
		a, b := theme.directories[i], theme.directories[j]
		ak, bk := directorySortKey(a), directorySortKey(b)
		if ak != bk {
			return ak < bk
		}
		return a.order < b.order
	})
	return theme
}

func parseDirectorySize(name string) (int, int, bool) {
	for _, part := range strings.Split(filepath.ToSlash(name), "/") {
		part = strings.TrimSpace(part)
		if part == "" || part == "." {
			continue
		}
		lower := strings.ToLower(part)
		if lower == "scalable" || strings.Contains(lower, "symbolic") {
			continue
		}
		scale := 1
		base := part
		if index := strings.IndexByte(part, '@'); index > 0 {
			scaleText := strings.TrimSuffix(part[index+1:], "x")
			if parsedScale, err := strconv.Atoi(scaleText); err == nil && parsedScale > 0 {
				scale = parsedScale
			}
			base = part[:index]
		}
		if index := strings.IndexByte(base, 'x'); index > 0 {
			base = base[:index]
		}
		if size, err := strconv.Atoi(base); err == nil && size > 0 {
			return size, scale, true
		}
	}
	return 0, 0, false
}

func splitThemeList(value string) []string {
	parts := strings.Split(value, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			result = append(result, part)
		}
	}
	return result
}

// directorySortKey orders scalable directories first, then fixed sizes by
// closeness to 64px, prefers apps directories, avoids symbolic icons, and
// avoids @2x directories unless nothing else matches.
func directorySortKey(dir themeDirectory) int {
	penalty := 0
	lowerName := strings.ToLower(dir.name)
	if strings.Contains(lowerName, "symbolic") {
		penalty += 100000
	}
	if !strings.Contains("/"+lowerName+"/", "/apps/") && !strings.Contains("/"+lowerName+"/", "/applications/") {
		penalty += 100
	}
	if dir.scale > 1 {
		penalty += (dir.scale - 1) * 1000
	}
	if dir.kind == "scalable" || dir.size == 0 {
		return penalty
	}
	diff := dir.size - preferredIconSize
	if diff < 0 {
		diff = -diff
	}
	return penalty + diff + 1
}
