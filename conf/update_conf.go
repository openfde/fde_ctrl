package conf

import (
	"errors"
	"fmt"
	"fde_ctrl/logger"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/go-ini/ini"
	"golang.org/x/sys/unix"
)

const EnvOpenfdeUpgrading = "OPENFDE_UPGRADING"

const SectionUpdate = "Update"
const KeyCurrentVersion = "CurrentVersion"
const KeyDebFile = "DebFile"
const KeyUpdatePolicy = "UpdatePolicy"

func WriteUpdatePolicy(currentVersion, debFile, updatePolicy string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}

	configDir := filepath.Join(home, ".config")
	if err := os.MkdirAll(configDir, 0755); err != nil {
		return err
	}

	policyPath := filepath.Join(configDir, "fde_update.policy")

	cfg := ini.Empty()
	sec := cfg.Section(SectionUpdate)
	sec.Key(KeyCurrentVersion).SetValue(currentVersion)
	sec.Key(KeyDebFile).SetValue(debFile)
	sec.Key(KeyUpdatePolicy).SetValue(updatePolicy)

	return cfg.SaveTo(policyPath)
}
func UpdateRemove() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}

	policyPath := filepath.Join(home, ".config", "fde_update.policy")
	os.Remove(policyPath)
	return nil
}

func ReadUpdatePolicy() (currentVersion, debFile, updatePolicy string, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", "", err
	}

	policyPath := filepath.Join(home, ".config", "fde_update.policy")
	if _, err := os.Stat(policyPath); os.IsNotExist(err) {
		return "", "", "", err
	}
	cfg, err := ini.Load(policyPath)
	if err != nil {
		return "", "", "", err
	}

	sec := cfg.Section(SectionUpdate)
	currentVersion = sec.Key(KeyCurrentVersion).String()
	debFile = sec.Key(KeyDebFile).String()
	updatePolicy = sec.Key(KeyUpdatePolicy).String()

	return currentVersion, debFile, updatePolicy, nil
}

const FDE_VERSION_UNINSTALLED = "uninstalled"

func VersionCurrentRead() (currentVersion string, err error) {
	propFile := "/var/lib/waydroid/waydroid.prop"
	_, err = os.Stat(propFile)
	if err != nil && os.IsNotExist(err) {
		return FDE_VERSION_UNINSTALLED, nil
	}
	data, err := os.ReadFile(propFile)
	if err != nil {
		logger.Warn("read_waydroid_prop_failed", err)
		return "", err
	} else {
		lines := string(data)
		for _, line := range strings.Split(lines, "\n") {
			if strings.HasPrefix(line, "ro.openfde.version=") {
				currentVersion = strings.TrimPrefix(line, "ro.openfde.version=")
				currentVersion = strings.TrimSpace(currentVersion)
				logger.Info("read_openfde_curr_version", currentVersion)
				break
			}
		}
	}
	return
}

const upgradeLockPrefix = "/tmp/fde_"
const upgradeLockSuffix = "_install.lock"
const upgradeReadyPrefix = "/tmp/fde_"
const upgradeReadySuffix = "_upgrade.ready"

func UpgradeLockPath() string {
	return fmt.Sprintf("%s%d%s", upgradeLockPrefix, os.Getuid(), upgradeLockSuffix)
}

func UpgradeReadyPath() string {
	return fmt.Sprintf("%s%d%s", upgradeReadyPrefix, os.Getuid(), upgradeReadySuffix)
}

// AcquireUpgradeLock 以非阻塞方式获取升级锁。
// acquired=false 表示已有升级进程持有该锁。调用方负责 Close 返回的 fd。
func AcquireUpgradeLock() (*os.File, bool, error) {
	f, err := os.OpenFile(UpgradeLockPath(), os.O_CREATE|os.O_RDWR, 0666)
	if err != nil {
		return nil, false, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return f, true, nil
}

// IsUpgradeRunning 通过升级锁判断安装进程是否仍在运行。
func IsUpgradeRunning() (bool, error) {
	f, acquired, err := AcquireUpgradeLock()
	if err != nil {
		return false, err
	}
	if acquired {
		f.Close()
		return false, nil
	}
	return true, nil
}

var splashReadyOnce sync.Once

// MarkSplashReady 由 splash 在首帧绘出后调用，通知主进程可以开始安装。
func MarkSplashReady() {
	if os.Getenv(EnvOpenfdeUpgrading) != "1" {
		return
	}
	splashReadyOnce.Do(func() {
		if err := os.WriteFile(UpgradeReadyPath(), []byte("1"), 0644); err != nil {
			logger.Warn("mark_splash_ready_failed", err)
		}
	})
}

func ClearSplashReady() {
	os.Remove(UpgradeReadyPath())
}

// WaitSplashReady 等待 splash 写出首帧就绪标志。
func WaitSplashReady(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	path := UpgradeReadyPath()
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}
