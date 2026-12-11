package main

import (
	"context"
	"runtime"

	"github.com/egoist/mygo"
)

// StoreSyncPayload 用于多窗口之间转发状态同步事件
type StoreSyncPayload struct {
	Event string `json:"event"`
	Data  any    `json:"data"`
}

// 应用全局推送事件
var (
	UpdateProgressEvent = mygo.NewEvent[ProgressData]("update-progress")
	UpdateReadyEvent    = mygo.NewEvent[any]("update-ready")
	WsMessageEvent      = mygo.NewEvent[any]("ws:message")
	WsStatusEvent       = mygo.NewEvent[string]("ws:status")
	StoreSyncEvent      = mygo.NewEvent[StoreSyncPayload]("store-sync")
)

// ElectronAPIService 向前端暴露兼容原 window.electronAPI 与 window.$syncStore 的原生能力
type ElectronAPIService struct {
	wm            *WindowManager
	clientVersion string
	migration     *ElectronMigrationData
	autoUpdater   *AutoUpdater
}

// SetMigration 绑定旧版 Electron 数据迁移上下文
func (s *ElectronAPIService) SetMigration(m *ElectronMigrationData) {
	s.migration = m
}

// MarkMigrationComplete 在前端成功写入 localStorage 后落盘迁移标记并清理后续窗口的迁移载荷
func (s *ElectronAPIService) MarkMigrationComplete() {
	if s.migration == nil || !s.migration.ShouldMigrate {
		return
	}
	keyCount := len(s.migration.LocalStorage)
	if err := writeMigrationMarker(s.migration.UserDataDir, "migrated", s.migration.SourceDir, keyCount); err != nil {
		logWarn("[migration] 写入迁移完成标记失败: " + err.Error())
	} else {
		logInfo("[migration] 已完成旧版 Electron 数据迁移")
	}
	s.migration.ShouldMigrate = false
	if s.wm != nil {
		s.wm.SetPreloadScript(buildPreloadScript(s.clientVersion, nil))
	}
}

// GetMigratedBackground 读取并返回待迁移的自定义背景图数据
func (s *ElectronAPIService) GetMigratedBackground() (*MigratedBackground, error) {
	return readMigratedBackground(s.migration)
}

// CheckForUpdates 保留旧版废弃接口兼容
func (s *ElectronAPIService) CheckForUpdates() string {
	logWarn("[common-warn] 调用了被弃用的API: check-for-updates")
	return "api deprecated"
}

// InstallUpdate 保留旧版废弃接口兼容
func (s *ElectronAPIService) InstallUpdate() string {
	logWarn("[common-warn] 调用了被弃用的API: install-update")
	return "api deprecated"
}

// WindowRestore 还原当前调用窗口
func (s *ElectronAPIService) WindowRestore(ctx context.Context) {
	s.wm.WindowRestore(mygo.CallerWindow(ctx))
}

// GetPlatform 返回与 Electron process.platform 一致的平台标识
func (s *ElectronAPIService) GetPlatform() string {
	switch runtime.GOOS {
	case "windows":
		return "win32"
	default:
		return runtime.GOOS
	}
}

// GetAppVersion 返回客户端壳版本号（如 v7）
func (s *ElectronAPIService) GetAppVersion() string {
	return s.clientVersion
}

// HTTPGet 代理发送 HTTP GET 请求并返回文本响应
func (s *ElectronAPIService) HTTPGet(ctx context.Context, url string, timeout int) (string, error) {
	return HTTPGet(ctx, url, timeout)
}

// SimulatePing 测量给定域名的网络延迟（ms）
func (s *ElectronAPIService) SimulatePing(ctx context.Context, domain string) (any, error) {
	return SimulatePing(ctx, domain)
}

// DownloadUpdatePack 下载前端热更新压缩包并解压替换重启
func (s *ElectronAPIService) DownloadUpdatePack(ctx context.Context, url string) (string, error) {
	return DownloadUpdatePack(ctx, url)
}

