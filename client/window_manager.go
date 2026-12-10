package main

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/egoist/mygo"
)

const devToolsShortcut = "Ctrl+Shift+I"

type windowSize struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

type windowPosition struct {
	X int `json:"x"`
	Y int `json:"y"`
}

// WindowManager 负责管理主窗口、子窗口及其位置/尺寸持久化和开发者快捷键
type WindowManager struct {
	mu                 sync.Mutex
	mainWindow         *mygo.Window
	childWindows       map[string]*mygo.Window
	preloadScript      string
	shortcutRegistered bool
	stateStoreOnce     sync.Once
	mainSnapshot       mainWindowSnapshot
}

// NewWindowManager 创建窗口管理器实例
func NewWindowManager(preloadScript string) *WindowManager {
	return &WindowManager{
		childWindows:  make(map[string]*mygo.Window),
		preloadScript: preloadScript,
	}
}

// SetPreloadScript 更新后续创建窗口所使用的预加载脚本
func (wm *WindowManager) SetPreloadScript(script string) {
	wm.mu.Lock()
	wm.preloadScript = script
	wm.mu.Unlock()
}

func (wm *WindowManager) getPreloadScript() string {
	wm.mu.Lock()
	defer wm.mu.Unlock()
	return wm.preloadScript
}

// normalizeChildWindowURL 将 WebView2 的 http://mygo.localhost 地址还原为 mygo://localhost，确保子窗口仍受信任
func normalizeChildWindowURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	if strings.EqualFold(u.Scheme, "http") && strings.EqualFold(u.Host, "mygo.localhost") {
		u.Scheme = "mygo"
		u.Host = "localhost"
		return u.String()
	}
	return rawURL
}

// CreateMainWindow 创建或聚焦主窗口
func (wm *WindowManager) CreateMainWindow() *mygo.Window {
	wm.mu.Lock()
	if wm.mainWindow != nil && !wm.mainWindow.IsDestroyed() {
		win := wm.mainWindow
		wm.mu.Unlock()
		if win.IsMinimized() {
			win.Restore()
		}
		win.Focus()
		return win
	}
	wm.mu.Unlock()

	wm.ensureMainWindowStateStore()

	opts := mygo.WindowOptions{
		Title:           mygo.App.Name(),
		URL:             "/",
		Width:           mainWindowDefaultWidth,
		Height:          mainWindowDefaultHeight,
		StateKey:        mainWindowStateKey,
		BackgroundColor: "light-dark(#ffffff, #18181c)",
		Page: mygo.PageOptions{
			PreloadScript: wm.getPreloadScript(),
			DevTools:      mygo.DevToolsEnabled,
		},
	}
	if runtime.GOOS == "windows" {
		opts.TitleBarStyle = mygo.TitleBarHidden
		opts.TitleBarHeight = mainWindowTitleBarHeight
	}

	win := mygo.NewWindow(opts)

	wm.mu.Lock()
	wm.mainWindow = win
	wm.mu.Unlock()

	wm.initMainWindowTracker(win)

	win.OnMaximize(func() {
		wm.onMainWindowMaximize(win)
	})
	win.OnUnmaximize(func() {
		wm.onMainWindowUnmaximize()
	})
	win.OnMinimize(func() {
		wm.onMainWindowMinimize()
	})
	win.OnRestore(func() {
		wm.onMainWindowRestore(win)
	})
	win.OnMove(func() {
		wm.onMainWindowGeometryChange(win)
	})
	win.OnResize(func() {
		wm.onMainWindowGeometryChange(win)
	})
	win.OnClose(func(_ *mygo.CloseEvent) {
		wm.onMainWindowClose(win)
	})
	win.OnFocus(func() {
		wm.registerDevToolsShortcut()
	})
	win.OnBlur(func() {
		wm.unregisterDevToolsShortcut()
	})
	win.OnClosed(func() {
		wm.unregisterDevToolsShortcut()
		wm.CloseAllChildWindows()
		wm.mu.Lock()
		if wm.mainWindow == win {
			wm.mainWindow = nil
		}
		wm.mu.Unlock()
	})

	return win
}

