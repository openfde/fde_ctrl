package logo

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"fde_ctrl/logger"
)

// signalWelcomeReady tells the direct-DRM welcome splash that Android's UI is
// ready and it can fade out and hand DRM master over to hwcomposer.
func signalWelcomeReady() {
	fifo := os.Getenv("FDE_WELCOME_FIFO")
	if fifo == "" {
		runtimeDir := os.Getenv("XDG_RUNTIME_DIR")
		if runtimeDir == "" {
			runtimeDir = fmt.Sprintf("/run/user/%d", os.Getuid())
		}
		fifo = filepath.Join(runtimeDir, "fde-welcome.ready")
	}
	f, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		logger.Warn("welcome_ready_signal", map[string]interface{}{"fifo": fifo}, err)
		return
	}
	_, werr := f.WriteString("ready\n")
	f.Close()
	if werr != nil {
		logger.Warn("welcome_ready_signal_write", map[string]interface{}{"fifo": fifo}, werr)
		return
	}
	logger.Info("welcome_ready_signaled", fifo)
}
