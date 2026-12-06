package main

import (
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"myscreen/internal/audio"
	"myscreen/internal/desktop"
	"myscreen/internal/domain"
	"myscreen/internal/startup"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"myscreen/internal/win32"
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed frontend/public/app.ico
var icon []byte

//go:embed frontend/public/app-white.ico
var whiteIcon []byte

// Set only by the adopted product build. Validation builds remain explicit mock.
var adoptedBuild string

const productName = "MyScreen"

type Request struct {
	SinceVersion  *uint64               `json:"sinceVersion,omitempty"`
	SolarLocation *domain.SolarLocation `json:",omitempty"`
	Action        string
	Id            string
	Value         *float64
	Settings      map[string]any
	TraceID       string `json:"-"`
}
type Message struct {
	Id      string
	Request Request
}
type Reply struct {
	Id       string
	Snapshot any    `json:",omitempty"`
	Error    string `json:",omitempty"`
}
type Host struct {
	app                  *application.App
	window               *application.WebviewWindow
	mode                 string
	dev                  bool
	inspect              bool
	production           bool
	mu                   sync.Mutex
	opened               time.Time
	serial               int
	panelReady           bool
	creatingPanel        bool
	cancelPanelCreation  bool
	panelRevealFallback  *time.Timer
	shortcutClosePending bool
	logfile              *os.File
	dispatch             *dispatcher
}

type startupTiming struct {
	configMs, hardwareInitMs, audioDesktopMs, windowShortcutMs int64
}

// Reserve startup registration ahead of publishing the dispatcher, so settings
// saves cannot race a stale launch preference into the registry.
var startupRegistrationMu sync.Mutex

type startupCheckTask struct {
	mu      sync.Mutex
	started bool
	stopped bool
	done    chan struct{}
}

func (t *startupCheckTask) startAfter(initialize func() (func(), error)) (bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stopped || t.started {
		return false, nil
	}
	t.started = true
	startupRegistrationMu.Lock()
	async := false
	defer func() {
		if !async {
			startupRegistrationMu.Unlock()
		}
	}()
	check, err := initialize()
	if err != nil || check == nil {
		return err == nil, err
	}
	t.done = make(chan struct{})
	async = true
	go func(done chan struct{}) {
		defer close(done)
		defer startupRegistrationMu.Unlock()
		check()
	}(t.done)
	return true, nil
}

func (t *startupCheckTask) stop() {
	t.mu.Lock()
	t.stopped = true
	done := t.done
	t.mu.Unlock()
	if done != nil {
		<-done
	}
}

func main() {
	startupStart := time.Now()
	win32.EnableDPI()
	defaultMode := "mock"
	productBuild := adoptedBuild == "true"
	if productBuild {
		defaultMode = "native"
	}
	mode := flag.String("mode", defaultMode, "mock | native")
	background := flag.Bool("background", false, "Start tray without creating WebView")
	panelOnly := flag.Bool("panel-only", false, "Mock UI host: exit when panel closes")
	command := flag.String("command", "open", "Second-instance command: open | close | quit")
	dev := flag.Bool("dev", false, "Use explicit development server at 127.0.0.1:5183")
	writes := flag.Bool("hardware", productBuild, "Enable native brightness writes after safe exclusive takeover")
	production := flag.Bool("production", productBuild, "Use the adopted Go profile and product exit/startup behavior; requires native hardware mode")
	probe := flag.Bool("probe", false, "Read-only Go hardware probe, no Wails window")
	check := flag.Bool("hardware-check", false, "Exclusive native hardware acceptance; refuses running C# core")
	audioCheck := flag.Bool("audio-check", false, "Explicit silent test-owned audio session acceptance; no system/app volume writes")
	desktopCheck := flag.Bool("desktop-check", false, "Explicit native hook, feedback, mask and shell OSD validation")
	audioValidation := flag.Bool("audio-validation", false, "Explicit own multi-session and reversible system audio validation")
	inspect := flag.Int("inspect-port", 0, "Explicit local WebView2 debugging port for UI acceptance only")
	call := flag.String("call", "", "Send one allowlisted JSON request to the local authenticated IPC")
	flag.Parse()
	if *production && (*mode != "native" || !*writes || *dev || *panelOnly) {
		log.Fatal("--production requires --mode native --hardware, without dev/panel-only")
	}
	if *desktopCheck || *audioValidation {
		var validationErr error
		if *desktopCheck {
			validationErr = desktop.ValidationCheck(os.Stdout)
		} else {
			validationErr = audio.ValidationCheck(os.Stdout)
		}
		if validationErr != nil {
			fmt.Fprintln(os.Stderr, validationErr)
			os.Exit(1)
		}
		return
	}
	if *audioCheck {
		runAudioCheck()
		return
	}
	if *call != "" {
		if err := nativeCall(*mode, *call); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *probe {
		runProbe()
		return
	}
	if *check {
		runHardwareCheck()
		return
	}
	if *mode != "mock" && *mode != "native" {
		log.Fatal("Unknown mode")
	}
	if *panelOnly && (*background || *mode == "native") {
		log.Fatal("--panel-only requires mock without --background")
	}
	if *command != "open" && *command != "close" && *command != "quit" {
		log.Fatal("Unknown host command")
	}
	if os.Getenv("LOCALAPPDATA") == "" {
		log.Fatal("LOCALAPPDATA is not set")
	}
	root := profilePath(*production)
	var backend *Backend
	var ipc *ipcServer
	var startupCheck startupCheckTask
	host := &Host{mode: *mode, dev: *dev, inspect: *inspect != 0, production: *production}
	appName := productName + " Dev"
	if *production {
		appName = productName
	}
	browserArgs := []string{}
	if *inspect != 0 {
		if *inspect < 1024 || *inspect > 65535 {
			log.Fatal("Invalid inspect port")
		}
		browserArgs = []string{fmt.Sprintf("--remote-debugging-port=%d", *inspect), "--remote-debugging-address=127.0.0.1"}
	}
	content, _ := fs.Sub(assets, "frontend/dist")
	bundled := application.BundledAssetFileServer(content)
	var handler http.Handler = bundled
	if *dev {
		target, _ := url.Parse("http://127.0.0.1:5183")
		proxy := httputil.NewSingleHostReverseProxy(target)
		handler = http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/wails/") {
				bundled.ServeHTTP(rw, r)
			} else {
				proxy.ServeHTTP(rw, r)
			}
		})
	}
	host.app = application.New(application.Options{
		Name: appName, Description: "Windows display controller",
		Assets:  application.AssetOptions{Handler: handler, DisableLogging: true},
		Windows: application.WindowsOptions{WndClass: trayWindowClass, DisableQuitOnLastWindowClosed: !*panelOnly, WebviewUserDataPath: filepath.Join(root, "WebView2", *mode), AdditionalBrowserArgs: browserArgs, WndProcInterceptor: fixedRatioInterceptor},
		// Share the instance lock with older builds during upgrades.
		SingleInstance: &application.SingleInstanceOptions{UniqueID: "MonitorsFocus.Go." + *mode, OnSecondInstanceLaunch: func(data application.SecondInstanceData) {
			action := "open"
			for i, arg := range data.Args {
				if arg == "--command" && i+1 < len(data.Args) {
					action = data.Args[i+1]
				}
				if strings.HasPrefix(arg, "--command=") {
					action = strings.TrimPrefix(arg, "--command=")
				}
			}
			host.control(action)
		}},
		RawMessageHandler: host.receive,
		OnShutdown: func() {
			startupCheck.stop()
			if ipc != nil {
				ipc.close()
			}
			if host.dispatch != nil {
				host.dispatch.close()
			}
			if backend != nil {
				if err := backend.Close(); err != nil {
					host.record("cleanup-error", map[string]any{"error": err.Error()})
				}
			}
			host.record("shutdown", nil)
		},
	})
	host.app.SetIcon(icon)
	if !*panelOnly {
		tray := host.app.SystemTray.New().SetIcon(nativeTrayIcon())
		tray.SetTooltip(appName)
		menu := host.app.NewMenu()
		openLabel, closeLabel, exitLabel := "打开实验面板 · "+*mode, "关闭实验面板", "退出实验（保留现用程序）"
		if *production {
			openLabel, closeLabel, exitLabel = "打开 "+productName, "关闭面板", "退出 "+productName
		}
		menu.Add(openLabel).OnClick(func(*application.Context) { host.open() })
		menu.Add(closeLabel).OnClick(func(*application.Context) { host.control("close") })
		menu.Add("暂停 / 恢复专注").OnClick(func(*application.Context) {
			if host.dispatch != nil {
				host.dispatch.enqueue(Request{Action: "pause"}, fmt.Sprintf("tray-%d", time.Now().UnixNano()), func(reply Reply) {
					if reply.Error != "" {
						host.record("tray-error", map[string]any{"error": reply.Error})
					}
				})
			}
		})
		menu.AddSeparator()
		menu.Add(exitLabel).OnClick(func(*application.Context) { host.app.Quit() })
		tray.SetMenu(menu)
		tray.OnClick(host.open)
	}
	host.app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		// Single-instance forwarding is resolved before any backend or hardware opens.
		if *command != "open" {
			host.app.Quit()
			return
		}
		ready, initErr := startupCheck.startAfter(func() (func(), error) {
			configStart := time.Now()
			if err := prepareProfile(root, legacyProfilePath(*production)); err != nil {
				log.Print(err)
				return nil, err
			}
			timing := startupTiming{configMs: time.Since(configStart).Milliseconds()}
			file, err := os.OpenFile(filepath.Join(root, "host-"+*mode+".jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
			if err != nil {
				log.Print(err)
				return nil, err
			}
			host.mu.Lock()
			host.logfile = file
			host.mu.Unlock()
			backendStart := time.Now()
			backend, err = NewBackend(*mode, *writes, root)
			if err != nil {
				host.record("startup-failed", map[string]any{"error": err.Error()})
				return nil, err
			}
			if backend.native != nil {
				timing.configMs += backend.native.startupTiming.configMs
				timing.hardwareInitMs = backend.native.startupTiming.hardwareInitMs
				timing.audioDesktopMs = backend.native.startupTiming.audioDesktopMs
				backend.native.SetTrace(host.record)
				backend.native.notify = func(message string) {
					application.InvokeAsync(func() {
						noticeErr := showTrayWarning(message)
						host.record("tray-notice", map[string]any{"accepted": noticeErr == nil, "message": message, "error": errorText(noticeErr)})
						if noticeErr != nil {
							x, y := win32.CursorPosition()
							backend.native.desktop.ShowFeedback(desktop.Feedback{Label: "应用音量", Value: "请先播放音频", HideProgress: true, X: x, Y: y})
						}
					})
				}
				backend.native.production = *production
				if *production && !*panelOnly {
					shortcutStart := time.Now()
					backend.native.togglePanel = host.togglePanel
					if err := backend.native.configureWindowShortcut(backend.native.settings.WindowShortcut); err != nil {
						host.record("window-shortcut-error", map[string]any{"error": err.Error()})
						backend.native.warning = "窗口快捷键启用失败：" + err.Error()
						backend.native.publishSnapshot(time.Now()) // Not exposed to the dispatcher yet.
					}
					timing.windowShortcutMs = time.Since(shortcutStart).Milliseconds()
				}
			} else {
				timing.configMs += time.Since(backendStart).Milliseconds()
			}
			launchOnStartup := backend.native != nil && backend.native.settings.LaunchOnStartup
			// IPC can receive requests as soon as its listener starts. Don't let a
			// startup-setting save acquire the backend mutex before Start returns.
			dispatchReady := make(chan struct{})
			dispatchOK := false
			defer close(dispatchReady)
			host.dispatch = newDispatcher(func(r Request) (any, error) {
				<-dispatchReady
				if !dispatchOK {
					return nil, fmt.Errorf("核心初始化未完成")
				}
				return backend.Request(r)
			}, host.record, backend.native != nil)
			ipc, err = host.serveIPC()
			if err != nil {
				host.record("ipc-failed", map[string]any{"error": err.Error()})
				return nil, err
			}
			if backend.native != nil {
				backend.native.Start()
			}
			dispatchOK = true
			host.record("started", map[string]any{
				"pid": os.Getpid(), "mode": *mode, "dev": *dev,
				"configMs": timing.configMs, "hardwareInitMs": timing.hardwareInitMs,
				"audioDesktopMs": timing.audioDesktopMs, "windowShortcutMs": timing.windowShortcutMs,
				"totalReadyMs": time.Since(startupStart).Milliseconds(),
			})
			if backend.native == nil || !*production {
				return nil, nil
			}
			return func() {
				checkStart := time.Now()
				executable, startupErr := os.Executable()
				if startupErr == nil {
					startupErr = startup.Configure(executable, launchOnStartup)
				}
				fields := map[string]any{"startupCheckMs": time.Since(checkStart).Milliseconds()}
				if startupErr != nil {
					fields["error"] = startupErr.Error()
					host.record("startup-registration-failed", fields)
					// Do not block on the UI thread, which drains this task on exit.
					application.InvokeAsync(host.app.Quit)
					return
				}
				host.record("startup-registration-checked", fields)
			}, nil
		})
		if initErr != nil {
			host.app.Quit()
			return
		}
		if ready && !*background && host.app.Context().Err() == nil {
			host.open()
		}
	})
	if err := host.app.Run(); err != nil {
		log.Print(err)
	}
	startupCheck.stop()
	host.mu.Lock()
	if host.logfile != nil {
		_ = host.logfile.Close()
	}
	host.mu.Unlock()
}

