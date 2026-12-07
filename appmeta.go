package appmeta

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

//go:embed package.json
var embeddedPackageJSON []byte

// PackageMeta 保存从根目录 package.json 解析出的客户端构建与运行时元数据
type PackageMeta struct {
	Name          string `json:"name"`
	ProductName   string `json:"productName"`
	Slug          string `json:"slug"`
	AppID         string `json:"appId"`
	Version       string `json:"version"`
	ClientVersion string `json:"clientVersion"`
}

// Parse 解析给定 package.json 字节流并清洗各元数据字段
func Parse(raw []byte) (PackageMeta, error) {
	var meta PackageMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return PackageMeta{}, fmt.Errorf("解析 package.json 失败: %w", err)
	}
	meta.Name = strings.TrimSpace(meta.Name)
	meta.ProductName = strings.TrimSpace(meta.ProductName)
	meta.Slug = strings.TrimSpace(meta.Slug)
	meta.AppID = strings.TrimSpace(meta.AppID)
	meta.Version = strings.TrimSpace(meta.Version)
	meta.ClientVersion = strings.TrimSpace(meta.ClientVersion)
	if meta.ProductName == "" {
		meta.ProductName = meta.Name
	}
	return meta, nil
}

// Load 加载应用元数据；当 preferWorkingDir 为 true（如 dev 模式）时优先读取工作目录中的 package.json
func Load(preferWorkingDir bool) (PackageMeta, error) {
	if preferWorkingDir {
		if cwd, err := os.Getwd(); err == nil {
			pkgPath := filepath.Join(cwd, "package.json")
			if raw, readErr := os.ReadFile(pkgPath); readErr == nil {
				if meta, parseErr := Parse(raw); parseErr == nil {
					return meta, nil
				}
			}
		}
	}
	return Parse(embeddedPackageJSON)
}
