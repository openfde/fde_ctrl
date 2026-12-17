package controller

import (
	"os"
	"strings"
)

var kylinHiddenDesktopEntries = map[string]bool{
	"software-properties-livepatch.desktop": true,
	"mate-color-select.desktop":             true,
	"blueman-adapters.desktop":              true,
	"blueman-manager.desktop":               true,
	"mate-user-guide.desktop":               true,
	"nm-connection-editor.desktop":          true,
	"debian-uxterm.desktop":                 true,
	"debian-xterm.desktop":                  true,
	"im-config.desktop":                     true,
	"fcitx.desktop":                         true,
	"fcitx-configtool.desktop":              true,
	"onboard-settings.desktop":              true,
	"info.desktop":                          true,
	"ukui-power-preferences.desktop":        true,
	"ukui-power-statistics.desktop":         true,
	"software-properties-drivers.desktop":   true,
	"software-properties-gtk.desktop":       true,
	"gnome-session-properties.desktop":      true,
	"org.gnome.font-viewer.desktop":         true,
	"xdiagnose.desktop":                     true,
	"gnome-language-selector.desktop":       true,
	"mate-notification-properties.desktop":  true,
	"transmission-gtk.desktop":              true,
	"mpv.desktop":                           true,
	"system-config-printer.desktop":         true,
	"org.gnome.DejaDup.desktop":             true,
	"yelp.desktop":                          true,
	"peony-computer.desktop":                true,
	"peony-home.desktop":                    true,
	"peony-trash.desktop":                   true,
	"peony.desktop":                         true,
	"mate-about.desktop":                    true,
	"time.desktop":                          true,
	"network.desktop":                       true,
	"shares.desktop":                        true,
	"mate-power-statistics.desktop":         true,
	"display-im6.desktop":                   true,
	"display-im6.q16.desktop":               true,
	"openjdk-8-policytool.desktop":          true,
	"kylin-io-monitor.desktop":              true,
	"wps-office-uninstall.desktop":          true,
	"wps-office-misc.desktop":               true,
	"yhkylin-backup-tools.desktop":          true,
	"box-manager.desktop":                   true,
}

func isKylinDesktop() bool {
	distro := strings.ToLower(readDistributionID())
	desktop := strings.ToLower(os.Getenv("XDG_CURRENT_DESKTOP"))
	return strings.Contains(distro, "kylin") || strings.Contains(desktop, "ukui")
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

func cleanThemeValue(value string) string {
	return strings.TrimSpace(strings.Trim(strings.TrimSpace(value), "'\""))
}
