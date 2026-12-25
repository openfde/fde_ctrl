/*
* Copyright （C)  2023 OpenFDE , All rights reserved.
 */

package main

import (
	"context"
	"fde_ctrl/conf"
	"fde_ctrl/controller"
	"fde_ctrl/controller/middleware"
	navi "fde_ctrl/desktop_navi"
	"fde_ctrl/emugl"
	"fde_ctrl/fdedroid"
	"fde_ctrl/gpu"
	"fde_ctrl/logger"
	"fde_ctrl/logo"
	"fde_ctrl/process_chan"
	"fde_ctrl/tools"
	"fde_ctrl/windows_manager"
	"errors"
	"flag"
	"fmt"
	"os"
	"syscall"
	"time"

	"os/exec"

	"github.com/gin-gonic/gin"
	"golang.org/x/sys/unix"
)

var _version_ = "v0.1"
var _tag_ = "v0.1"
var _date_ = "20230101"

func parseArgs() (mode, app, msg string, snavi, return_directly, showlogo bool) {
	var version bool
	flag.BoolVar(&version, "v", false, "version")
	flag.BoolVar(&showlogo, "show", false, "show logo")
	flag.BoolVar(&snavi, "n", false, "start navigation service")
	flag.StringVar(&mode, "m", string(windows_manager.DESKTOP_MODE_ENVIRONMENT), "-m")
	flag.StringVar(&app, "a", string("openfde"), "app name")
	flag.StringVar(&msg, "msg", "", "-msg {json string}")
	flag.Parse()
	if version {
		fmt.Printf("Version: %s, tag: %s , date: %s \n", _version_, _tag_, _date_)
		return_directly = true
		return
	}
	return
}

const errnoPidMaxOutOfLimit = 10
const errnoAlreadyRunning = 17

type StatusNotify struct {
	*controller.AppNotify
}

func (impl *StatusNotify) Init() {
	impl.AppNotify = &controller.AppNotify{}
	impl.AppNotify.Init()
}

func (impl StatusNotify) NotifyFDEStatus(status string) {
	impl.SendDbusMessage(controller.AppNotifyRequestSimple{
		PackageName: "openfde",
		OpCode:      status,
	})
}