func (wm *WindowManager) ensureMainWindowStateStore() {
	wm.stateStoreOnce.Do(func() {
		mygo.App.SetWindowStateStore(newMainWindowStateStore(wm.getMainWindowSnapshot))
	})
}

func (wm *WindowManager) getMainWindowSnapshot() mainWindowSnapshot {
	wm.mu.Lock()
	defer wm.mu.Unlock()
	return wm.mainSnapshot
}

func (wm *WindowManager) initMainWindowTracker(win *mygo.Window) {
	if win == nil || win.IsDestroyed() {
		return
	}
	if win.IsMinimized() {
		wm.mu.Lock()
		wm.mainSnapshot = mainWindowSnapshot{minimized: true}
		wm.mu.Unlock()
		return
	}
	wm.captureVisibleMainWindowSnapshot(win)
}

func (wm *WindowManager) captureVisibleMainWindowSnapshot(win *mygo.Window) {
	isMax := win.IsMaximized()
	var (
		disp     mygo.Display
		hasDisp  bool
		displays []mygo.Display
	)
	if isMax {
		displays = mygo.Screen.Displays()
		disp = mygo.Screen.DisplayMatching(win.Bounds())
		hasDisp = disp.WorkArea.Width > 0 && disp.WorkArea.Height > 0
	}

	wm.mu.Lock()
	wm.mainSnapshot = mainWindowSnapshot{
		minimized:           false,
		lastMaximized:       isMax,
		hasMaximizedDisplay: hasDisp,
		maximizedDisplay:    disp,
		displays:            displays,
	}
	wm.mu.Unlock()
}

func (wm *WindowManager) onMainWindowMaximize(win *mygo.Window) {
	if win == nil || win.IsDestroyed() || win.IsMinimized() {
		return
	}
	wm.captureVisibleMainWindowSnapshot(win)
}

func (wm *WindowManager) onMainWindowUnmaximize() {
	wm.mu.Lock()
	wm.mainSnapshot = mainWindowSnapshot{
		minimized:     false,
		lastMaximized: false,
	}
	wm.mu.Unlock()
}

func (wm *WindowManager) onMainWindowMinimize() {
	wm.mu.Lock()
	// 仅标记最小化，保留最小化前的最大化状态与所在显示器信息
	wm.mainSnapshot.minimized = true
	wm.mu.Unlock()
}

func (wm *WindowManager) onMainWindowRestore(win *mygo.Window) {
	if win == nil || win.IsDestroyed() {
		return
	}
	wm.captureVisibleMainWindowSnapshot(win)
}

func (wm *WindowManager) onMainWindowGeometryChange(win *mygo.Window) {
	if win == nil || win.IsDestroyed() || win.IsMinimized() {
		return
	}
	wm.captureVisibleMainWindowSnapshot(win)
}

func (wm *WindowManager) onMainWindowClose(win *mygo.Window) {
	if win == nil || win.IsDestroyed() {
		return
	}
	if win.IsMinimized() {
		wm.mu.Lock()
		wm.mainSnapshot.minimized = true
		wm.mu.Unlock()
		return
	}
	wm.captureVisibleMainWindowSnapshot(win)
}

func (wm *WindowManager) registerDevToolsShortcut() {
	wm.mu.Lock()
	if wm.shortcutRegistered {
		wm.mu.Unlock()
		return
	}
	wm.shortcutRegistered = true
	wm.mu.Unlock()

	if err := mygo.GlobalShortcut.Register(devToolsShortcut, func() {
		if focused := mygo.FocusedWindow(); focused != nil {
			if p := focused.Page(); p != nil {
				p.OpenDevTools()
			}
		}
	}); err != nil {
		wm.mu.Lock()
		wm.shortcutRegistered = false
		wm.mu.Unlock()
		logWarn("[shortcut] 注册开发者工具快捷键失败: " + err.Error())
	}
}

func (wm *WindowManager) unregisterDevToolsShortcut() {
	wm.mu.Lock()
	if !wm.shortcutRegistered {
		wm.mu.Unlock()
		return
	}
	wm.shortcutRegistered = false
	wm.mu.Unlock()

	mygo.GlobalShortcut.Unregister(devToolsShortcut)
}

// UnregisterShortcuts 在应用退出前释放已注册的全局快捷键
func (wm *WindowManager) UnregisterShortcuts() {
	wm.unregisterDevToolsShortcut()
}