func (h *Host) record(event string, fields map[string]any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.logfile == nil {
		return
	}
	if fields == nil {
		fields = map[string]any{}
	}
	fields["event"] = event
	fields["at"] = time.Now().Format(time.RFC3339Nano)
	data, _ := json.Marshal(fields)
	h.logfile.Write(append(data, '\n'))
}
func (h *Host) control(action string) {
	switch action {
	case "open":
		h.open()
	case "close":
		application.InvokeSync(func() {
			if h.creatingPanel {
				h.cancelPanelCreation = true
			} else if h.window != nil {
				h.window.Close()
			}
		})
	case "quit":
		h.app.Quit()
	}
}
func (h *Host) togglePanel() {
	application.InvokeAsync(func() {
		if h.creatingPanel {
			h.cancelPanelCreation = !h.cancelPanelCreation
			return
		}
		w := h.window
		if w == nil || w.IsMinimised() {
			h.record("window-shortcut-open", nil)
			h.open()
		} else if h.panelReady {
			h.record("window-shortcut-close-request", nil)
			h.shortcutClosePending = true
			w.ExecJS("window.dispatchEvent(new Event('myscreen-close-panel'))")
		} else {
			w.Close()
		}
	})
}

func (h *Host) open() {
	requestedAt := time.Now()
	application.InvokeSync(func() {
		if h.creatingPanel {
			h.cancelPanelCreation = false
			return
		}
		if h.window != nil {
			if h.window.IsMinimised() {
				h.window.Restore()
			}
			// Repeated open requests must not expose the hidden loading window.
			if h.window.IsVisible() {
				h.window.Focus()
			}
			return
		}
		h.opened = requestedAt
		h.panelReady = false
		h.shortcutClosePending = false
		h.serial++
		serial := h.serial
		url := "/?language=zh-CN"
		title := productName + " · Dev · " + h.mode
		if h.production {
			title = productName
		}
		// WebView2 pumps Windows messages while creating its controller.
		h.creatingPanel = true
		h.cancelPanelCreation = false
		w := h.app.Window.NewWithOptions(application.WebviewWindowOptions{Name: fmt.Sprintf("panel-%d", serial), Title: title, Width: panelClientWide, Height: panelClientHigh, URL: url, Hidden: true, Frameless: true, DisableResize: false, DevToolsEnabled: h.dev || h.inspect, BackgroundColour: application.NewRGB(7, 21, 43), Windows: application.WindowsWindow{NonClientRegionSupport: true}})
		windowCreatedMs := time.Since(requestedAt).Milliseconds()
		h.creatingPanel = false
		h.window = w
		setFixedRatioWindow(uintptr(w.NativeWindow()))
		w.RegisterHook(events.Common.WindowClosing, func(*application.WindowEvent) {
			application.InvokeSync(func() {
				clearFixedRatioWindow(uintptr(w.NativeWindow()))
				if h.window == w {
					h.stopPanelRevealFallback()
					h.window = nil
				}
				h.record("window-closed", map[string]any{"serial": serial})
			})
		})
		w.OnWindowEvent(events.Common.WindowRuntimeReady, func(*application.WindowEvent) {
			readyMs := time.Since(requestedAt).Milliseconds()
			application.InvokeAsync(func() {
				if h.window == w {
					h.record("runtime-ready", map[string]any{"serial": serial, "elapsedMs": readyMs, "runtimeReadyMs": readyMs})
				}
			})
		})
		// Maximising and Windows snapping bypass WM_SIZING; return to the
		// one-window 16:9 stage after those system transitions finish.
		w.OnWindowEvent(events.Windows.WindowDidResize, func(*application.WindowEvent) {
			application.InvokeAsync(func() {
				if !isFixedRatioWindow(uintptr(w.NativeWindow())) || w.IsMinimised() {
					return
				}
				hwnd := uintptr(w.NativeWindow())
				if w.IsMaximised() {
					w.Restore()
				}
				frameX, frameY := windowFrame(hwnd)
				_, _, _, _, clientWidth, clientHeight := windowMetrics(hwnd, frameX, frameY)
				// Keep user resizing when its client area is already 16:9.
				if clientWidth > 0 && clientHeight > 0 && absRatioError(clientWidth, clientHeight) <= 16 {
					return
				}
				// Restore the single 16:9 stage after a snap, maximise or resize.
				applyFixedRatioSize(hwnd, panelClientWide, panelClientHigh)
				w.Center()
			})
		})
		h.record("window-created", map[string]any{"serial": serial, "windowCreatedMs": windowCreatedMs})
		if h.cancelPanelCreation {
			w.Close()
			return
		}
		h.panelRevealFallback = time.AfterFunc(2*time.Second, func() {
			application.InvokeAsync(func() {
				if h.window == w && !h.panelReady {
					h.revealPanel(w)
				}
			})
		})
	})
}