func main() {
	var mode, app, msg string
	var snavi ,return_directly, showlogo bool
	if mode, app, msg, snavi, return_directly, showlogo = parseArgs(); return_directly {
		return
	}
	logger.Logrotate()
	if showlogo {
		sessionType := os.Getenv("XDG_SESSION_TYPE")
		logger.Warn("showlogo", fmt.Sprintf(" XDG_SESSION_TYPE: %s", sessionType), nil)
		logo.SetUpgrading()
		go watchUpgradeEnd(sessionType)
		// 同步持有事件循环，保持 splash 进程存活；退出由 watchUpgradeEnd 负责。
		logo.ShowLogo(sessionType)
		return
	}

	exec.Command("fde_fs", "-s").Run()
	if len(msg) != 0 {
		err := tools.SendDbusMessage(msg)
		if err != nil {
			os.Exit(1)
			fmt.Println(err)
		}
		os.Exit(0)
	}
	var statusNotify StatusNotify
	statusNotify.Init()
	currentVersionRequest, debFile, _, err := conf.ReadUpdatePolicy()
	if err == nil {
		currentVersion, _ := conf.VersionCurrentRead()
		if currentVersion == currentVersionRequest || currentVersion == conf.FDE_VERSION_UNINSTALLED {
			logger.Info("version_check_passed", fmt.Sprintf("current version: %s, policy version: %s", currentVersion, currentVersionRequest))
			// 主进程先持占位锁：既防止并发升级，也避免 splash 在安装启动前误判安装已结束。
			lockFile, acquired, err := conf.AcquireUpgradeLock()
			if err != nil {
				logger.Error("acquire_upgrade_lock_failed", nil, err)
			} else if !acquired {
				logger.Info("update_process_already_running", nil)
				os.Exit(21) //21 means the update process is already running.
			} else {
				conf.ClearSplashReady()
				splashCmd := exec.Command("/usr/bin/fde_ctrl", "-show")
				splashCmd.SysProcAttr = &syscall.SysProcAttr{
					Setsid: true,
				}
				if err := splashCmd.Start(); err != nil {
					logger.Error("start_showlogo_failed", nil, err)
				} else {
					go func() {
						if err := splashCmd.Wait(); err != nil {
							logger.Error("wait_showlogo_failed", nil, err)
						}
					}()
					if !conf.WaitSplashReady(10 * time.Second) {
						logger.Warn("splash_ready_timeout", nil)
					}
					err := controller.ExecuteVersionUpdateScript(debFile, lockFile)
					if err != nil {
						logger.Error("execute_update_script_failed", "should start fde directly", err)
					} else {
						statusNotify.NotifyFDEStatus("upgrading")
						conf.UpdateRemove()
						// 锁 fd 已由安装 wrapper 继承，主进程直接退出让升级生效。
						os.Exit(20) //20 means updating process has been started
					}
				}
				// 升级未启动：释放占位锁，splash 的 watcher 会自动收起画面。
				lockFile.Close()
			}
		} else {
			logger.Warn("current_version_mismatch", fmt.Sprintf("current version: %s, request version: %s", currentVersion, currentVersionRequest))
		}
	} else {
		logger.Error("read_update_policy_failed", nil, err)
	}

	if DoCheckPidMax() {
		err := exec.Command("fde_fs", "-pwrite").Run()
		if err != nil {
			logger.Error("pwrite_in_main", nil, err)
		}
		if DoCheckPidMax() {
			os.Exit(errnoPidMaxOutOfLimit)
		}
		StartCheckPidMaxWorker()
	}
	homeDir, err := os.UserHomeDir()
	if err != nil {
		logger.Error("get_home_dir_failed", homeDir, err)
		os.Exit(1)
	}

	statusNotify.NotifyFDEStatus("start")
	defer statusNotify.NotifyFDEStatus("stop")

	configure, err := conf.Read()
	if err != nil {
		logger.Error("read_conf", nil, err)
		return
	}
	if emugl.IsEmugl() {
		//fde-render is the proxyof emugl on the host side
		err = emugl.StartFDERender()
		if err != nil {
			return
		}
	}
	ready, err := gpu.IsReady(windows_manager.FDEMode(mode))
	if err != nil {
		logger.Error("gpu_is_ready", nil, err)
		return
	}
	if !ready {
		logger.Warn("gpu_is_not_ready", nil)
		return
	}
	if snavi {
		logger.Info("start_navi", nil)
		navi.StartFdeNavi() // start desktop navi
	}
	mainCtx, mainCtxCancelFunc := context.WithCancel(context.Background())

	var cmds []*exec.Cmd
	cmdFs := exec.CommandContext(mainCtx, "fde_fs", "-m")
	err = cmdFs.Start()
	if err != nil {
		logger.Error("start_mount", nil, err)
		return
	}
	go func() {
		err := cmdFs.Wait()
		if err != nil {
			logger.Error("wait_fs", nil, err)
			mainCtxCancelFunc()
			return
		}
	}()

	//step 1 start windowsmanager
	var cmdWinMan *exec.Cmd
	var socketName string
	cmdWinMan, socketName, err = windows_manager.Start(mainCtx, mainCtxCancelFunc, windows_manager.FDEMode(mode))
	if err != nil {
		logger.Error("start_windows_manager", mode, err)
		return
	}
	logger.Info("start_windows_manager_mode", mode)
	if(windows_manager.FDEMode(mode) == windows_manager.DESKTOP_MODE_ENVIRONMENT){
		os.Setenv("XDG_SESSION_TYPE","wayland")
	}
	m, _ := conf.ReadModeConf()
	if !conf.IsFusingMode(m.Mode) {
		sessionType := os.Getenv("XDG_SESSION_TYPE")
		go logo.ShowLogo(sessionType)
	}
	if cmdWinMan != nil {
		cmds = append(cmds, cmdWinMan)
	}
	var droid fdedroid.Fdedroid
	droid = new(fdedroid.Waydroid)
	cmdSession, err := droid.Start(mainCtx, mainCtxCancelFunc, configure, socketName, windows_manager.FDEMode(mode))
	if err != nil {
		logger.Error("fdedroid_start", mode, err)
		killSonProcess(cmds)
		return
	}
	cmds = append(cmds, cmdSession)

	//scan app from linux
	engine := gin.New()
	engine.Use(middleware.LogHandler(), gin.Recovery())
	engine.Use(middleware.ErrHandler())
	controller.Setup(engine, app, configure,windows_manager.FDEMode(mode))
	go engine.Run("localhost:18080")

	if mainCtx.Err() == nil {
		select {
		case <-mainCtx.Done():
			{
				logger.Info("context_done", "exit due to unexpected canceled context")
				exitFde(configure, cmds, statusNotify.AppNotify)
				return
			}
		case action := <-process_chan.ProcessChan:
			{
				exitFde(configure, cmds, statusNotify.AppNotify)
				switch action {
				case process_chan.Restart:
					{
						logger.Info("restart", "exit due to some one send restart signal")
						var cmd *exec.Cmd
						if mode != string(windows_manager.DESKTOP_MODE_ENVIRONMENT) {
							cmdApp := exec.Command("/usr/bin/fde_utils", "restart")
							cmdApp.SysProcAttr = &syscall.SysProcAttr{
								Setsid: true,
							}
							cmdApp.Start()
							go func() {
								cmdApp.Wait()
							}()
						} else {
							cmd = exec.Command("reboot")
							err = cmd.Run()
							if err != nil {
								logger.Error("restart_failed", nil, err)
							}
						}
						return
					}
				case process_chan.Logout, process_chan.Unexpected:
					{
						// logout
						if action == process_chan.Unexpected {
							logger.Info("unexpected_exit", "pid max is out of limit 65535")
							os.Exit(10)
						} else {
							logger.Info("logout", "exit due to some one send logout signal")
						}
						return
					}
				case process_chan.Poweroff:
					{
						// poweroff
						logger.Info("power_off", "exit due to some one send poweroff signal")
						var cmd *exec.Cmd
						if mode != string(windows_manager.DESKTOP_MODE_ENVIRONMENT) {
							cmd = exec.Command("fde_utils", "stop")
						} else {
							cmd = exec.Command("shutdown", "-h", "now")
						}
						err = cmd.Run()
						if err != nil {
							logger.Error("shutdown_failed", nil, err)
						}
						return
					}
				}
			}
		}
	} else {
		logger.Error("main_ctx_error", nil, mainCtx.Err())
	}
}
func exitFde(configure conf.Configure, cmds []*exec.Cmd, appNotify *controller.AppNotify) {
	if appNotify != nil {
		simpleRequest := controller.AppNotifyRequestSimple{
			PackageName: "openfde",
			OpCode:      "stop",
		}
		appNotify.SendDbusMessage(simpleRequest)
	}
	controller.FsFusingExit()
	err := exec.Command("fde_fs", "-u").Run()
	if err != nil {
		logger.Error("umount_in_main", nil, err)
	}
	killSonProcess(cmds)
	fdedroid.StopWaydroidContainer(context.Background())
}

