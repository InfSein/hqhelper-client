package main

import (
	"log"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	appmeta "hqhelper-client"
	_ "hqhelper-client/locales"
)

var (
	// clientVersion 与 electronAppName 可通过构建脚本 -ldflags "-X main.*=..." 注入；未注入时自动从 package.json 读取
	clientVersion   = ""
	electronAppName = ""
)

// resolveRuntimeMeta 合并构建期注入参数与 package.json 元数据，确保直接运行 dev/build 也不依赖硬编码
func resolveRuntimeMeta(injectedClientVersion, injectedElectronName string, preferWorkingDir bool) (resolvedVersion, resolvedElectronName string) {
	resolvedVersion = strings.TrimSpace(injectedClientVersion)
	resolvedElectronName = strings.TrimSpace(injectedElectronName)
	if resolvedVersion != "" && resolvedElectronName != "" {
		return resolvedVersion, resolvedElectronName
	}

	meta, err := appmeta.Load(preferWorkingDir)
	if err != nil {
		logError("[main] 读取 package.json 元数据失败: " + err.Error())
		return resolvedVersion, resolvedElectronName
	}
	if resolvedVersion == "" {
		resolvedVersion = meta.ClientVersion
	}
	if resolvedElectronName == "" {
		resolvedElectronName = meta.Name
	}
	return resolvedVersion, resolvedElectronName
}

func main() {
	initLogger()

	clientVersion, electronAppName = resolveRuntimeMeta(clientVersion, electronAppName, mygo.IsDev())
	if clientVersion == "" {
		logWarn("[main] 未从 package.json 或构建参数获取到 clientVersion")
	}

	if err := registerFrontendProtocol(); err != nil {
		logError("[main] 注册前端协议失败: " + err.Error())
	}

	preloadScript := buildPreloadScript(clientVersion, nil)
	wm := NewWindowManager(preloadScript)
	wsClient := NewFishXIVClient()
	autoUpdater := NewAutoUpdater()
	electronAPI := &ElectronAPIService{
		wm:            wm,
		clientVersion: clientVersion,
		autoUpdater:   autoUpdater,
	}

	mygo.BindAs("ElectronAPI", electronAPI)
	mygo.BindAs("WsAPI", &WsAPIService{
		client: wsClient,
	})

	// Windows/Linux 移除默认顶部菜单栏以保持与原 Electron 隐藏标题栏一致的界面；macOS 保留默认应用菜单与快捷键
	if runtime.GOOS != "darwin" {
		mygo.App.SetMenu(nil)
	}

	mygo.App.WhenReady(func() {
		// 清理上一次更新遗留的备份与安装包缓存
		autoUpdater.CleanupAfterStartup()
		// 仅在应用就绪后执行数据迁移探测，避免 mygo generate 生成代码阶段误写入状态文件
		migration := prepareElectronMigration()
		if migration.ShouldMigrate {
			electronAPI.SetMigration(migration)
			wm.SetPreloadScript(buildPreloadScript(clientVersion, migration))
		}
		wm.CreateMainWindow()
	})

	mygo.App.OnBeforeQuit(func(_ *mygo.QuitEvent) {
		wsClient.Disconnect()
		wm.UnregisterShortcuts()
		autoUpdater.TriggerPendingUpdateOnQuit()
	})

	mygo.App.OnWindowAllClosed(func() {
		if runtime.GOOS != "darwin" {
			mygo.App.Quit()
		}
	})

	mygo.App.OnActivate(func(hasVisibleWindows bool) {
		if !hasVisibleWindows {
			wm.CreateMainWindow()
		}
	})

	if err := mygo.App.Run(); err != nil {
		logError("[main] 应用运行异常退出: " + err.Error())
		log.Fatal(err)
	}
}