func (h *Host) stopPanelRevealFallback() {
	if h.panelRevealFallback != nil {
		h.panelRevealFallback.Stop()
		h.panelRevealFallback = nil
	}
}

// Only called on the UI thread, for the current window.
func (h *Host) revealPanel(w *application.WebviewWindow) {
	h.stopPanelRevealFallback()
	if w.IsVisible() {
		return
	}
	hwnd := uintptr(w.NativeWindow())
	if hwnd == 0 {
		return
	}
	if err := setPanelIcon(hwnd); err != nil {
		h.record("window-icon-error", map[string]any{"error": err.Error()})
	}
	applyFixedRatioSize(hwnd, panelClientWide, panelClientHigh)
	// STARTUPINFO can override the first ShowWindow with SW_HIDE for a tray launch.
	w.Show()
	if !w.IsVisible() {
		w.Show()
	}
	w.Focus()
	shownMs := time.Since(h.opened).Milliseconds()
	h.record("panel-shown", map[string]any{"serial": h.serial, "elapsedMs": shownMs, "panelShownMs": shownMs, "uiReady": h.panelReady, "visible": w.IsVisible()})
}

func (h *Host) receive(w application.Window, message string, origin *application.OriginInfo) {
	expected := "http://wails.localhost"
	// Windows 3.1.0 supplies full URLs and leaves IsMainFrame unset. Validate both
	// authoritative URLs, require equality, and forbid all frames through CSP.
	if origin == nil || !trustedURL(origin.Origin, expected) || !trustedURL(origin.TopOrigin, expected) || origin.Origin != origin.TopOrigin {
		h.record("origin-rejected", map[string]any{"origin": origin})
		return
	}
	var msg Message
	if len(message) > 1<<20 || json.Unmarshal([]byte(message), &msg) != nil || len(msg.Id) > 80 || msg.Id == "" {
		return
	}
	switch msg.Request.Action {
	case "window-minimise", "window-maximise", "window-close", "window-shortcut-close", "window-shortcut-cancel":
		application.InvokeAsync(func() {
			switch msg.Request.Action {
			case "window-minimise":
				w.Minimise()
			case "window-maximise":
				// A 16:9 stage has no separate maximised layout. Keep the
				// button useful by returning a moved/resized window to centre.
				if w.IsMaximised() {
					w.Restore()
				}
				applyFixedRatioSize(uintptr(w.NativeWindow()), panelClientWide, panelClientHigh)
				w.Center()
			case "window-close":
				// ESC may have waited for autosave or the UI queue. Never close a
				// different (or replaced) panel after the foreground has changed.
				if h.window == w && panelIsForeground(uintptr(w.NativeWindow())) {
					w.Close()
				}
			case "window-shortcut-close", "window-shortcut-cancel":
				if h.window == w && h.shortcutClosePending {
					h.shortcutClosePending = false
					if msg.Request.Action == "window-shortcut-close" {
						w.Close()
					}
				}
			}
		})
		return
	case "window":
		// Both pages now share a fixed 16:9 window; recentre on page changes.
		application.InvokeAsync(func() { w.Center() })
		return
	case "ui-ready":
		readyAt := time.Now()
		application.InvokeAsync(func() {
			if h.window == w && !h.panelReady {
				h.panelReady = true
				h.revealPanel(h.window)
				readyMs := readyAt.Sub(h.opened).Milliseconds()
				h.record("ui-ready", map[string]any{"serial": h.serial, "elapsedMs": readyMs, "uiReadyMs": readyMs})
			}
		})
		return
	case "ui-trace":
		h.record("ui-complete", map[string]any{"traceId": msg.Id, "action": msg.Request.Id, "elapsedMs": msg.Request.Value})
		return
	}
	h.record("ui-received", map[string]any{"traceId": msg.Id, "action": msg.Request.Action, "deviceId": msg.Request.Id})
	send := func(reply Reply) {
		data, _ := json.Marshal(reply)
		// Shutdown hooks run on Wails' UI thread: never block the dispatcher on it.
		application.InvokeAsync(func() {
			w.ExecJS("window.dispatchEvent(new CustomEvent('myscreen-reply',{detail:" + string(data) + "}))")
		})
	}
	if h.dispatch == nil {
		send(Reply{Id: msg.Id, Error: "控制核心尚未就绪"})
		return
	}
	if err := h.dispatch.enqueue(msg.Request, msg.Id, send); err != nil {
		send(Reply{Id: msg.Id, Error: err.Error()})
	}
}

func trustedURL(raw, expected string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.User == nil && u.Scheme+"://"+u.Host == expected
}
