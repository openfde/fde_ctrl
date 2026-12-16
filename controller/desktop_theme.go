package controller

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-ini/ini"
)

var kylinHiddenDesktopEntries = map[string]bool{
	"software-properties-livepatch.desktop":   true,
	"mate-color-select.desktop":               true,
	"blueman-adapters.desktop":                true,
	"blueman-manager.desktop":                 true,
	"mate-user-guide.desktop":                 true,
	"nm-connection-editor.desktop":            true,
	"debian-uxterm.desktop":                   true,
	"debian-xterm.desktop":                    true,
	"im-config.desktop":                       true,
	"fcitx.desktop":                           true,
	"fcitx-configtool.desktop":                true,
	"onboard.desktop":                         true,
	"onboard-settings.desktop":                true,
	"info.desktop":                            true,
	"ukui-power-preferences.desktop":          true,
	"ukui-power-statistics.desktop":           true,
	"software-properties-drivers.desktop":     true,
	"software-properties-gtk.desktop":         true,
	"gnome-session-properties.desktop":        true,
	"org.gnome.font-viewer.desktop":           true,
	"xdiagnose.desktop":                       true,
	"gnome-language-selector.desktop":         true,
	"mate-notification-properties.desktop":    true,
	"transmission-gtk.desktop":                true,
	"mpv.desktop":                             true,
	"system-config-printer.desktop":           true,
	"org.gnome.DejaDup.desktop":               true,
	"yelp.desktop":                            true,
	"peony-computer.desktop":                  true,
	"peony-home.desktop":                      true,
	"peony-trash.desktop":                     true,
	"peony.desktop":                           true,
	"mate-about.desktop":                      true,
	"time.desktop":                            true,
	"network.desktop":                         true,
	"shares.desktop":                          true,
	"mate-power-statistics.desktop":           true,
	"display-im6.desktop":                     true,
	"display-im6.q16.desktop":                 true,
	"openjdk-8-policytool.desktop":            true,
	"kylin-io-monitor.desktop":                true,
	"wps-office-uninstall.desktop":            true,
	"wps-office-misc.desktop":                 true,
	"yhkylin-backup-tools.desktop":            true,
	"box-manager.desktop":                     true,
}

func isKylinDesktop() bool {
	distro := strings.ToLower(readDistributionID())
	desktop := strings.ToLower(os.Getenv("XDG_CURRENT_DESKTOP"))
	return strings.Contains(distro, "kylin") || strings.Contains(desktop, "ukui")
}

func detectDesktopTheme() string {
	distro := strings.ToLower(readDistributionID())
	desktop := strings.ToLower(os.Getenv("XDG_CURRENT_DESKTOP"))

	candidates := make([]func() string, 0, 8)
	addGSettings := func(schema, key string) {
		candidates = append(candidates, func() string {
			return gsettingsThemeValue(schema, key)
		})
	}

	switch {
	case strings.Contains(distro, "kylin") || strings.Contains(desktop, "ukui"):
		addGSettings("org.ukui.style", "icon-theme-name")
		addGSettings("org.mate.interface", "icon-theme")
	case strings.Contains(desktop, "kde") || strings.Contains(distro, "kde"):
		candidates = append(candidates, kdeIconThemeValue)
	case strings.Contains(desktop, "xfce"):
		candidates = append(candidates, xfceIconThemeValue)
	case strings.Contains(desktop, "gnome") || strings.Contains(distro, "fedora"):
		addGSettings("org.gnome.desktop.interface", "icon-theme")
	}

	addGSettings("org.gnome.desktop.interface", "icon-theme")
	addGSettings("org.mate.interface", "icon-theme")
	addGSettings("org.ukui.style", "icon-theme-name")
	candidates = append(candidates, kdeIconThemeValue, xfceIconThemeValue)

	for _, candidate := range candidates {
		if value := candidate(); value != "" {
			return value
		}
	}
	return ""
}

func readDistributionID() string {
	data, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return ""
	}
	id, like := "", ""
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "ID="):
			id = cleanThemeValue(strings.TrimPrefix(line, "ID="))
		case strings.HasPrefix(line, "ID_LIKE="):
			like = cleanThemeValue(strings.TrimPrefix(line, "ID_LIKE="))
		}
	}
	return strings.TrimSpace(id + " " + like)
}

func gsettingsThemeValue(schema, key string) string {
	output, ok := runWithTimeout(500*time.Millisecond, "gsettings", "get", schema, key)
	if !ok {
		return ""
	}
	return cleanThemeValue(output)
}

func kdeIconThemeValue() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	cfg, err := ini.Load(filepath.Join(home, ".config", "kdeglobals"))
	if err != nil {
		return ""
	}
	section, err := cfg.GetSection("Icons")
	if err != nil {
		return ""
	}
	return cleanThemeValue(section.Key("Theme").String())
}

func xfceIconThemeValue() string {
	output, ok := runWithTimeout(500*time.Millisecond, "xfconf-query", "-c", "xsettings", "-p", "/Net/IconThemeName")
	if !ok {
		return ""
	}
	return cleanThemeValue(output)
}

func cleanThemeValue(value string) string {
	return strings.TrimSpace(strings.Trim(strings.TrimSpace(value), "'\""))
}

func themeInherits(themePath string) []string {
	cfg, err := ini.Load(filepath.Join(themePath, "index.theme"))
	if err != nil {
		return nil
	}
	section, err := cfg.GetSection("Icon Theme")
	if err != nil {
		return nil
	}
	inherits := section.Key("Inherits").Strings(",")
	for index := range inherits {
		inherits[index] = cleanThemeValue(inherits[index])
	}
	return inherits
}
