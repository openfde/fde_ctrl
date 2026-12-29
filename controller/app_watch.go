package controller

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	"fde_ctrl/logger"

	"golang.org/x/sys/unix"
)

// Hot update for the Linux app list. Scans used to happen only at startup and
// the taskbar never asks for a refresh, so newly installed Linux apps showed
// up only after an fde_ctrl restart. This watcher keeps the list fresh in the
// background instead:
//
//  1. inotify on the desktop entry directories (system entries + shortcuts)
//  2. install notifications from the software center (POST /api/v1/app_notify)
//  3. bursts of events are debounced; the rescan runs on its own goroutine
//  4. when the published list actually changed, the Android taskbar gets a
//     broadcast through `waydroid shell am broadcast` — clients keep reading
//     the cheap in-memory snapshot and never need refresh=true.

const (
	// taskbarAppsChangedAction is broadcast into the container after a rescan
	// changed the app list; TaskPlugin reloads its overview when it lands.
	taskbarAppsChangedAction = "com.fde.taskplugin.LINUX_APPS_CHANGED"

	// rescanDebounce collapses a package install burst (dpkg unpacks, renames
	// and rewrites several files back to back) into a single rescan.
	rescanDebounce = 2 * time.Second

	// watchRetryInterval is used when there is nothing to watch yet (e.g. the
	// desktop directory does not exist) before trying to arm watches again.
	watchRetryInterval = 30 * time.Second

	broadcastTimeout = 5 * time.Second
)

// watchMask covers desktop file creation, rename-in (dpkg unpacks to
// *.dpkg-new first), in-place rewrites and removal.
var watchMask uint32 = unix.IN_CREATE | unix.IN_MOVED_TO | unix.IN_CLOSE_WRITE |
	unix.IN_DELETE | unix.IN_MOVED_FROM

type appsWatcher struct {
	linuxApps *LinuxApps

	mu      sync.Mutex
	timer   *time.Timer
	lastKey string
}

var (
	appsWatcherOnce   sync.Once
	sharedAppsWatcher *appsWatcher
)

// startAppsWatcher arms the background watcher exactly once. Call it after the
// initial linuxApps.Scan() so change detection starts from a real baseline.
func startAppsWatcher(linuxApps *LinuxApps) {
	appsWatcherOnce.Do(func() {
		sharedAppsWatcher = &appsWatcher{linuxApps: linuxApps}
		sharedAppsWatcher.lastKey = sharedAppsWatcher.listKey()
		go sharedAppsWatcher.watch()
	})
}

// requestAppRescan schedules a debounced background rescan. Any trigger may
// call it; concurrent requests only ever postpone the single pending rescan.
func requestAppRescan() {
	if sharedAppsWatcher != nil {
		sharedAppsWatcher.request()
	}
}

func (w *appsWatcher) request() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.timer == nil {
		w.timer = time.AfterFunc(rescanDebounce, w.rescan)
		return
	}
	w.timer.Reset(rescanDebounce)
}

// rescan repopulates the app list and pushes the taskbar when something
// actually changed. Runs on a timer goroutine.
func (w *appsWatcher) rescan() {
	w.mu.Lock()
	w.timer = nil
	w.mu.Unlock()

	w.linuxApps.Scan()
	if key := w.listKey(); key != w.lastKey {
		w.mu.Lock()
		w.lastKey = key
		w.mu.Unlock()
		logger.Info("app_list_changed", taskbarAppsChangedAction)
		broadcastAppsChanged()
	}
}

// listKey builds a stable identity of the published lists: two rescans that
// produce the same key do not notify the taskbar.
func (w *appsWatcher) listKey() string {
	mutex.RLock()
	defer mutex.RUnlock()
	var b strings.Builder
	writeApp := func(app AppImpl) {
		b.WriteString(app.FileName)
		b.WriteByte(0)
		b.WriteString(app.Name)
		b.WriteByte(0)
		b.WriteString(app.Path)
		b.WriteByte(0)
		b.WriteString(app.IconPath)
		b.WriteByte(1)
	}
	for _, app := range w.linuxApps.Apps {
		writeApp(app)
	}
	b.WriteByte(2)
	for _, app := range w.linuxApps.Shortcuts {
		writeApp(app)
	}
	return b.String()
}