// CreateOrFocusChildWindow 打开指定 ID 的子窗口，若已存在则激活到前台
func (wm *WindowManager) CreateOrFocusChildWindow(id, rawURL string, defaultWidth, defaultHeight int, title string) {
	wm.mu.Lock()
	if existing, ok := wm.childWindows[id]; ok {
		if existing != nil && !existing.IsDestroyed() {
			wm.mu.Unlock()
			if existing.IsMinimized() {
				existing.Restore()
			}
			existing.Focus()
			return
		}
		delete(wm.childWindows, id)
	}
	wm.mu.Unlock()

	width := defaultWidth
	height := defaultHeight
	sizes := loadWindowSizes()
	if s, ok := sizes[id]; ok {
		if s.Width > 0 {
			width = s.Width
		}
		if s.Height > 0 {
			height = s.Height
		}
	}
	if width < 100 {
		width = 100
	}
	if height < 100 {
		height = 100
	}

	workArea := mygo.Screen.PrimaryDisplay().WorkArea
	x := 0
	y := 0
	positions := loadWindowPositions()
	if pos, ok := positions[id]; ok && workArea.Width > 0 && workArea.Height > 0 {
		if pos.X < int(float64(workArea.Width)*0.9) && pos.Y < int(float64(workArea.Height)*0.9) {
			x = pos.X
			y = pos.Y
		}
	}

	winTitle := title
	if winTitle == "" {
		if appName := strings.TrimSpace(mygo.App.Name()); appName != "" {
			winTitle = appName + " Sub-window"
		} else {
			winTitle = "Sub-window"
		}
	}

	targetURL := normalizeChildWindowURL(rawURL)
	newWin := mygo.NewWindow(mygo.WindowOptions{
		Title:           winTitle,
		URL:             targetURL,
		Width:           width,
		Height:          height,
		X:               x,
		Y:               y,
		BackgroundColor: "light-dark(#ffffff, #18181c)",
		Page: mygo.PageOptions{
			PreloadScript: wm.getPreloadScript(),
			DevTools:      mygo.DevToolsEnabled,
		},
	})

	if p := newWin.Page(); p != nil {
		// 保持传入的子窗口标题不被前端文档 <title> 覆盖
		p.OnPageTitleUpdated(func(e *mygo.TitleEvent) {
			e.PreventDefault()
		})
		p.OnDidFinishLoad(func() {
			newWin.SetTitle(winTitle)
		})
	}

	newWin.OnResize(func() {
		w, h := newWin.Size()
		saveWindowSize(id, w, h)
	})
	newWin.OnMove(func() {
		nx, ny := newWin.Position()
		saveWindowPosition(id, nx, ny)
	})

	wm.mu.Lock()
	wm.childWindows[id] = newWin
	wm.mu.Unlock()

	newWin.OnClosed(func() {
		wm.mu.Lock()
		if cur, ok := wm.childWindows[id]; ok && cur == newWin {
			delete(wm.childWindows, id)
		}
		wm.mu.Unlock()
	})
}

// CloseAllChildWindows 关闭所有已打开的子窗口
func (wm *WindowManager) CloseAllChildWindows() {
	wm.mu.Lock()
	wins := make([]*mygo.Window, 0, len(wm.childWindows))
	for _, w := range wm.childWindows {
		if w != nil && !w.IsDestroyed() {
			wins = append(wins, w)
		}
	}
	wm.mu.Unlock()

	for _, w := range wins {
		w.Close()
	}
}

// ToggleAlwaysOnTop 切换给定窗口（或当前聚焦窗口）的置顶状态
func (wm *WindowManager) ToggleAlwaysOnTop(win *mygo.Window) {
	target := win
	if target == nil || target.IsDestroyed() {
		target = mygo.FocusedWindow()
	}
	if target == nil || target.IsDestroyed() {
		return
	}
	target.SetAlwaysOnTop(!target.IsAlwaysOnTop())
}

