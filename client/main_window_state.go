package main

import (
	"encoding/json"
	"errors"
	"maps"
	"math"
	"os"
	"path/filepath"
	"runtime"

	"github.com/egoist/mygo"
)

const (
	mainWindowStateKey  = "main"
	mainWindowStateFile = "window-state.json"

	mainWindowDefaultWidth  = 1620
	mainWindowDefaultHeight = 835

	// 低于该尺寸视为异常状态，防止损坏配置导致窗口过小无法操作
	mainWindowMinWidth  = 200
	mainWindowMinHeight = 150

	// 标题栏与窗口主体在屏幕工作区内的最小可见阈值（DIP）
	mainWindowTitleBarHeight          = 35
	mainWindowMinTitleBarVisibleWidth = 100
	mainWindowMinVisibleWidth         = 150
	mainWindowMinVisibleHeight        = 100

	// Windows DWM 隐形边框容差（DIP），避免贴边或满工作区窗口被误判为越界
	mainWindowTopToleranceDIP    = 10
	mainWindowBorderToleranceDIP = 24

	// 至少 25% 窗口面积位于有效工作区内，避免副屏断开后仅残留极小边角
	mainWindowMinVisibleAreaRatio = 0.25
)

// mainWindowSnapshot 记录主窗口最近的非最小化最大化状态及所在显示器快照
type mainWindowSnapshot struct {
	minimized           bool
	lastMaximized       bool
	hasMaximizedDisplay bool
	maximizedDisplay    mygo.Display
	displays            []mygo.Display
}

// screenSpaceRect 描述同一坐标系（物理像素或 DIP）下的单个显示器区域及其缩放倍率
type screenSpaceRect struct {
	bounds mygo.Rectangle
	work   mygo.Rectangle
	scale  float64
}

// mainWindowStateStore 实现 mygo.WindowStateStore，在框架原生持久化基础上增加跨屏校验与最小化排除
type mainWindowStateStore struct {
	pathFn     func() (string, error)
	displaysFn func() []mygo.Display
	snapshotFn func() mainWindowSnapshot
	usePixels  bool
}

func newMainWindowStateStore(snapshotFn func() mainWindowSnapshot) *mainWindowStateStore {
	return &mainWindowStateStore{
		pathFn:     mainWindowStatePath,
		displaysFn: mygo.Screen.Displays,
		snapshotFn: snapshotFn,
		usePixels:  runtime.GOOS == "windows",
	}
}

func mainWindowStatePath() (string, error) {
	dir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, mainWindowStateFile), nil
}

// LoadWindowStates 读取已保存的窗口状态并校验主窗口在当前显示器配置下是否可正常显示
func (s *mainWindowStateStore) LoadWindowStates() (map[string]mygo.WindowState, error) {
	path, err := s.pathFn()
	if err != nil {
		logWarn("[window-state] 获取主窗口状态文件路径失败: " + err.Error())
		return nil, err
	}

	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		logWarn("[window-state] 读取主窗口状态文件失败: " + err.Error())
		return nil, err
	}

	var states map[string]mygo.WindowState
	if err := json.Unmarshal(raw, &states); err != nil {
		logWarn("[window-state] 解析主窗口状态 JSON 失败，将使用默认窗口状态: " + err.Error())
		return nil, nil
	}
	if states == nil {
		return nil, nil
	}

	if st, ok := states[mainWindowStateKey]; ok {
		var displays []mygo.Display
		if s.displaysFn != nil {
			displays = s.displaysFn()
		}
		if sanitized, valid := sanitizeMainWindowState(st, displays, s.usePixels); valid {
			states[mainWindowStateKey] = sanitized
		} else {
			delete(states, mainWindowStateKey)
		}
	}
	return states, nil
}

// SaveWindowStates 修正最小化/跨屏最大化等状态后原子落盘窗口状态文件
func (s *mainWindowStateStore) SaveWindowStates(states map[string]mygo.WindowState) error {
	path, err := s.pathFn()
	if err != nil {
		logWarn("[window-state] 获取主窗口状态保存路径失败: " + err.Error())
		return err
	}

	out := make(map[string]mygo.WindowState, len(states))
	maps.Copy(out, states)

	if st, ok := out[mainWindowStateKey]; ok {
		var snap mainWindowSnapshot
		if s.snapshotFn != nil {
			snap = s.snapshotFn()
		}
		if prepared, keep := prepareMainWindowStateForSave(st, snap, s.usePixels); keep {
			out[mainWindowStateKey] = prepared
		} else {
			delete(out, mainWindowStateKey)
		}
	}

	if err := writeWindowStateFileAtomic(path, out); err != nil {
		logWarn("[window-state] 保存主窗口状态失败: " + err.Error())
		return err
	}
	return nil
}

