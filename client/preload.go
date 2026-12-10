package main

import (
	_ "embed"
	"encoding/json"
	"strconv"
	"strings"
)

//go:embed preload.js
var preloadScriptTemplate string

type preloadMigrationPayload struct {
	LocalStorage  map[string]string `json:"localStorage,omitempty"`
	HasBackground bool              `json:"hasBackground,omitempty"`
}

// buildPreloadScript 生成注入客户端版本号与可选 Electron 迁移数据的页面预加载脚本
func buildPreloadScript(clientVer string, migration *ElectronMigrationData) string {
	script := strings.ReplaceAll(preloadScriptTemplate, "__HQHELPER_CLIENT_VERSION__", strconv.Quote(clientVer))

	migrationLiteral := "null"
	if migration != nil && migration.ShouldMigrate {
		payload := preloadMigrationPayload{
			LocalStorage:  migration.LocalStorage,
			HasBackground: migration.HasBackground,
		}
		if raw, err := json.Marshal(payload); err == nil {
			s := string(raw)
			// 转义 Unicode 行分隔符，避免内联脚本在 JS 引擎中解析异常
			s = strings.ReplaceAll(s, "\u2028", `\u2028`)
			s = strings.ReplaceAll(s, "\u2029", `\u2029`)
			migrationLiteral = s
		} else {
			logWarn("[preload] 序列化迁移载荷失败: " + err.Error())
		}
	}

	return strings.ReplaceAll(script, "__HQHELPER_MIGRATION_DATA__", migrationLiteral)
}
