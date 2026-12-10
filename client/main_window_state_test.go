package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"
)

func TestSanitizeMainWindowState_ValidPositions(t *testing.T) {
	primary := mygo.Display{
		ID:          1,
		Primary:     true,
		Bounds:      mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080},
		WorkArea:    mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1040},
		ScaleFactor: 1,
	}
	rightSecondary := mygo.Display{
		ID:          2,
		Bounds:      mygo.Rectangle{X: 1920, Y: 0, Width: 1920, Height: 1080},
		WorkArea:    mygo.Rectangle{X: 1920, Y: 0, Width: 1920, Height: 1040},
		ScaleFactor: 1,
	}
	leftSecondary := mygo.Display{
		ID:          3,
		Bounds:      mygo.Rectangle{X: -1920, Y: 0, Width: 1920, Height: 1080},
		WorkArea:    mygo.Rectangle{X: -1920, Y: 0, Width: 1920, Height: 1040},
		ScaleFactor: 1,
	}

	cases := []struct {
		name      string
		state     mygo.WindowState
		displays  []mygo.Display
		usePixels bool
	}{
		{
			name: "主屏常规位置和尺寸",
			state: mygo.WindowState{
				X: 120, Y: 80, Width: 1400, Height: 800,
				PixelX: 120, PixelY: 80, PixelWidth: 1400, PixelHeight: 800,
			},
			displays:  []mygo.Display{primary},
			usePixels: true,
		},
		{
			name: "右侧副屏常规位置",
			state: mygo.WindowState{
				X: 2050, Y: 60, Width: 1620, Height: 835,
				PixelX: 2050, PixelY: 60, PixelWidth: 1620, PixelHeight: 835,
			},
			displays:  []mygo.Display{primary, rightSecondary},
			usePixels: true,
		},
		{
			name: "左侧副屏负坐标位置",
			state: mygo.WindowState{
				X: -1800, Y: 100, Width: 1620, Height: 835,
				PixelX: -1800, PixelY: 100, PixelWidth: 1620, PixelHeight: 835,
			},
			displays:  []mygo.Display{primary, leftSecondary},
			usePixels: true,
		},
		{
			name: "Windows 贴边与满工作区含 DWM 隐形边框",
			state: mygo.WindowState{
				X: -7, Y: 0, Width: 1934, Height: 1047,
				PixelX: -7, PixelY: 0, PixelWidth: 1934, PixelHeight: 1047,
			},
			displays:  []mygo.Display{primary},
			usePixels: true,
		},
		{
			name: "跨双屏拉伸窗口（双屏均在线）",
			state: mygo.WindowState{
				X: 1200, Y: 80, Width: 2200, Height: 850,
				PixelX: 1200, PixelY: 80, PixelWidth: 2200, PixelHeight: 850,
			},
			displays:  []mygo.Display{primary, rightSecondary},
			usePixels: true,
		},
		{
			name: "非 Windows 平台副屏 DIP 坐标",
			state: mygo.WindowState{
				X: 2000, Y: 80, Width: 1440, Height: 820, Maximized: true,
			},
			displays:  []mygo.Display{primary, rightSecondary},
			usePixels: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := sanitizeMainWindowState(tc.state, tc.displays, tc.usePixels)
			if !ok {
				t.Fatalf("expected valid state, got invalid")
			}
			if got != tc.state {
				t.Fatalf("expected state unchanged:\n got=%+v\nwant=%+v", got, tc.state)
			}
		})
	}
}

func TestSanitizeMainWindowState_MixedDPISecondaryAndDisconnect(t *testing.T) {
	// 主屏 1920x1080 @ 150% -> DIP 1280x720 (WorkArea 1280x680)
	primary150 := mygo.Display{
		ID:          1,
		Primary:     true,
		Bounds:      mygo.Rectangle{X: 0, Y: 0, Width: 1280, Height: 720},
		WorkArea:    mygo.Rectangle{X: 0, Y: 0, Width: 1280, Height: 680},
		ScaleFactor: 1.5,
	}
	// 右侧副屏 1920x1080 @ 100% -> 像素原点 (1920,0)，因 minScale=1.0，DIP 坐标为 (1920,0,1920,1080)
	secondary100 := mygo.Display{
		ID:          2,
		Bounds:      mygo.Rectangle{X: 1920, Y: 0, Width: 1920, Height: 1080},
		WorkArea:    mygo.Rectangle{X: 1920, Y: 0, Width: 1920, Height: 1040},
		ScaleFactor: 1.0,
	}

	savedOnSecondary := mygo.WindowState{
		X:           2020,
		Y:           80,
		Width:       1620,
		Height:      835,
		PixelX:      2020,
		PixelY:      80,
		PixelWidth:  1620,
		PixelHeight: 835,
	}

	// 双屏都连接时应原样保留像素坐标以便精确还原到副屏
	got, ok := sanitizeMainWindowState(savedOnSecondary, []mygo.Display{primary150, secondary100}, true)
	if !ok || got != savedOnSecondary {
		t.Fatalf("expected secondary mixed-DPI state preserved, got ok=%v state=%+v", ok, got)
	}

	// 断开副屏后，只剩主屏（DIP 1280x680），应回退到主屏居中且尺寸收敛至主屏工作区
	fallback, ok := sanitizeMainWindowState(savedOnSecondary, []mygo.Display{primary150}, true)
	if !ok {
		t.Fatalf("expected fallback state on primary display")
	}
	want := mygo.WindowState{
		X:      0,
		Y:      0,
		Width:  1280,
		Height: 680,
	}
	if fallback != want {
		t.Fatalf("unexpected mixed-DPI disconnect fallback:\n got=%+v\nwant=%+v", fallback, want)
	}
}

