package main

import (
	"embed"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"

	"github.com/13266750/juejuncn_vpn/internal/host"
	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

//go:embed all:frontend/dist
var assets embed.FS

const title = "juejuncn VPN"

func main() {
	if err := run(); err != nil && !errors.Is(err, local.ErrLocked) {
		message := "桌面窗口无法启动，请检查本机的窗口运行环境。"
		if errors.Is(err, local.ErrUnavailable) || errors.Is(err, local.ErrUnsafe) {
			message = "无法安全访问本地状态目录。请检查当前账户和目录权限后重试。"
		}
		showStartupError(message)
		os.Exit(1)
	}
}

func run() error {
	dirs, id, err := desktopRoots()
	if err != nil {
		return err
	}
	files, err := fs.Sub(assets, "frontend/dist")
	if err != nil {
		return err
	}
	var window atomic.Pointer[application.WebviewWindow]
	var service *host.Service
	var allowQuit atomic.Bool
	activate := func() {
		if w := window.Load(); w != nil {
			w.Show()
			if w.IsMinimised() {
				w.UnMinimise()
			}
			w.Focus()
		}
	}
	requestExit := func() {
		if p := service.Exit(); p.Code != "" {
			activate()
		}
	}
	// Wails handles second-launch notification before any new window is shown.
	// Ignore all arguments and working directories. Only activate the first UI.
	app := application.New(application.Options{
		Name:    title,
		Logger:  slog.New(slog.DiscardHandler),
		Assets:  application.AssetOptions{Handler: http.FileServerFS(files), DisableLogging: true},
		Windows: application.WindowsOptions{WebviewUserDataPath: filepath.Join(dirs.UI, "WebView2")},
		Linux:   application.LinuxOptions{ApplicationID: id, ProgramName: "juejuncn_vpn"},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID:               id,
			OnSecondInstanceLaunch: func(application.SecondInstanceData) { activate() },
		},
		ShouldQuit: func() bool {
			if allowQuit.Load() {
				return true
			}
			go requestExit()
			return false
		},
	})
	service, err = host.Open(dirs, host.Desktop{
		Pick: func() (string, error) {
			return app.Dialog.OpenFile().AttachToWindow(window.Load()).SetTitle("选择完整安装中的 Throne 主程序").
				CanChooseFiles(true).CanChooseDirectories(false).TreatsFilePackagesAsDirectories(true).PromptForSingleSelection()
		},
		SaveBackup: func() (string, error) {
			return app.Dialog.SaveFile().AttachToWindow(window.Load()).SetMessage("请选择新的备份文件名，妥善保管敏感归档。").
				SetFilename("Throne.thrbackup").AddFilter("Throne 备份", "*.thrbackup").PromptForSingleSelection()
		},
		OpenRestore: func() (string, error) {
			return app.Dialog.OpenFile().AttachToWindow(window.Load()).SetTitle("选择可信的 Throne 备份").
				CanChooseFiles(true).CanChooseDirectories(false).ResolvesAliases(false).
				AddFilter("Throne 备份", "*.thrbackup").PromptForSingleSelection()
		},
		Quit: func() { allowQuit.Store(true); app.Quit() },
	})
	// The independent local lock is authoritative even if native IPC is unavailable.
	if err != nil {
		return err
	}
	app.RegisterService(application.NewService(service))
	managed := host.NewManagedService(service, host.ManagedOptions{})
	app.RegisterService(application.NewService(managed))
	w := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name: "main", Title: title, URL: "/", Width: 1080, Height: 780, MinWidth: 380, MinHeight: 520,
		DefaultContextMenuDisabled: true, ZoomControlEnabled: true,
	})
	window.Store(w)
	w.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		if !allowQuit.Load() {
			e.Cancel()
			go requestExit()
		}
	})
	return app.Run()
}