func writeWindowStateFileAtomic(path string, states map[string]mygo.WindowState) error {
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(states, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')

	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, raw, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// prepareMainWindowStateForSave 在保存前排除最小化带来的状态覆盖，并同步跨屏最大化时的目标显示器位置
func prepareMainWindowStateForSave(st mygo.WindowState, snap mainWindowSnapshot, usePixels bool) (mygo.WindowState, bool) {
	if st.Width < mainWindowMinWidth || st.Height < mainWindowMinHeight {
		return mygo.WindowState{}, false
	}

	// 窗口最小化时（尤其是先最大化再最小化），Windows 的 IsZoomed 会返回 false；
	// 此处还原最小化前的最大化标记，避免最小化操作污染已记录状态
	if snap.minimized {
		st.Maximized = snap.lastMaximized
	}

	// 若窗口在最大化状态下被移动到另一块屏幕（如 Win+Shift+方向键），
	// 将正常态坐标迁移到当前所在屏幕的工作区居中位置，确保下次在正确的屏幕最大化
	if st.Maximized && snap.hasMaximizedDisplay && len(snap.displays) > 0 {
		targetIdx := findDisplayIndex(snap.displays, snap.maximizedDisplay)
		savedIdx := displayIndexForState(st, snap.displays, usePixels)
		if targetIdx >= 0 && targetIdx != savedIdx {
			st = relocateNormalBoundsToDisplay(st, snap.displays[targetIdx], snap.displays, usePixels)
		}
	}

	return st, true
}

// sanitizeMainWindowState 校验启动时读取的主窗口状态；若在当前屏幕配置下无法正常显示，则恢复主屏默认居中位置
func sanitizeMainWindowState(st mygo.WindowState, displays []mygo.Display, usePixels bool) (mygo.WindowState, bool) {
	if st.Width < mainWindowMinWidth || st.Height < mainWindowMinHeight {
		return mygo.WindowState{}, false
	}
	primary, ok := primaryDisplayOf(displays)
	if !ok {
		return mygo.WindowState{}, false
	}

	if usePixels && st.PixelWidth > 0 && st.PixelHeight > 0 {
		pixelScreens := toPixelDisplays(displays)
		savedPx := mygo.Rectangle{X: st.PixelX, Y: st.PixelY, Width: st.PixelWidth, Height: st.PixelHeight}
		targetIdx := largestOverlapIndex(savedPx, pixelScreens)
		if targetIdx >= 0 {
			// 按 mygo Windows 端还原逻辑，使用目标显示器的当前缩放倍率计算实际恢复像素尺寸
			targetScale := pixelScreens[targetIdx].scale
			effectivePx := mygo.Rectangle{
				X:      st.PixelX,
				Y:      st.PixelY,
				Width:  roundScaled(st.Width, targetScale),
				Height: roundScaled(st.Height, targetScale),
			}
			if isRectDisplayableOnScreens(effectivePx, pixelScreens) {
				return st, true
			}
		}
		return fallbackMainWindowState(st, primary)
	}

	if usePixels && !allDisplaysSameScale(displays) {
		return fallbackMainWindowState(st, primary)
	}

	dipScreens := toDIPDisplays(displays)
	savedDIP := mygo.Rectangle{X: st.X, Y: st.Y, Width: st.Width, Height: st.Height}
	if isRectDisplayableOnScreens(savedDIP, dipScreens) {
		return st, true
	}
	return fallbackMainWindowState(st, primary)
}

// defaultMainWindowBounds 计算主窗口在主屏幕工作区内的初始尺寸与居中位置
func defaultMainWindowBounds(primary mygo.Display) (mygo.Rectangle, bool) {
	work := primary.WorkArea
	if work.Width <= 0 || work.Height <= 0 {
		return mygo.Rectangle{}, false
	}
	w := min(mainWindowDefaultWidth, work.Width)
	h := min(mainWindowDefaultHeight, work.Height)
	return mygo.Rectangle{
		X:      work.X + (work.Width-w)/2,
		Y:      work.Y + (work.Height-h)/2,
		Width:  w,
		Height: h,
	}, true
}

// fallbackMainWindowState 将无法正常显示的窗口重置到主屏默认居中位置，并在必要时收缩尺寸以适应主屏工作区
func fallbackMainWindowState(st mygo.WindowState, primary mygo.Display) (mygo.WindowState, bool) {
	work := primary.WorkArea
	if work.Width <= 0 || work.Height <= 0 {
		return mygo.WindowState{}, false
	}

	w := st.Width
	h := st.Height
	if w > work.Width {
		w = work.Width
	}
	if h > work.Height {
		h = work.Height
	}
	if w < mainWindowMinWidth || h < mainWindowMinHeight {
		return mygo.WindowState{}, false
	}

	return mygo.WindowState{
		X:          work.X + (work.Width-w)/2,
		Y:          work.Y + (work.Height-h)/2,
		Width:      w,
		Height:     h,
		Maximized:  st.Maximized,
		FullScreen: st.FullScreen,
	}, true
}

// relocateNormalBoundsToDisplay 将主窗口的正常态尺寸与位置迁移到目标显示器工作区居中位置
func relocateNormalBoundsToDisplay(st mygo.WindowState, target mygo.Display, displays []mygo.Display, usePixels bool) mygo.WindowState {
	work := target.WorkArea
	if work.Width <= 0 || work.Height <= 0 {
		return st
	}

	w := min(st.Width, work.Width)
	h := min(st.Height, work.Height)
	st.Width = w
	st.Height = h
	st.X = work.X + (work.Width-w)/2
	st.Y = work.Y + (work.Height-h)/2

	if usePixels {
		minScale := minDisplayScale(displays)
		pxScreen := displayToPixelScreen(target, minScale)
		pw := roundScaled(w, pxScreen.scale)
		ph := roundScaled(h, pxScreen.scale)
		if pw > pxScreen.work.Width {
			pw = pxScreen.work.Width
		}
		if ph > pxScreen.work.Height {
			ph = pxScreen.work.Height
		}
		st.PixelX = pxScreen.work.X + (pxScreen.work.Width-pw)/2
		st.PixelY = pxScreen.work.Y + (pxScreen.work.Height-ph)/2
		st.PixelWidth = pw
		st.PixelHeight = ph
	} else {
		st.PixelX, st.PixelY, st.PixelWidth, st.PixelHeight = 0, 0, 0, 0
	}
	return st
}

// isRectDisplayableOnScreens 判断给定窗口矩形在当前屏幕集合中是否可正常显示与拖拽操作
func isRectDisplayableOnScreens(rect mygo.Rectangle, screens []screenSpaceRect) bool {
	if rect.Width <= 0 || rect.Height <= 0 || len(screens) == 0 {
		return false
	}

	var (
		totalVisibleArea  int64
		titleBarReachable bool
		hasUsableBody     bool
		hasOverlap        bool
		spanMinX          int
		spanMinY          int
		spanMaxX          int
		spanMaxY          int
		maxBorderTol      int
	)

	for _, sc := range screens {
		work := sc.work
		if work.Width <= 0 || work.Height <= 0 {
			continue
		}
		ovW, ovH := rectOverlap(rect, work)
		if ovW <= 0 || ovH <= 0 {
			continue
		}

		totalVisibleArea += int64(ovW) * int64(ovH)

		scale := normalizeScale(sc.scale)
		topTol := roundScaled(mainWindowTopToleranceDIP, scale)
		titleH := roundScaled(mainWindowTitleBarHeight, scale)
		minTitleW := min(rect.Width, roundScaled(mainWindowMinTitleBarVisibleWidth, scale))
		minBodyW := min(rect.Width, roundScaled(mainWindowMinVisibleWidth, scale))
		minBodyH := min(rect.Height, roundScaled(mainWindowMinVisibleHeight, scale))
		borderTol := roundScaled(mainWindowBorderToleranceDIP, scale)

		if !hasOverlap {
			hasOverlap = true
			spanMinX, spanMinY = work.X, work.Y
			spanMaxX, spanMaxY = work.X+work.Width, work.Y+work.Height
			maxBorderTol = borderTol
		} else {
			spanMinX = min(spanMinX, work.X)
			spanMinY = min(spanMinY, work.Y)
			spanMaxX = max(spanMaxX, work.X+work.Width)
			spanMaxY = max(spanMaxY, work.Y+work.Height)
			maxBorderTol = max(maxBorderTol, borderTol)
		}

		// 标题栏顶部不能高出工作区顶部，且标题栏需完整落在工作区底部之上并有足够水平可拖拽宽度
		if rect.Y >= work.Y-topTol && rect.Y+titleH <= work.Y+work.Height && ovW >= minTitleW {
			titleBarReachable = true
		}
		if ovW >= minBodyW && ovH >= minBodyH {
			hasUsableBody = true
		}
	}

	if !hasOverlap || !titleBarReachable || !hasUsableBody {
		return false
	}

	totalArea := int64(rect.Width) * int64(rect.Height)
	if totalArea <= 0 || float64(totalVisibleArea)/float64(totalArea) < mainWindowMinVisibleAreaRatio {
		return false
	}

	// 窗口宽高不得明显超出所覆盖显示器的工作区总跨度，防止分辨率降低或断开大屏后窗口溢出
	spanW := spanMaxX - spanMinX
	spanH := spanMaxY - spanMinY
	if rect.Width > spanW+maxBorderTol || rect.Height > spanH+maxBorderTol {
		return false
	}

	return true
}

func displayIndexForState(st mygo.WindowState, displays []mygo.Display, usePixels bool) int {
	if len(displays) == 0 {
		return -1
	}
	if usePixels && st.PixelWidth > 0 && st.PixelHeight > 0 {
		pxRect := mygo.Rectangle{X: st.PixelX, Y: st.PixelY, Width: st.PixelWidth, Height: st.PixelHeight}
		return largestOverlapIndex(pxRect, toPixelDisplays(displays))
	}
	dipRect := mygo.Rectangle{X: st.X, Y: st.Y, Width: st.Width, Height: st.Height}
	return largestOverlapIndex(dipRect, toDIPDisplays(displays))
}

func largestOverlapIndex(rect mygo.Rectangle, screens []screenSpaceRect) int {
	bestIdx := -1
	var bestArea int64
	for i, sc := range screens {
		ovW, ovH := rectOverlap(rect, sc.bounds)
		if area := int64(ovW) * int64(ovH); area > bestArea {
			bestArea = area
			bestIdx = i
		}
	}
	return bestIdx
}

func findDisplayIndex(displays []mygo.Display, target mygo.Display) int {
	for i, d := range displays {
		if target.ID != 0 && d.ID == target.ID {
			return i
		}
		if target.ID == 0 && d.Bounds == target.Bounds && d.WorkArea == target.WorkArea {
			return i
		}
	}
	return -1
}

func primaryDisplayOf(displays []mygo.Display) (mygo.Display, bool) {
	if len(displays) == 0 {
		return mygo.Display{}, false
	}
	for _, d := range displays {
		if d.Primary {
			return d, true
		}
	}
	return displays[0], true
}

func toDIPDisplays(displays []mygo.Display) []screenSpaceRect {
	out := make([]screenSpaceRect, 0, len(displays))
	for _, d := range displays {
		out = append(out, screenSpaceRect{
			bounds: d.Bounds,
			work:   d.WorkArea,
			scale:  1,
		})
	}
	return out
}

// toPixelDisplays 按 mygo Windows dipSpace 的逆映射将逻辑显示器坐标还原为物理像素坐标
func toPixelDisplays(displays []mygo.Display) []screenSpaceRect {
	minScale := minDisplayScale(displays)
	out := make([]screenSpaceRect, 0, len(displays))
	for _, d := range displays {
		out = append(out, displayToPixelScreen(d, minScale))
	}
	return out
}

func displayToPixelScreen(d mygo.Display, minScale float64) screenSpaceRect {
	scale := normalizeScale(d.ScaleFactor)
	bx := roundScaled(d.Bounds.X, minScale)
	by := roundScaled(d.Bounds.Y, minScale)
	bw := roundScaled(d.Bounds.Width, scale)
	bh := roundScaled(d.Bounds.Height, scale)
	wx := bx + roundScaled(d.WorkArea.X-d.Bounds.X, scale)
	wy := by + roundScaled(d.WorkArea.Y-d.Bounds.Y, scale)
	ww := roundScaled(d.WorkArea.Width, scale)
	wh := roundScaled(d.WorkArea.Height, scale)
	return screenSpaceRect{
		bounds: mygo.Rectangle{X: bx, Y: by, Width: bw, Height: bh},
		work:   mygo.Rectangle{X: wx, Y: wy, Width: ww, Height: wh},
		scale:  scale,
	}
}

func minDisplayScale(displays []mygo.Display) float64 {
	minScale := 0.0
	for _, d := range displays {
		s := normalizeScale(d.ScaleFactor)
		if minScale == 0 || s < minScale {
			minScale = s
		}
	}
	if minScale <= 0 {
		return 1
	}
	return minScale
}

func allDisplaysSameScale(displays []mygo.Display) bool {
	if len(displays) <= 1 {
		return true
	}
	first := normalizeScale(displays[0].ScaleFactor)
	for _, d := range displays[1:] {
		if math.Abs(normalizeScale(d.ScaleFactor)-first) > 1e-6 {
			return false
		}
	}
	return true
}

func normalizeScale(scale float64) float64 {
	if scale <= 0 || math.IsNaN(scale) || math.IsInf(scale, 0) {
		return 1
	}
	return scale
}

func roundScaled(v int, scale float64) int {
	return int(math.Round(float64(v) * scale))
}

func rectOverlap(a, b mygo.Rectangle) (int, int) {
	w := min(a.X+a.Width, b.X+b.Width) - max(a.X, b.X)
	h := min(a.Y+a.Height, b.Y+b.Height) - max(a.Y, b.Y)
	return max(0, w), max(0, h)
}
