package controller

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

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
var fallbackThemes = []string{"bloom", "hicolor", "gnome", "bloom-dark", "Papirus"}

// ukuiFallbackDirs mirrors the fixed fallback order used by ukui-menu after
// XdgIcon::fromTheme fails. Each directory is probed with SVG before PNG.
var ukuiFallbackDirs = []string{
	iconThemeRoot + "/hicolor/scalable/apps",
	iconThemeRoot + "/hicolor/128x128/apps",
	iconThemeRoot + "/hicolor/96x96/apps",
	iconThemeRoot + "/hicolor/64x64/apps",
	iconThemeRoot + "/hicolor/48x48/apps",
	iconThemeRoot + "/hicolor/32x32/apps",
	iconPixmapPath,
	iconKylinCenterPath,
	iconThemeRoot,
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
	dir         string
	directories []themeDirectory
	inherits    []string
}

// iconResolver implements UKUI-style two-layer icon lookup:
//  1. precise theme lookup via index.theme (current theme -> Inherits -> hicolor)
//  2. fixed UKUI fallback paths
//  3. final fallback to application-x-desktop
//
// Parsed themes and resolved icon names are cached so the icon directories are
// never walked and each icon name is resolved at most once per process.
type iconResolver struct {
	mu            sync.Mutex
	themes        map[string]*iconTheme
	chain         []string
	resolved      map[string]string
	walkIndex     map[string]string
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
	r := &iconResolver{
		themes:   make(map[string]*iconTheme),
		resolved: make(map[string]string),
	}
	r.chain = r.buildThemeChain()
	return r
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

	path := r.lookupTheme(name)
	if path == "" {
		path = r.lookupFallback(name)
	}
	if path == "" {
		// A few desktop files keep the extension inside Icon=.
		if ext := filepath.Ext(name); ext != "" {
			base := strings.TrimSuffix(name, ext)
			path = r.lookupTheme(base)
			if path == "" {
				path = r.lookupFallback(base)
			}
		}
	}
	if path == "" {
		// Last resort: icons installed under non-standard paths (e.g.
		// hicolor/64/64/aps/) that index.theme and the UKUI fallback list
		// do not declare. Built once on demand, then cached by name.
		path = r.lookupByName(name)
	}
	r.resolved[name] = path
	return path
}

// lookupByName builds a filename->path index of the icon roots the first time
// an icon cannot be found by exact paths, then reuses it for all later misses.
func (r *iconResolver) lookupByName(name string) string {
	if !r.walkIndexBuilt {
		r.walkIndexBuilt = true
		r.walkIndex = make(map[string]string)
		for _, root := range []string{iconThemeRoot, iconPixmapPath, iconKylinCenterPath} {
			filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
				if err != nil || info == nil || info.IsDir() {
					return nil
				}
				if !isIconExtension(filepath.Ext(path)) {
					return nil
				}
				key := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
				if _, exists := r.walkIndex[key]; !exists {
					r.walkIndex[key] = path
				}
				return nil
			})
		}
	}
	base := strings.TrimSuffix(name, filepath.Ext(name))
	if path := r.walkIndex[base]; path != "" {
		return path
	}
	// The old reader matched with strings.Contains(path, Icon=), so an Icon=
	// value that is only a substring of the file name (e.g. "qaxbrowser"
	// matching "qaxbrowser-safe.png") used to resolve. Reproduce that here,
	// preferring the closest (shortest) key to avoid unrelated matches.
	best := ""
	for key := range r.walkIndex {
		if strings.Contains(key, base) && (best == "" || len(key) < len(best)) {
			best = key
		}
	}
	if best == "" {
		for key := range r.walkIndex {
			if strings.Contains(base, key) && (best == "" || len(key) > len(best)) {
				best = key
			}
		}
	}
	if best != "" {
		return r.walkIndex[best]
	}
	return ""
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
			for _, ext := range iconExtensions {
				candidate := filepath.Join(theme.dir, dir.name, name+"."+ext)
				if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
					return candidate
				}
			}
		}
	}
	return ""
}

func (r *iconResolver) lookupFallback(name string) string {
	for _, dir := range ukuiFallbackDirs {
		for _, ext := range iconExtensions {
			candidate := filepath.Join(dir, name+"."+ext)
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				return candidate
			}
		}
	}
	return ""
}

func (r *iconResolver) theme(name string) *iconTheme {
	if cached, ok := r.themes[name]; ok {
		return cached
	}
	theme := loadIconTheme(name)
	r.themes[name] = theme
	return theme
}

func (r *iconResolver) buildThemeChain() []string {
	chain := make([]string, 0, 12)
	visited := make(map[string]bool, 12)
	queue := append([]string{detectIconTheme()}, fallbackThemes...)
	for len(queue) > 0 && len(chain) < 16 {
		name := queue[0]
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
	if home, err := os.UserHomeDir(); err == nil {
		for _, rel := range []string{
			".config/gtk-3.0/settings.ini",
			".config/gtk-4.0/settings.ini",
		} {
			cfg, err := ini.Load(filepath.Join(home, rel))
			if err != nil {
				continue
			}
			if theme := cleanThemeValue(cfg.Section("Settings").Key("gtk-icon-theme-name").String()); theme != "" {
				return theme
			}
		}
	}
	return "ukui-icon-theme-default"
}

func loadIconTheme(name string) *iconTheme {
	dir := filepath.Join(iconThemeRoot, name)
	cfg, err := ini.Load(filepath.Join(dir, "index.theme"))
	if err != nil {
		return nil
	}

	section := cfg.Section("Icon Theme")
	theme := &iconTheme{
		name:     name,
		dir:      dir,
		inherits: splitThemeList(section.Key("Inherits").String()),
	}
	for index, dirName := range splitThemeList(section.Key("Directories").String()) {
		entry := themeDirectory{name: dirName, order: index}
		if dirSection, err := cfg.GetSection(dirName); err == nil && dirSection != nil {
			entry.size, _ = strconv.Atoi(dirSection.Key("Size").String())
			entry.scale, _ = strconv.Atoi(dirSection.Key("Scale").String())
			entry.minSize, _ = strconv.Atoi(dirSection.Key("MinSize").String())
			entry.maxSize, _ = strconv.Atoi(dirSection.Key("MaxSize").String())
			entry.kind = strings.ToLower(strings.TrimSpace(dirSection.Key("Type").String()))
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
// closeness to 64px, and avoids @2x directories unless nothing else matches.
func directorySortKey(dir themeDirectory) int {
	penalty := 0
	if dir.scale > 1 {
		penalty = (dir.scale - 1) * 1000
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