// UpdateTitleBarTheme 根据深浅色主题同步更新 Windows 标题栏控制按钮颜色与窗口底色
func (wm *WindowManager) UpdateTitleBarTheme(isDarkMode bool) {
	wm.mu.Lock()
	win := wm.mainWindow
	wm.mu.Unlock()
	if win == nil || win.IsDestroyed() {
		return
	}

	if isDarkMode {
		win.SetWindowButtonsTheme(mygo.ThemeDark)
		_ = win.SetBackgroundColor("#18181c")
	} else {
		win.SetWindowButtonsTheme(mygo.ThemeLight)
		_ = win.SetBackgroundColor("#ffffff")
	}
}

// OpenDevTools 打开目标窗口的网页调试工具
func (wm *WindowManager) OpenDevTools(win *mygo.Window) {
	target := win
	if target == nil || target.IsDestroyed() {
		target = mygo.FocusedWindow()
	}
	if target == nil || target.IsDestroyed() {
		return
	}
	if p := target.Page(); p != nil {
		p.OpenDevTools()
	}
}

// WindowRestore 还原窗口（最大化时取消最大化，最小化时还原）
func (wm *WindowManager) WindowRestore(win *mygo.Window) {
	if win == nil || win.IsDestroyed() {
		return
	}
	if win.IsMaximized() {
		win.Unmaximize()
		return
	}
	win.Restore()
}

// ResetMainWindowBounds 将主窗口恢复到初始尺寸并居中显示在主屏幕上
func (wm *WindowManager) ResetMainWindowBounds() {
	wm.mu.Lock()
	win := wm.mainWindow
	wm.mu.Unlock()
	if win == nil || win.IsDestroyed() {
		return
	}

	if win.IsFullScreen() {
		win.SetFullScreen(false)
	}
	if win.IsMinimized() {
		win.Restore()
	}
	if win.IsMaximized() {
		win.Unmaximize()
	}

	if bounds, ok := defaultMainWindowBounds(mygo.Screen.PrimaryDisplay()); ok {
		win.SetBounds(bounds)
	} else {
		win.SetSize(mainWindowDefaultWidth, mainWindowDefaultHeight)
		win.Center()
	}
	wm.onMainWindowUnmaximize()
}

var windowStateMu sync.Mutex

func windowSizesPath() (string, error) {
	dir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "windowSizes.json"), nil
}

func windowPositionsPath() (string, error) {
	dir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "windowPositions.json"), nil
}

func loadJSONMap[T any](filePath string) map[string]T {
	result := make(map[string]T)
	if filePath == "" {
		return result
	}
	data, err := os.ReadFile(filePath)
	if err != nil {
		return result
	}
	if err := json.Unmarshal(data, &result); err != nil {
		logWarn("[window-state] 解析窗口状态 JSON 失败 (" + filePath + "): " + err.Error())
		return make(map[string]T)
	}
	return result
}

func saveJSONMap[T any](filePath string, data map[string]T) error {
	if filePath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		return err
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return os.WriteFile(filePath, raw, 0o644)
}

func loadWindowSizes() map[string]windowSize {
	p, err := windowSizesPath()
	if err != nil {
		return map[string]windowSize{}
	}
	windowStateMu.Lock()
	defer windowStateMu.Unlock()
	return loadJSONMap[windowSize](p)
}

func saveWindowSize(id string, width, height int) {
	p, err := windowSizesPath()
	if err != nil {
		return
	}
	windowStateMu.Lock()
	defer windowStateMu.Unlock()
	m := loadJSONMap[windowSize](p)
	m[id] = windowSize{Width: width, Height: height}
	if err := saveJSONMap(p, m); err != nil {
		logWarn("[window-state] 保存窗口尺寸失败: " + err.Error())
	}
}

func loadWindowPositions() map[string]windowPosition {
	p, err := windowPositionsPath()
	if err != nil {
		return map[string]windowPosition{}
	}
	windowStateMu.Lock()
	defer windowStateMu.Unlock()
	return loadJSONMap[windowPosition](p)
}

func saveWindowPosition(id string, x, y int) {
	p, err := windowPositionsPath()
	if err != nil {
		return
	}
	windowStateMu.Lock()
	defer windowStateMu.Unlock()
	m := loadJSONMap[windowPosition](p)
	m[id] = windowPosition{X: x, Y: y}
	if err := saveJSONMap(p, m); err != nil {
		logWarn("[window-state] 保存窗口位置失败: " + err.Error())
	}
}
