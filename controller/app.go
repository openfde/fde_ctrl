package controller

import (
	"encoding/base64"
	"io/fs"
	"io/ioutil"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"fde_ctrl/logger"
	"fde_ctrl/response"

	"github.com/gin-gonic/gin"
	"github.com/go-ini/ini"
)

//scans applications in the linux.

const baseDir = "/usr/share"
const desktopEntryPath = baseDir + "/applications"
const iconPixmapPath = baseDir + "/pixmaps"
const iconKylinCenterPath = baseDir + "/kylin-software-center/data/icons/"

var iconOtherPathList = []string{iconPixmapPath, iconKylinCenterPath}

func (appImpl *Apps) Scan() {
	// Scan into a fresh list and publish it with one swap under the write
	// lock: background rescans (app_watch.go) must never mutate the slice a
	// concurrent handler is reading.
	fresh := scanApps(iconOtherPathList, desktopEntryPath, false)
	mutex.Lock()
	*appImpl = fresh
	mutex.Unlock()
	return
}

// scanApps parses desktopEntryPath into a freshly allocated list so callers
// can publish the result by swapping it in under the mutex.
func scanApps(iconOtherPathList []string, desktopEntryPath string, withAndroid bool) Apps {
	var scanned Apps
	scanned.scan(iconOtherPathList, desktopEntryPath, withAndroid)
	return scanned
}

type AppImpl struct {
	Type         string
	Path         string
	Icon         string
	IconPath     string
	IconType     string
	Name         string
	ZhName       string
	FileName     string
	IsAndroidApp bool
}

type Apps []AppImpl

type LinuxApps struct {
	Apps           //apps in the applications
	Shortcuts Apps //apps on the desktop
}

func (impl LinuxApps) Setup(r *gin.RouterGroup) {
	v1 := r.Group("/v1")
	v1.GET("/apps", impl.Apps.ScanHandler)
	v1.GET("/desktopapps", impl.ScanDesktopHandler)
}

// func (impl Apps) Setup(r *gin.RouterGroup) {
// 	v1 := r.Group("/v1")
// 	v1.GET("/apps", impl.ScanHandler)
// }

func validatePage(start, end, length int) (int, int) {
	switch {
	case start > length:
		{
			start = length
			end = start
		}
	case end > length || start > end:
		{
			end = length
		}
	}
	return start, end
}

var mutex = &sync.RWMutex{}

func (impls *Apps) ScanHandler(c *gin.Context) {
	refresh := c.DefaultQuery("refresh", "false")
	if refresh == "true" || refresh == "True" {
		logger.Info("scan_app_refresh", refresh)
		impls.Scan()
	}
	pageQuery := getPageQuery(c)
	mutex.RLock()
	pageQuery.Total = len(*impls)
	var data Apps
	if pageQuery.PageEnable {
		start := (pageQuery.Page - 1) * pageQuery.PageSize
		end := start + pageQuery.PageSize
		start, end = validatePage(start, end, len(*impls))
		data = (*impls)[start:end]
	}
	mutex.RUnlock()
	if pageQuery.PageEnable && queryIsTrue(c.DefaultQuery("with_icon", "false")) {
		// data aliases the published snapshot; clone before filling the
		// legacy base64 field so shared entries are never written.
		data = cloneApps(data)
		populateAppIcons(data)
	}
	response.ResponseWithPagination(c, pageQuery, data)
}

type personalPath struct {
	Desktop  string
	Document string
	Download string
	Music    string
	Picture  string
	Video    string
}

func getDefaultDesktopPath() string {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		logger.Error("get_home_dir_error", nil, err)
		return ""
	}
	defaultDesktopPath := filepath.Join(homeDir, "Desktop")
	_, err = os.Stat(defaultDesktopPath)
	if err == nil {
		return defaultDesktopPath
	}
	defaultDesktopPath = filepath.Join(homeDir, "桌面")
	_, err = os.Stat(defaultDesktopPath)
	if err == nil {
		return defaultDesktopPath
	}
	return ""
}

func getDesktopPath() (personalPath, error) {

	homeDir, err := os.UserHomeDir()
	if err != nil {
		logger.Error("get_home_dir_error", nil, err)
		return personalPath{}, err
	}

	configDir, err := os.UserConfigDir()
	if err != nil {
		logger.Error("get_user_config_dir_error", nil, err)
		return personalPath{}, nil
	}
	desktopConfPath := filepath.Join(configDir, "user-dirs.dirs")
	content, err := ioutil.ReadFile(desktopConfPath)
	if err != nil {
		logger.Error("read_desktop_conf_error", nil, err)
		return personalPath{}, err
	}
	lines := strings.Split(string(content), "\n")
	var path personalPath
	for _, line := range lines {
		if strings.Contains(line, "XDG_DESKTOP_DIR") {
			parts := strings.Split(line, "=")
			if len(parts) == 2 {
				path.Desktop = strings.Trim(parts[1], "\"$HOME/")
				path.Desktop = filepath.Join(homeDir, path.Desktop)
			}
		}
	}
	return path, nil
}