func TestSanitizeMainWindowState_EdgeCasesFallbackToDefaultPosition(t *testing.T) {
	primary := mygo.Display{
		ID:          1,
		Primary:     true,
		Bounds:      mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080},
		WorkArea:    mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1040},
		ScaleFactor: 1,
	}

	cases := []struct {
		name      string
		state     mygo.WindowState
		displays  []mygo.Display
		usePixels bool
		want      mygo.WindowState
	}{
		{
			name: "断开右侧副屏后恢复主屏默认居中位置",
			state: mygo.WindowState{
				X: 2100, Y: 100, Width: 1200, Height: 700,
				PixelX: 2100, PixelY: 100, PixelWidth: 1200, PixelHeight: 700,
			},
			displays:  []mygo.Display{primary},
			usePixels: true,
			want:      mygo.WindowState{X: 360, Y: 170, Width: 1200, Height: 700},
		},
		{
			name: "副屏最大化后断开副屏，保留最大化并重置正常态到主屏居中",
			state: mygo.WindowState{
				X: 2100, Y: 100, Width: 1200, Height: 700, Maximized: true,
				PixelX: 2100, PixelY: 100, PixelWidth: 1200, PixelHeight: 700,
			},
			displays:  []mygo.Display{primary},
			usePixels: true,
			want:      mygo.WindowState{X: 360, Y: 170, Width: 1200, Height: 700, Maximized: true},
		},
		{
			name: "上方副屏断开后仅底边少量探入主屏（标题栏在屏幕外）",
			state: mygo.WindowState{
				X: 100, Y: -700, Width: 1620, Height: 835,
				PixelX: 100, PixelY: -700, PixelWidth: 1620, PixelHeight: 835,
			},
			displays:  []mygo.Display{primary},
			usePixels: true,
			want:      mygo.WindowState{X: 150, Y: 102, Width: 1620, Height: 835},
		},
		{
			name: "左侧副屏断开后仅右侧极小边角留在主屏（可见面积不足 25%）",
			state: mygo.WindowState{
				X: -1450, Y: 100, Width: 1620, Height: 835,
				PixelX: -1450, PixelY: 100, PixelWidth: 1620, PixelHeight: 835,
			},
			displays:  []mygo.Display{primary},
			usePixels: true,
			want:      mygo.WindowState{X: 150, Y: 102, Width: 1620, Height: 835},
		},
		{
			name: "窗口标题栏掉到任务栏下方无法拖拽",
			state: mygo.WindowState{
				X: 200, Y: 1020, Width: 1200, Height: 700,
				PixelX: 200, PixelY: 1020, PixelWidth: 1200, PixelHeight: 700,
			},
			displays:  []mygo.Display{primary},
			usePixels: true,
			want:      mygo.WindowState{X: 360, Y: 170, Width: 1200, Height: 700},
		},
		{
			name: "原大屏窗口大于当前主屏，需收缩并居中",
			state: mygo.WindowState{
				X: 20, Y: 20, Width: 2400, Height: 1300,
				PixelX: 20, PixelY: 20, PixelWidth: 2400, PixelHeight: 1300,
			},
			displays:  []mygo.Display{primary},
			usePixels: true,
			want:      mygo.WindowState{X: 0, Y: 0, Width: 1920, Height: 1040},
		},
		{
			name: "主屏缩放从 100% 调高至 150% 后原 DIP 尺寸超出物理屏宽",
			state: mygo.WindowState{
				X: 100, Y: 80, Width: 1620, Height: 835,
				PixelX: 100, PixelY: 80, PixelWidth: 1620, PixelHeight: 835,
			},
			displays: []mygo.Display{{
				ID: 1, Primary: true,
				Bounds:      mygo.Rectangle{X: 0, Y: 0, Width: 1280, Height: 720},
				WorkArea:    mygo.Rectangle{X: 0, Y: 0, Width: 1280, Height: 680},
				ScaleFactor: 1.5,
			}},
			usePixels: true,
			want:      mygo.WindowState{X: 0, Y: 0, Width: 1280, Height: 680},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := sanitizeMainWindowState(tc.state, tc.displays, tc.usePixels)
			if !ok {
				t.Fatalf("expected fallback state, got ok=false")
			}
			if got != tc.want {
				t.Fatalf("unexpected fallback state:\n got=%+v\nwant=%+v", got, tc.want)
			}
		})
	}
}

