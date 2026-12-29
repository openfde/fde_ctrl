package controller

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func resetIconResolverForTest() {
	iconResolverOnce = sync.Once{}
	sharedIconResolver = nil
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestApps_Scan(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "icons", "hicolor", "index.theme"),
		"[Icon Theme]\nName=Hicolor\nDirectories=64x64/apps\n\n[64x64/apps]\nSize=64\nType=Threshold\n")
	writeTestFile(t, filepath.Join(root, "icons", "hicolor", "64x64", "apps", "fde-test-icon.png"), "png-data")
	writeTestFile(t, filepath.Join(root, "icons", "hicolor", "64x64", "apps", "application-x-desktop.png"), "default-icon")

	desktopDir := filepath.Join(root, "applications")
	writeTestFile(t, filepath.Join(desktopDir, "a.desktop"),
		"[Desktop Entry]\nName=Test App A\nName[zh_CN]=测试应用A\nExec=/usr/bin/test-a\nIcon=fde-test-icon\nType=Application\n")
	writeTestFile(t, filepath.Join(desktopDir, "b.desktop"),
		"[Desktop Entry]\nName=Test App B\nExec=/usr/bin/test-b\nIcon=fde-test-icon\nType=Application\n")
	writeTestFile(t, filepath.Join(desktopDir, "hidden.desktop"),
		"[Desktop Entry]\nName=Hidden App\nExec=/usr/bin/hidden\nIcon=fde-test-icon\nType=Application\nNoDisplay=true\n")

	t.Setenv("XDG_DATA_HOME", root)
	t.Setenv("XDG_ICON_THEME", "hicolor")
	t.Setenv("HOME", t.TempDir())
	resetIconResolverForTest()
	t.Cleanup(resetIconResolverForTest)

	var apps Apps
	apps.scan(iconOtherPathList, desktopDir, false)

	if len(apps) != 2 {
		t.Fatalf("scan returned %d apps, want 2: %+v", len(apps), apps)
	}
	for _, app := range apps {
		if app.IconPath != filepath.Join(root, "icons", "hicolor", "64x64", "apps", "fde-test-icon.png") {
			t.Errorf("app %s IconPath = %q", app.Name, app.IconPath)
		}
		if app.IconType != ".png" {
			t.Errorf("app %s IconType = %q, want .png", app.Name, app.IconType)
		}
		// Base64 data is populated only on explicit request (with_icon=true).
		if app.Icon != "" {
			t.Errorf("app %s Icon should be empty during scan", app.Name)
		}
	}
	if apps[0].ZhName != "测试应用A" {
		t.Errorf("ZhName = %q, want 测试应用A", apps[0].ZhName)
	}

	data := cloneApps(apps[:1])
	populateAppIcons(data)
	if data[0].Icon != base64.StdEncoding.EncodeToString([]byte("png-data")) {
		t.Errorf("populateAppIcons Icon = %q", data[0].Icon)
	}
	if apps[0].Icon != "" {
		t.Errorf("populateAppIcons mutated shared app slice")
	}
}

func TestScanApps_ReturnsIndependentSnapshots(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "icons", "hicolor", "index.theme"),
		"[Icon Theme]\nName=Hicolor\nDirectories=64x64/apps\n\n[64x64/apps]\nSize=64\nType=Threshold\n")
	writeTestFile(t, filepath.Join(root, "icons", "hicolor", "64x64", "apps", "fde-test-icon.png"), "png-data")

	desktopDir := filepath.Join(root, "applications")
	writeTestFile(t, filepath.Join(desktopDir, "a.desktop"),
		"[Desktop Entry]\nName=Test App A\nExec=/usr/bin/test-a\nIcon=fde-test-icon\nType=Application\n")
	writeTestFile(t, filepath.Join(desktopDir, "b.desktop"),
		"[Desktop Entry]\nName=Test App B\nExec=/usr/bin/test-b\nIcon=fde-test-icon\nType=Application\n")

	t.Setenv("XDG_DATA_HOME", root)
	t.Setenv("XDG_ICON_THEME", "hicolor")
	t.Setenv("HOME", t.TempDir())
	resetIconResolverForTest()
	t.Cleanup(resetIconResolverForTest)

	first := scanApps(iconOtherPathList, desktopDir, false)
	if len(first) != 2 {
		t.Fatalf("first scan returned %d apps, want 2", len(first))
	}

	// Background rescans publish by swapping in a fresh list; a later scan
	// must reflect removals without corrupting the snapshot already handed
	// out to readers.
	if err := os.Remove(filepath.Join(desktopDir, "b.desktop")); err != nil {
		t.Fatalf("remove b.desktop: %v", err)
	}
	second := scanApps(iconOtherPathList, desktopDir, false)
	if len(second) != 1 {
		t.Fatalf("second scan returned %d apps, want 1", len(second))
	}
	if len(first) != 2 {
		t.Errorf("first snapshot changed to %d apps after the second scan", len(first))
	}
	if first[0].FileName == "" || second[0].FileName == "" {
		t.Errorf("snapshots must carry FileName for change detection")
	}
}