func (linuxAppsImpl *LinuxApps) Scan() {
	linuxAppsImpl.Apps.Scan()
	linuxAppsImpl.ScanDesktop(false)
}

func (linuxAppsImpl *LinuxApps) ScanDesktop(withAndroid bool) {
	desktopPath := desktopShortcutsPath()
	fresh := scanApps(iconOtherPathList, desktopPath, withAndroid)
	mutex.Lock()
	linuxAppsImpl.Shortcuts = fresh
	mutex.Unlock()
}

// desktopShortcutsPath resolves the desktop directory ScanDesktop walks. The
// watcher (app_watch.go) observes the same path so both read one source of
// truth. The previous code computed fallback paths but then unconditionally
// overwrote them with the (possibly empty) user-dirs value, silently scanning
// "" whenever user-dirs.dirs was unreadable.
func desktopShortcutsPath() string {
	if personal, err := getDesktopPath(); err == nil && personal.Desktop != "" {
		return personal.Desktop
	}
	if fallback := getDefaultDesktopPath(); fallback != "" {
		return fallback
	}
	homeDir := os.Getenv("HOME")
	return filepath.Join(homeDir, "Desktop")
}

func (impls *LinuxApps) ScanDesktopHandler(c *gin.Context) {
	refresh := c.DefaultQuery("refresh", "false")
	withAndroid := c.DefaultQuery("withAndroid", "false")
	if refresh == "true" || refresh == "True" {
		logger.Info("scan_desktopapp_refresh", refresh)
		withAndroidBool := withAndroid == "true" || withAndroid == "True"
		impls.ScanDesktop(withAndroidBool)
	}
	pageQuery := getPageQuery(c)
	mutex.RLock()
	pageQuery.Total = len(impls.Shortcuts)
	var data Apps
	if pageQuery.PageEnable {
		start := (pageQuery.Page - 1) * pageQuery.PageSize
		end := start + pageQuery.PageSize
		start, end = validatePage(start, end, len(impls.Shortcuts))
		data = impls.Shortcuts[start:end]
	}
	mutex.RUnlock()
	if pageQuery.PageEnable && queryIsTrue(c.DefaultQuery("with_icon", "false")) {
		data = cloneApps(data)
		populateAppIcons(data)
	}
	response.ResponseWithPagination(c, pageQuery, data)
}

// scan walks desktopEntryPath, parses every desktop file and resolves its
// icon, fully replacing impls' contents. Callers that share the list must
// publish the result by swapping it in under the mutex (see scanApps); scan
// itself takes no lock so it can run on a background goroutine.
func (impls *Apps) scan(iconOtherPathList []string, desktopEntryPath string, withAndroid bool) {
	// 调用递归函数遍历目录下的所有文件
	applyBlacklist := strings.Contains(desktopEntryPath, baseDir)
	filepath.Walk(desktopEntryPath, func(path string, info fs.FileInfo, err error) error {
		return impls.visitDesktopEntries(path, info, err, applyBlacklist)
	})

	resolver := getIconResolver()
	resolver.invalidateLookups()
	type iconLocation struct {
		realPath string
		iconType string
	}
	locations := make(map[string]iconLocation)
	var filteredApps Apps
	for index := range *impls {
		app := &(*impls)[index]
		if !withAndroid && strings.Contains(app.Path, "fde_launch") {
			continue
		}

		iconPath := ""
		if filepath.IsAbs(app.IconPath) && filepath.Ext(app.IconPath) != "" {
			// desktop 中给出绝对路径时直接读取，不再搜索任何图标目录
			iconPath = app.IconPath
		} else {
			iconPath = resolver.resolveForApp(app.IconPath)
		}
		if iconPath == "" {
			continue
		}
		if location, ok := locations[iconPath]; ok {
			app.IconPath = location.realPath
			app.IconType = location.iconType
			app.Icon = ""
			filteredApps = append(filteredApps, *app)
			continue
		}
		if app.locateIconFromPath(iconPath) {
			locations[iconPath] = iconLocation{realPath: app.IconPath, iconType: app.IconType}
			filteredApps = append(filteredApps, *app)
		}
	}
	// Icon is always empty by the time apps reach filteredApps, so the
	// historical per-field rebuild for desktop shortcuts reduces to a plain
	// assignment of the filtered list.
	*impls = filteredApps
	return
}