func TestSanitizeMainWindowState_InvalidInputDropped(t *testing.T) {
	primary := mygo.Display{
		ID:          1,
		Primary:     true,
		Bounds:      mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080},
		WorkArea:    mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1040},
		ScaleFactor: 1,
	}

	if _, ok := sanitizeMainWindowState(mygo.WindowState{Width: 50, Height: 50}, []mygo.Display{primary}, true); ok {
		t.Fatalf("expected tiny corrupted dimensions to be rejected")
	}
	if _, ok := sanitizeMainWindowState(mygo.WindowState{Width: 1200, Height: 700}, nil, true); ok {
		t.Fatalf("expected empty display list to be rejected")
	}
}

func TestPrepareMainWindowStateForSave_MinimizeAndCrossDisplayMaximize(t *testing.T) {
	primary := mygo.Display{
		ID:          1,
		Primary:     true,
		Bounds:      mygo.Rectangle{X: 0, Y: 0, Width: 1280, Height: 720},
		WorkArea:    mygo.Rectangle{X: 0, Y: 0, Width: 1280, Height: 680},
		ScaleFactor: 1.5,
	}
	secondary := mygo.Display{
		ID:          2,
		Bounds:      mygo.Rectangle{X: 1920, Y: 0, Width: 1920, Height: 1080},
		WorkArea:    mygo.Rectangle{X: 1920, Y: 0, Width: 1920, Height: 1040},
		ScaleFactor: 1.0,
	}
	displays := []mygo.Display{primary, secondary}

	t.Run("正常态最小化后关闭不覆盖正常尺寸位置", func(t *testing.T) {
		in := mygo.WindowState{
			X: 100, Y: 80, Width: 1100, Height: 620, Maximized: false,
			PixelX: 150, PixelY: 120, PixelWidth: 1650, PixelHeight: 930,
		}
		got, keep := prepareMainWindowStateForSave(in, mainWindowSnapshot{
			minimized:     true,
			lastMaximized: false,
		}, true)
		if !keep || got != in {
			t.Fatalf("unexpected state after minimized close: keep=%v got=%+v", keep, got)
		}
	})

	t.Run("先最大化再最小化后关闭，保留最大化状态", func(t *testing.T) {
		in := mygo.WindowState{
			X: 100, Y: 80, Width: 1100, Height: 620, Maximized: false, // 模拟 Windows IsZoomed 在最小化时返回 false
			PixelX: 150, PixelY: 120, PixelWidth: 1650, PixelHeight: 930,
		}
		got, keep := prepareMainWindowStateForSave(in, mainWindowSnapshot{
			minimized:           true,
			lastMaximized:       true,
			hasMaximizedDisplay: true,
			maximizedDisplay:    primary,
			displays:            displays,
		}, true)
		if !keep || !got.Maximized {
			t.Fatalf("expected Maximized=true to be preserved across minimize, got keep=%v state=%+v", keep, got)
		}
		if got.PixelX != in.PixelX || got.PixelY != in.PixelY {
			t.Fatalf("expected normal pixel bounds preserved on same display, got %+v", got)
		}
	})

	t.Run("最大化窗口从主屏移到副屏后关闭，将正常态坐标迁移到副屏", func(t *testing.T) {
		in := mygo.WindowState{
			X: 100, Y: 60, Width: 1100, Height: 620, Maximized: true,
			PixelX: 150, PixelY: 90, PixelWidth: 1650, PixelHeight: 930,
		}
		got, keep := prepareMainWindowStateForSave(in, mainWindowSnapshot{
			minimized:           false,
			lastMaximized:       true,
			hasMaximizedDisplay: true,
			maximizedDisplay:    secondary,
			displays:            displays,
		}, true)
		if !keep {
			t.Fatalf("expected state to be kept")
		}
		// 副屏工作区 (1920,0,1920,1040) @ 100%，1100x620 居中应位于 (2330, 210)
		want := mygo.WindowState{
			X: 2330, Y: 210, Width: 1100, Height: 620, Maximized: true,
			PixelX: 2330, PixelY: 210, PixelWidth: 1100, PixelHeight: 620,
		}
		if got != want {
			t.Fatalf("unexpected relocated state:\n got=%+v\nwant=%+v", got, want)
		}
	})
}

