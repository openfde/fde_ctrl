package controller

import (
	"errors"
	"fde_ctrl/conf"
	"fde_ctrl/logger"
	"fde_ctrl/response"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
)

const FDE_WAYLAND_DISPLAY = "fde-wayland-0"

type WaylandAppImpl struct {
	Conf conf.Configure
}

func (impl WaylandAppImpl) Setup(r *gin.RouterGroup) {
	v1 := r.Group("/v1")
	v1.POST("/wayland", impl.startWaylandAppHandle)
}

type startWaylandAppRequest struct {
	App         string
	Path        string
	Display     string
	WorkingPath string
}

func resolveWaylandSocket(display string) string {
	candidates := []string{
		filepath.Join("/run/fde-wayland", display),
		filepath.Join("/var/lib/fde/sockets", display),
	}
	if xdg := os.Getenv("XDG_RUNTIME_DIR"); xdg != "" {
		candidates = append(candidates, filepath.Join(xdg, display))
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return candidates[0]
}

func sanitizeScriptName(name string) string {
	r := strings.NewReplacer("/", "_", "\\", "_", " ", "_", "\t", "_", ":", "_")
	clean := r.Replace(strings.TrimSpace(name))
	if clean == "" {
		return "app"
	}
	return clean
}

func stripDesktopFieldCodes(execCmd string) string {
	fields := strings.Fields(execCmd)
	var out []string
	for _, f := range fields {
		if len(f) == 2 && f[0] == '%' {
			continue
		}
		out = append(out, f)
	}
	return strings.Join(out, " ")
}

func augmentWaylandCommand(cmdPath string) string {
	low := strings.ToLower(cmdPath)
	if (strings.Contains(low, "chromium") || strings.Contains(low, "xiezuo") || strings.Contains(low, "code")) &&
		!strings.Contains(low, "--ozone-platform") {
		return cmdPath + " --enable-features=UseOzonePlatform --ozone-platform=wayland"
	}
	if strings.Contains(low, "mate-terminal") && !strings.Contains(low, "--disable-factory") {
		return cmdPath + " --disable-factory"
	}
	return cmdPath
}

func constructWaylandStartup(name, rawPath, display, sockPath, pwd string) (string, error) {
	cmdPath := augmentWaylandCommand(stripDesktopFieldCodes(rawPath))
	if cmdPath == "" {
		return "", errors.New("empty app exec path")
	}

	var sb strings.Builder
	sb.WriteString("#!/bin/bash\n")
	sb.WriteString("RUNTIME_DIR=\"${XDG_RUNTIME_DIR:-/run/user/$(id -u)}\"\n")
	sb.WriteString("FDE_WL_TMPDIR=\"/tmp/fde-wayland-tmp\"\n")
	sb.WriteString("mkdir -p \"$RUNTIME_DIR\" \"$FDE_WL_TMPDIR\"\n")
	sb.WriteString("chmod 700 \"$FDE_WL_TMPDIR\" 2>/dev/null || true\n")
	sb.WriteString("ln -sf \"" + sockPath + "\" \"$RUNTIME_DIR/" + display + "\"\n")
	sb.WriteString("export XDG_RUNTIME_DIR=\"$RUNTIME_DIR\"\n")
	// Isolate QtSingleApplication/QLocalServer sockets in /tmp/fde-wayland-tmp so host UKUI (:0)
	// single-instance apps do not hijack launches, while keeping host session D-Bus for UKUI tools & fcitx.
	sb.WriteString("export TMPDIR=\"$FDE_WL_TMPDIR\"\n")
	sb.WriteString("export DBUS_SESSION_BUS_ADDRESS=\"${DBUS_SESSION_BUS_ADDRESS:-unix:path=$RUNTIME_DIR/bus}\"\n")
	sb.WriteString("export WAYLAND_DISPLAY=\"" + display + "\"\n")
	sb.WriteString("export DISPLAY=:1002\n")
	sb.WriteString("export GDK_BACKEND=wayland,x11\n")
	sb.WriteString("export QT_QPA_PLATFORM=\"wayland;xcb\"\n")
	sb.WriteString("export MOZ_ENABLE_WAYLAND=1\n")
	sb.WriteString("export SDL_VIDEODRIVER=wayland,x11\n")
	sb.WriteString("export ELECTRON_OZONE_PLATFORM_HINT=auto\n")
	if pwd != "" {
		sb.WriteString("cd \"" + pwd + "\"\n")
	}
	sb.WriteString("exec " + cmdPath + "\n")

	bashFile := "/tmp/wayland_" + sanitizeScriptName(name)
	if err := os.WriteFile(bashFile, []byte(sb.String()), 0755); err != nil {
		return "", err
	}
	return bashFile, nil
}

func (impl WaylandAppImpl) startWaylandAppHandle(c *gin.Context) {
	var req startWaylandAppRequest
	if err := c.ShouldBind(&req); err != nil {
		response.ResponseParamterError(c, err)
		return
	}
	display := req.Display
	if display == "" {
		display = FDE_WAYLAND_DISPLAY
	}

	sockPath := resolveWaylandSocket(display)
	conn, dialErr := net.DialTimeout("unix", sockPath, 200*time.Millisecond)
	if dialErr != nil {
		logger.Error("wayland_socket_unreachable", sockPath, dialErr)
		response.ResponseError(c, http.StatusPreconditionRequired, errors.New("wayland service is not running"))
		return
	}
	conn.Close()

	scriptPath, err := constructWaylandStartup(req.App, req.Path, display, sockPath, req.WorkingPath)
	if err != nil {
		response.ResponseError(c, http.StatusInternalServerError, err)
		return
	}

	cmdApp := exec.Command(scriptPath)
	for _, env := range os.Environ() {
		if strings.HasPrefix(env, "DISPLAY=") || strings.HasPrefix(env, "WAYLAND_DISPLAY=") ||
			strings.HasPrefix(env, "GDK_BACKEND=") || strings.HasPrefix(env, "QT_QPA_PLATFORM=") {
			continue
		}
		cmdApp.Env = append(cmdApp.Env, env)
	}
	cmdApp.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	if err := cmdApp.Start(); err != nil {
		logger.Error("start_wayland_app_failed", req.App, err)
		response.ResponseError(c, http.StatusInternalServerError, err)
		return
	}

	go func() {
		if waitErr := cmdApp.Wait(); waitErr != nil {
			logger.Error("wait_wayland_app", req.App, waitErr)
		}
	}()

	response.Response(c, startAppResponse{Port: display})
}
