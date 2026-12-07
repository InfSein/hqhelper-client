package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
)

const baseHashFileName = ".hqhelper-base-hash"

// bundledStaticDir 返回随客户端安装包分发的内置前端目录路径
func bundledStaticDir() (string, error) {
	resDir, err := mygo.App.Path(mygo.PathResources)
	if err != nil {
		return "", err
	}
	return filepath.Join(resDir, "dist"), nil
}

// userStaticDir 返回用户数据目录下的热更新前端目录路径
func userStaticDir() (string, error) {
	userDir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return "", err
	}
	return filepath.Join(userDir, "static-pages"), nil
}

// fileSHA256 计算指定文件的 SHA-256 十六进制摘要
func fileSHA256(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// resolveStaticPagesDir 解析当前应提供服务的前端静态资源目录
func resolveStaticPagesDir() (string, error) {
	if mygo.IsDev() {
		if cwd, err := os.Getwd(); err == nil {
			devDist := filepath.Join(cwd, "hqhelper", "dist")
			if _, statErr := os.Stat(filepath.Join(devDist, "index.html")); statErr == nil {
				return devDist, nil
			}
		}
	}

	bundledDir, err := bundledStaticDir()
	if err != nil {
		return "", err
	}
	userDir, err := userStaticDir()
	if err == nil {
		userIndex := filepath.Join(userDir, "index.html")
		if _, statErr := os.Stat(userIndex); statErr == nil {
			// 仅当热更新记录的基底哈希与当前客户端内置包一致时使用用户目录，避免新版客户端被旧热更覆盖
			bundledHash, hashErr := fileSHA256(filepath.Join(bundledDir, "index.html"))
			savedHashBytes, readErr := os.ReadFile(filepath.Join(userDir, baseHashFileName))
			if hashErr == nil && readErr == nil && strings.TrimSpace(string(savedHashBytes)) == bundledHash {
				return userDir, nil
			}
		}
	}
	return bundledDir, nil
}

// registerFrontendProtocol 注册 mygo:// 自定义协议用于托管本地前端静态页面
func registerFrontendProtocol() error {
	staticDir, err := resolveStaticPagesDir()
	if err != nil {
		return fmt.Errorf("解析前端资源目录失败: %w", err)
	}
	indexPath := filepath.Join(staticDir, "index.html")
	if _, statErr := os.Stat(indexPath); statErr != nil {
		logError("[main] index.html not found at: " + indexPath)
	} else {
		logInfo("[main] serving static pages from: " + staticDir)
	}

	fsHandler := mygo.FileServer(os.DirFS(staticDir))
	isDev := mygo.IsDev()
	return mygo.Protocol.Handle("mygo", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isDev {
			w.Header().Set("Cache-Control", "no-store")
		}
		fsHandler.ServeHTTP(w, r)
	}))
}

// isDirWritable 探测目标目录是否可写，用于判断 Windows/Linux 下是否可直接原地热替换
func isDirWritable(dir string) bool {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false
	}
	probe, err := os.CreateTemp(dir, ".write-probe-*")
	if err != nil {
		return false
	}
	name := probe.Name()
	_ = probe.Close()
	_ = os.Remove(name)
	return true
}

// resolveUpdateTargetDir 决定前端热更新包的写入目标目录
func resolveUpdateTargetDir() (targetDir string, writeBaseHash bool, bundledHash string, err error) {
	bundledDir, err := bundledStaticDir()
	if err != nil {
		return "", false, "", err
	}
	bundledHash, _ = fileSHA256(filepath.Join(bundledDir, "index.html"))

	userDir, err := userStaticDir()
	if err != nil {
		return "", false, "", err
	}

	// macOS 必须写入用户数据目录以保持 .app 应用包签名完整性
	if runtime.GOOS == "darwin" {
		return userDir, true, bundledHash, nil
	}
	if isDirWritable(bundledDir) {
		return bundledDir, false, bundledHash, nil
	}
	return userDir, true, bundledHash, nil
}