func TestMainWindowStateStore_RoundtripAndCorruptedFile(t *testing.T) {
	dir := t.TempDir()
	stateFile := filepath.Join(dir, mainWindowStateFile)

	primary := mygo.Display{
		ID:          1,
		Primary:     true,
		Bounds:      mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080},
		WorkArea:    mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1040},
		ScaleFactor: 1,
	}
	secondary := mygo.Display{
		ID:          2,
		Bounds:      mygo.Rectangle{X: 1920, Y: 0, Width: 1920, Height: 1080},
		WorkArea:    mygo.Rectangle{X: 1920, Y: 0, Width: 1920, Height: 1040},
		ScaleFactor: 1,
	}

	activeDisplays := []mygo.Display{primary, secondary}
	store := &mainWindowStateStore{
		pathFn:     func() (string, error) { return stateFile, nil },
		displaysFn: func() []mygo.Display { return activeDisplays },
		snapshotFn: func() mainWindowSnapshot { return mainWindowSnapshot{} },
		usePixels:  true,
	}

	// 1. 首次不存在时返回空，不报错
	loaded, err := store.LoadWindowStates()
	if err != nil || loaded != nil {
		t.Fatalf("expected nil,nil when file absent; got loaded=%+v err=%v", loaded, err)
	}

	// 2. 保存在副屏的位置并重新加载（双屏仍连接）
	saved := mygo.WindowState{
		X: 2080, Y: 90, Width: 1400, Height: 820,
		PixelX: 2080, PixelY: 90, PixelWidth: 1400, PixelHeight: 820,
	}
	if err := store.SaveWindowStates(map[string]mygo.WindowState{mainWindowStateKey: saved}); err != nil {
		t.Fatalf("SaveWindowStates failed: %v", err)
	}
	loaded, err = store.LoadWindowStates()
	if err != nil {
		t.Fatalf("LoadWindowStates failed: %v", err)
	}
	if got := loaded[mainWindowStateKey]; got != saved {
		t.Fatalf("expected restored secondary state %+v, got %+v", saved, got)
	}

	// 3. 断开副屏后再加载，应恢复到主屏居中默认位置
	activeDisplays = []mygo.Display{primary}
	loaded, err = store.LoadWindowStates()
	if err != nil {
		t.Fatalf("LoadWindowStates after disconnect failed: %v", err)
	}
	wantFallback := mygo.WindowState{X: 260, Y: 110, Width: 1400, Height: 820}
	if got := loaded[mainWindowStateKey]; got != wantFallback {
		t.Fatalf("expected primary fallback %+v, got %+v", wantFallback, got)
	}

	// 4. 状态文件损坏时安全回退而不报错
	if err := os.WriteFile(stateFile, []byte("{corrupted"), 0o644); err != nil {
		t.Fatalf("write corrupted file failed: %v", err)
	}
	loaded, err = store.LoadWindowStates()
	if err != nil || loaded != nil {
		t.Fatalf("expected nil,nil on corrupted JSON; got loaded=%+v err=%v", loaded, err)
	}
}

func TestDefaultMainWindowBounds(t *testing.T) {
	cases := []struct {
		name    string
		primary mygo.Display
		want    mygo.Rectangle
		wantOK  bool
	}{
		{
			name: "1080p 标准主屏居中",
			primary: mygo.Display{
				Primary:  true,
				WorkArea: mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1040},
			},
			want:   mygo.Rectangle{X: 150, Y: 102, Width: 1620, Height: 835},
			wantOK: true,
		},
		{
			name: "高缩放小屏收缩适配工作区",
			primary: mygo.Display{
				Primary:  true,
				WorkArea: mygo.Rectangle{X: 0, Y: 38, Width: 1280, Height: 682},
			},
			want:   mygo.Rectangle{X: 0, Y: 38, Width: 1280, Height: 682},
			wantOK: true,
		},
		{
			name: "无效工作区返回失败",
			primary: mygo.Display{
				Primary:  true,
				WorkArea: mygo.Rectangle{},
			},
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := defaultMainWindowBounds(tc.primary)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if ok && got != tc.want {
				t.Fatalf("bounds = %+v, want %+v", got, tc.want)
			}
		})
	}
}