func killSonProcess(cmds []*exec.Cmd) {
	for index := range cmds {
		logger.Info("kill_son_process", index)
		cmds[index].Process.Kill()
		// cmds[index].Process.Wait()
	}
}

const upgradeSplashMaxLifetime = 30 * time.Minute

// watchUpgradeEnd 监视升级锁，安装进程退出（含崩溃、SIGKILL、OOM）时内核会释放锁，
// splash 抢到锁或达到最长展示时间后主动收起画面并退出，不依赖安装方正常收尾。
func watchUpgradeEnd(sessionType string) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	timeout := time.NewTimer(upgradeSplashMaxLifetime)
	defer timeout.Stop()
	lockPath := conf.UpgradeLockPath()
	for {
		select {
		case <-ticker.C:
			f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0666)
			if err != nil {
				logger.Warn("open_upgrade_lock_failed", nil, err)
				continue
			}
			err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
			f.Close()
			if err == nil {
				logger.Info("upgrade_install_finished", nil)
				logo.DismissLogo(sessionType)
				os.Exit(0)
			}
			if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EAGAIN) {
				logger.Warn("flock_upgrade_lock_failed", nil, err)
			}
		case <-timeout.C:
			logger.Warn("upgrade_splash_timeout", fmt.Sprintf("max lifetime %v reached", upgradeSplashMaxLifetime))
			logo.DismissLogo(sessionType)
			os.Exit(0)
		}
	}
}
