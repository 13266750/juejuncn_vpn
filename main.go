package main

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"

	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/host"
	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

//go:embed all:frontend/dist
var assets embed.FS

const title = "juejuncn VPN"

// On Windows Wails returns an internal cfd.ErrorCancelled sentinel that
// callers cannot import. Match only its exact message at the dialog boundary.
// The coordinator treats an empty selection without an error as cancellation.
func archiveDialogResult(path string, err error) (string, error) {
	if runtime.GOOS == "windows" && path == "" && err != nil && err.Error() == "cancelled by user" {
		return "", nil
	}
	return path, err
}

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
	var service *host.ManagedService
	requestExit := func() {
		if service == nil || host.CloseDesktop(service) != nil {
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
	var registry *corestore.Registry
	// The current release providers only describe Windows x64 binaries.
	if runtime.GOOS == "windows" && runtime.GOARCH == "amd64" {
		if manager, p := corestore.NewForExecutable(); p.Code == "" {
			registry = manager.Managed()
		}
	}
	chooseArchive := func(ctx context.Context, action string) (string, error) {
		w := window.Load()
		if w == nil || ctx.Err() != nil {
			return "", local.ErrUnavailable
		}
		switch action {
		case "restore":
			return archiveDialogResult(app.Dialog.OpenFile().AttachToWindow(w).AddFilter("托管备份", "*.jvbackup").PromptForSingleSelection())
		case "backup":
			return archiveDialogResult(app.Dialog.SaveFile().AttachToWindow(w).SetFilename("backup.jvbackup").AddFilter("托管备份", "*.jvbackup").PromptForSingleSelection())
		case "diagnostics":
			return archiveDialogResult(app.Dialog.SaveFile().AttachToWindow(w).SetFilename("diagnostics.json").AddFilter("诊断摘要", "*.json").PromptForSingleSelection())
		default:
			return "", local.ErrUnsafe
		}
	}
	coordinator, problem := host.OpenManaged(dirs, registry, host.ManagedOptions{
		ChooseArchive: chooseArchive, UDPAvailable: host.LocalUDPAvailable(), Fetch: host.FetchSubscription,
	})
	switch problem.Code {
	case "":
	case "busy":
		return local.ErrLocked
	case "unsafe_path":
		return local.ErrUnsafe
	default:
		return local.ErrUnavailable
	}
	defer coordinator.Close()
	if err := local.EnsurePrivateDir(dirs.UI); err != nil {
		return err
	}
	service = host.NewManagedService(coordinator, func() {
		allowQuit.Store(true)
		app.Quit()
	})
	app.RegisterService(application.NewService(service))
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