// broadcastAppsChanged pokes the Android taskbar through waydroid. Best
// effort: while the container is down the command fails quickly and the
// taskbar catches up on its next reload anyway.
func broadcastAppsChanged() {
	ctx, cancel := context.WithTimeout(context.Background(), broadcastTimeout)
	defer cancel()
	// The "--" separator is required: without it waydroid's own argument
	// parser consumes "-a" (verified live: "unrecognized arguments: -a ...").
	// Needs root, which is fine — fde_ctrl already starts waydroid.
	cmd := exec.CommandContext(ctx, "waydroid", "shell", "--", "am", "broadcast",
		"-a", taskbarAppsChangedAction)
	out, err := cmd.CombinedOutput()
	if err != nil {
		logger.Info("apps_changed_broadcast_failed", string(out))
		return
	}
	logger.Info("apps_changed_broadcast_sent", taskbarAppsChangedAction)
}

func (w *appsWatcher) watch() {
	for {
		if !w.watchOnce() {
			// Nothing to watch (yet) or inotify setup failed: retry later.
			time.Sleep(watchRetryInterval)
		}
	}
}

// watchOnce arms inotify watches on the desktop entry directories and blocks
// reading events until the watch dies. Returns false when there was nothing
// to watch (caller retries later); true when the watch ended and should be
// re-armed immediately.
func (w *appsWatcher) watchOnce() bool {
	dirs := watchDirectories()
	if len(dirs) == 0 {
		return false
	}
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC)
	if err != nil {
		logger.Error("inotify_init", nil, err)
		return false
	}
	defer unix.Close(fd)

	watched := make(map[int]string, len(dirs))
	for _, dir := range dirs {
		wd, err := unix.InotifyAddWatch(fd, dir, watchMask|unix.IN_DELETE_SELF|unix.IN_MOVE_SELF)
		if err != nil {
			// A missing or unreadable directory is not fatal: the others keep
			// working and the failing one is retried on the next re-arm.
			logger.Error("inotify_add_watch", dir, err)
			continue
		}
		watched[wd] = dir
	}
	if len(watched) == 0 {
		return false
	}

	buf := make([]byte, 64*1024)
	for {
		n, err := unix.Read(fd, buf)
		if err != nil {
			logger.Error("inotify_read", nil, err)
			return true
		}
		needsRescan := false
		offset := 0
		for offset+unix.SizeofInotifyEvent <= n {
			raw := (*unix.InotifyEvent)(unsafe.Pointer(&buf[offset]))
			nameLen := int(raw.Len)
			name := ""
			if nameLen > 0 {
				nameBytes := buf[offset+unix.SizeofInotifyEvent : offset+unix.SizeofInotifyEvent+nameLen]
				name = strings.TrimRight(string(nameBytes), "\x00")
			}
			if raw.Mask&(unix.IN_DELETE_SELF|unix.IN_MOVE_SELF|unix.IN_IGNORED) != 0 {
				// A watched directory vanished or the watch was dropped:
				// re-arm from scratch.
				logger.Info("inotify_watch_dir_gone", watched[int(raw.Wd)])
				return true
			}
			// Ignore non-desktop files (icons etc. land in other directories,
			// but the desktop dir can hold metadata like directory lists).
			// Empty names are the queue-overflow marker; treat them as a hit.
			if name == "" || strings.HasSuffix(name, ".desktop") {
				needsRescan = true
			}
			offset += unix.SizeofInotifyEvent + nameLen
		}
		if needsRescan {
			w.request()
		}
	}
}

// watchDirectories returns the directories whose desktop files make up the
// app list: the system entry path plus the shortcuts path resolved by
// ScanDesktop, deduplicated and filtered to existing directories.
func watchDirectories() []string {
	dirs := []string{desktopEntryPath, desktopShortcutsPath()}
	seen := make(map[string]bool, len(dirs))
	result := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		dir = filepath.Clean(dir)
		if dir == "" || dir == "." || seen[dir] {
			continue
		}
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		seen[dir] = true
		result = append(result, dir)
	}
	return result
}