func queryIsTrue(value string) bool {
	return value == "true" || value == "True"
}

func cloneApps(apps Apps) Apps {
	if len(apps) == 0 {
		return apps
	}
	cloned := make(Apps, len(apps))
	copy(cloned, apps)
	return cloned
}

// populateAppIcons fills the legacy base64 Icon field on demand. The current
// FdeTaskbar/SystemUI clients load icons from IconPath and ignore Icon, so
// scanning no longer reads and encodes every icon file unless a caller asks
// for it with with_icon=true.
func populateAppIcons(apps Apps) {
	for index := range apps {
		if apps[index].IconPath == "" || apps[index].Icon != "" {
			continue
		}
		data, err := os.ReadFile(apps[index].IconPath)
		if err != nil {
			continue
		}
		apps[index].Icon = base64.StdEncoding.EncodeToString(data)
	}
}

// locateIconFromPath resolves the symlink target and verifies the icon is a
// readable regular file without loading/encoding its contents.
func (impl *AppImpl) locateIconFromPath(path string) bool {
	realPath, err := filepath.EvalSymlinks(path)
	if err != nil || realPath == "" {
		realPath = path
	}
	info, err := os.Stat(realPath)
	if err != nil || info.IsDir() {
		return false
	}
	file, err := os.Open(realPath)
	if err != nil {
		return false
	}
	file.Close()
	impl.Icon = ""
	impl.IconType = filepath.Ext(realPath)
	if impl.IconType == "" {
		impl.IconType = filepath.Ext(path)
	}
	if impl.IconType == "" && strings.Contains(realPath, "pixmaps") {
		impl.IconType = ".png"
	}
	impl.IconPath = realPath
	return true
}

func (impl *AppImpl) readIconFromPath(path string) bool {
	if !impl.locateIconFromPath(path) {
		return false
	}
	data, err := ioutil.ReadFile(impl.IconPath)
	if err != nil {
		return false
	}
	impl.Icon = base64.StdEncoding.EncodeToString(data)
	return true
}

// 递归访问指定目录下的所有文件和子目录
func (impl *Apps) visitDesktopEntries(path string, info fs.FileInfo, err error, applyBlacklist bool) error {
	if err != nil {
		logger.Error("visit_lstat_desktop_file", path, err)
		return nil
	}
	if filepath.Ext(path) != ".desktop" {
		return nil
	}

	cfg, err := ini.Load(path)
	if err != nil {
		logger.Error("load_desktop_file", path, err)
		return nil // skip invalid desktop file
	}

	// 获取配置文件中的值
	section := cfg.Section("Desktop Entry")
	rawName := section.Key("Name").String()
	if strings.Contains(strings.ToLower(rawName), "openfde") {
		return nil // skip OpenFDE
	}
	onlyShowIn := section.Key("OnlyShowIn").String()
	if onlyShowIn == "MATE" {
		return nil
	}

	locales := desktopLocales()
	translatedName := translateDesktopName(rawName, gettextDomain(section), locales)
	name := rawName
	if translatedName != "" {
		name = translatedName
	}
	if localizedName := localizedDesktopName(section, locales); localizedName != "" {
		name = localizedName
	}

	zhName := section.Key("Name[zh_CN]").String()
	if zhName == "" {
		zhName = section.Key("Name[zh-CN]").String()
	}
	if zhName == "" && translatedName != "" && localeIsChinese(locales) {
		zhName = translatedName
	}

	iconPath := section.Key("Icon").String()
	execPath := section.Key("Exec").String()
	entryType := section.Key("Type").String()
	noDisplay := section.Key("NoDisplay").String()
	hidden := section.Key("Hidden").String()
	if strings.Contains(execPath, "run-phyfusion") {
		return nil
	}
	if strings.Contains(noDisplay, "true") {
		return nil
	}
	if strings.EqualFold(strings.TrimSpace(hidden), "true") {
		return nil
	}
	if applyBlacklist && isKylinDesktop() && kylinHiddenDesktopEntries[filepath.Base(path)] {
		return nil
	}
	*impl = append(*impl, AppImpl{
		FileName:     path,
		Type:         entryType,
		Path:         execPath,
		IconPath:     iconPath,
		Name:         name,
		ZhName:       zhName,
		IsAndroidApp: strings.Contains(execPath, "fde_launch"),
	})
	return nil
}