// DownloadAndOpen 下载新版客户端安装包并自动打开
func (s *ElectronAPIService) DownloadAndOpen(ctx context.Context, url, fileName string) (string, error) {
	return DownloadAndOpen(ctx, url, fileName)
}

// PrepareAutoUpdate 在后台静默下载、校验并准备前端或客户端自动更新
func (s *ElectronAPIService) PrepareAutoUpdate(ctx context.Context, req AutoUpdateRequest) AutoUpdateResult {
	if s.autoUpdater == nil {
		return AutoUpdateResult{Ready: false, Error: "自动更新器未初始化"}
	}
	return s.autoUpdater.PrepareAutoUpdate(ctx, req)
}

// ApplyPendingUpdate 应用已就绪的更新（重启或退出更新）
func (s *ElectronAPIService) ApplyPendingUpdate(relaunch bool) bool {
	if s.autoUpdater == nil {
		return false
	}
	return s.autoUpdater.ApplyPendingUpdate(relaunch)
}

// OpenUrlByBrowser 调用系统默认浏览器打开链接
func (s *ElectronAPIService) OpenUrlByBrowser(url string) error {
	return mygo.Shell.OpenExternal(url)
}

// CopyText 将文本写入系统剪贴板
func (s *ElectronAPIService) CopyText(text string) string {
	mygo.Clipboard.WriteText(text)
	return ""
}

// CreateNewWindow 打开或激活指定子窗口
func (s *ElectronAPIService) CreateNewWindow(id, url string, defaultWidth, defaultHeight int, title string) {
	s.wm.CreateOrFocusChildWindow(id, url, defaultWidth, defaultHeight, title)
}

// ToggleAlwaysOnTop 切换当前窗口的置顶状态
func (s *ElectronAPIService) ToggleAlwaysOnTop(ctx context.Context) {
	s.wm.ToggleAlwaysOnTop(mygo.CallerWindow(ctx))
}

// CloseAllChildWindows 关闭所有子窗口
func (s *ElectronAPIService) CloseAllChildWindows() {
	s.wm.CloseAllChildWindows()
}

// StoreSync 将状态变更广播到除发起方外的其他窗口
func (s *ElectronAPIService) StoreSync(ctx context.Context, event string, data any) {
	sender := mygo.CallerWindow(ctx)
	payload := StoreSyncPayload{Event: event, Data: data}
	for _, win := range mygo.Windows() {
		if win != nil && win != sender && !win.IsDestroyed() {
			_ = StoreSyncEvent.Emit(win, payload)
		}
	}
}

// UpdateTitleBarTheme 同步深浅色标题栏控制按钮主题
func (s *ElectronAPIService) UpdateTitleBarTheme(isDarkMode bool) {
	s.wm.UpdateTitleBarTheme(isDarkMode)
}

// OpenDevTools 打开当前窗口的开发者工具
func (s *ElectronAPIService) OpenDevTools(ctx context.Context) {
	s.wm.OpenDevTools(mygo.CallerWindow(ctx))
}

// ResetMainWindowBounds 将主程序窗口恢复到初始位置和大小
func (s *ElectronAPIService) ResetMainWindowBounds() {
	s.wm.ResetMainWindowBounds()
}

// WsAPIService 向前端暴露兼容原 window.wsApi 的 WebSocket 控制接口
type WsAPIService struct {
	client *FishXIVClient
}

// Connect 连接指定端口与密钥的本地 WebSocket 服务
func (s *WsAPIService) Connect(settings ConnectionSettings) bool {
	return s.client.Connect(settings)
}

// Disconnect 断开本地 WebSocket 连接
func (s *WsAPIService) Disconnect() {
	s.client.Disconnect()
}

// TestConnection 测试给定端口与密钥是否可用
func (s *WsAPIService) TestConnection(settings ConnectionSettings) ConnectionTestResult {
	return s.client.TestConnection(settings)
}