func TestIconResolverDottedIconName(t *testing.T) {
	root := t.TempDir()
	iconDir := filepath.Join(root, "icons", "hicolor", "64x64", "apps")
	writeTestFile(t, filepath.Join(iconDir, "org.gnome.Demo.png"), "demo")
	writeTestFile(t, filepath.Join(iconDir, "org.gnome.demo-extra.png"), "extra")

	t.Setenv("XDG_DATA_HOME", root)
	t.Setenv("XDG_ICON_THEME", "hicolor")
	t.Setenv("HOME", t.TempDir())
	resetIconResolverForTest()
	t.Cleanup(resetIconResolverForTest)

	r := getIconResolver()
	got := r.resolveForApp("org.gnome.Demo")
	if got != filepath.Join(iconDir, "org.gnome.Demo.png") {
		t.Fatalf("resolve dotted icon = %q, want exact org.gnome.Demo.png", got)
	}
}

func TestIconResolverPicksPreferredSize(t *testing.T) {
	root := t.TempDir()
	themeDir := filepath.Join(root, "icons", "testtheme")
	writeTestFile(t, filepath.Join(themeDir, "index.theme"),
		"[Icon Theme]\nName=TestTheme\nDirectories=48x48/apps,64x64/apps\n\n"+
			"[48x48/apps]\nSize=48\nType=Threshold\n\n[64x64/apps]\nSize=64\nType=Threshold\n")
	writeTestFile(t, filepath.Join(themeDir, "48x48", "apps", "sample-app.png"), "48")
	writeTestFile(t, filepath.Join(themeDir, "64x64", "apps", "sample-app.png"), "64")

	t.Setenv("XDG_DATA_HOME", root)
	t.Setenv("XDG_ICON_THEME", "testtheme")
	t.Setenv("HOME", t.TempDir())
	resetIconResolverForTest()
	t.Cleanup(resetIconResolverForTest)

	got := getIconResolver().resolveForApp("sample-app")
	want := filepath.Join(themeDir, "64x64", "apps", "sample-app.png")
	if got != want {
		t.Fatalf("resolve sample-app = %q, want %q", got, want)
	}
}

func TestIconResolverPicksUpNewIconAfterRefresh(t *testing.T) {
	root := t.TempDir()
	iconDir := filepath.Join(root, "icons", "hicolor", "64x64", "apps")
	writeTestFile(t, filepath.Join(iconDir, "other.png"), "other")

	t.Setenv("XDG_DATA_HOME", root)
	t.Setenv("XDG_ICON_THEME", "hicolor")
	t.Setenv("HOME", t.TempDir())
	resetIconResolverForTest()
	t.Cleanup(resetIconResolverForTest)

	r := getIconResolver()
	if got := r.resolve("new-icon"); got != "" {
		t.Fatalf("new-icon unexpectedly resolved to %q", got)
	}
	writeTestFile(t, filepath.Join(iconDir, "new-icon.png"), "new")
	if got := r.resolve("new-icon"); got != "" {
		t.Fatalf("new-icon should remain cached as missing until refresh, got %q", got)
	}
	r.invalidateLookups()
	got := r.resolve("new-icon")
	if !strings.HasSuffix(got, filepath.Join("64x64", "apps", "new-icon.png")) {
		t.Fatalf("new-icon after refresh = %q", got)
	}
}

func Test_validatePage(t *testing.T) {
	type args struct {
		start  int
		end    int
		length int
	}
	tests := []struct {
		name  string
		args  args
		want  int
		want1 int
	}{
		{
			name: "start great than length",
			args: args{
				start:  10,
				length: 9,
			},
			want:  9,
			want1: 9,
		},
		{
			name: "end great than length",
			args: args{
				start:  1,
				length: 9,
				end:    12,
			},
			want:  1,
			want1: 9,
		},
		{
			name: "start great than end",
			args: args{
				start:  3,
				length: 9,
				end:    1,
			},
			want:  3,
			want1: 9,
		},
		{
			name: "normal",
			args: args{
				start:  0,
				length: 9,
				end:    5,
			},
			want:  0,
			want1: 5,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var src = [10]string{"1", "2", "3", "4", "5", "6", "7", "8", "9"}
			got, got1 := validatePage(tt.args.start, tt.args.end, tt.args.length)
			if got != tt.want {
				t.Errorf("validatePage() got = %v, want %v", got, tt.want)
			}
			if got1 != tt.want1 {
				t.Errorf("validatePage() got1 = %v, want %v", got1, tt.want1)
			}
			t.Log(src[got:got1])
		})
	}
}
