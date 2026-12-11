package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/egoist/mygo"
)

const (
	baseHashFileName     = ".hqhelper-base-hash"
	staticSlotsDirName   = "static-pages-slots"
	slotStateFileName    = "state.json"
	slotIncompleteMarker = ".incomplete"
	slotNameA            = "slot-a"
	slotNameB            = "slot-b"
)

// staticSlotState 记录前端热更新双槽激活状态，用于无感切换与损坏回滚
type staticSlotState struct {
	ActiveSlot   string `json:"activeSlot"`
	PreviousSlot string `json:"previousSlot,omitempty"`
	BaseHash     string `json:"baseHash"`
	Version      string `json:"version,omitempty"`
}

var (
	runningStaticMu   sync.Mutex
	runningStaticSlot string
	runningStaticDir  string
)

// bundledStaticDir 返回随客户端安装包分发的内置前端目录路径
func bundledStaticDir() (string, error) {
	resDir, err := mygo.App.Path(mygo.PathResources)
	if err != nil {
		return "", err
	}
	return filepath.Join(resDir, "dist"), nil
}

// userStaticDir 返回旧版用户数据目录下的热更新前端目录路径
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

func isValidSlotName(name string) bool {
	return name == slotNameA || name == slotNameB
}

func getRunningStaticInfo() (slot string, dir string) {
	runningStaticMu.Lock()
	defer runningStaticMu.Unlock()
	return runningStaticSlot, runningStaticDir
}

func setRunningStaticInfo(slot, dir string) {
	runningStaticMu.Lock()
	runningStaticSlot = slot
	runningStaticDir = dir
	runningStaticMu.Unlock()
}

// validateStaticDir 校验前端静态资源目录是否完整可用，防止残缺或半写入文件导致白屏
func validateStaticDir(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return fmt.Errorf("静态资源目录为空")
	}
	if _, err := os.Stat(filepath.Join(dir, slotIncompleteMarker)); err == nil {
		return fmt.Errorf("静态资源目录存在未完成写入标记")
	}
	indexPath := filepath.Join(dir, "index.html")
	info, err := os.Stat(indexPath)
	if err != nil {
		return fmt.Errorf("缺少 index.html: %w", err)
	}
	if info.IsDir() || info.Size() == 0 {
		return fmt.Errorf("index.html 为空或非法")
	}
	raw, err := os.ReadFile(indexPath)
	if err != nil {
		return fmt.Errorf("读取 index.html 失败: %w", err)
	}
	lower := strings.ToLower(string(raw))
	if !strings.Contains(lower, "<html") && !strings.Contains(lower, "<!doctype") && !strings.Contains(lower, "<body") && !strings.Contains(lower, "<div") {
		return fmt.Errorf("index.html 内容不完整")
	}
	// 若包含 assets 目录则确认其非空，避免只写入壳页面缺少资源
	assetsDir := filepath.Join(dir, "assets")
	if assetsInfo, statErr := os.Stat(assetsDir); statErr == nil && assetsInfo.IsDir() {
		entries, readErr := os.ReadDir(assetsDir)
		if readErr != nil || len(entries) == 0 {
			return fmt.Errorf("assets 静态资源目录为空或不可读")
		}
	}
	return nil
}

func readSlotState(slotsDir string) (*staticSlotState, error) {
	data, err := os.ReadFile(filepath.Join(slotsDir, slotStateFileName))
	if err != nil {
		return nil, err
	}
	var state staticSlotState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, err
	}
	return &state, nil
}

// writeFileAtomic 通过临时文件落盘再原子重命名，避免写入中断导致状态文件损坏
func writeFileAtomic(destPath string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}
	tmpPath := destPath + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func writeSlotState(slotsDir string, state staticSlotState) error {
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(slotsDir, slotStateFileName), raw, 0o644)
}

// resolveStaticPagesDirIn 根据内置前端目录与用户数据目录解析当前可用静态目录，支持损坏自动回滚
func resolveStaticPagesDirIn(bundledDir, userDataDir string) (resolvedDir string, activeSlot string) {
	bundledHash, hashErr := fileSHA256(filepath.Join(bundledDir, "index.html"))

	if userDataDir != "" && hashErr == nil && bundledHash != "" {
		slotsDir := filepath.Join(userDataDir, staticSlotsDirName)
		if state, err := readSlotState(slotsDir); err == nil {
			if strings.TrimSpace(state.BaseHash) != bundledHash {
				// 客户端已更新导致内置基底变更，清理旧热更槽位并启用新版内置前端
				logInfo("[static-pages] 检测到客户端内置前端已变化，清理过期热更新槽位")
				_ = os.RemoveAll(slotsDir)
			} else {
				if isValidSlotName(state.ActiveSlot) {
					activeDir := filepath.Join(slotsDir, state.ActiveSlot)
					if valErr := validateStaticDir(activeDir); valErr == nil {
						return activeDir, state.ActiveSlot
					} else {
						logWarn("[static-pages] 当前热更新槽位损坏(" + state.ActiveSlot + "): " + valErr.Error() + "，尝试自动回滚")
					}
				}
				// 当前槽位不可用，尝试自动回滚到上一可用槽位
				if isValidSlotName(state.PreviousSlot) && state.PreviousSlot != state.ActiveSlot {
					prevDir := filepath.Join(slotsDir, state.PreviousSlot)
					if valErr := validateStaticDir(prevDir); valErr == nil {
						rolledBack := staticSlotState{
							ActiveSlot:   state.PreviousSlot,
							PreviousSlot: "",
							BaseHash:     bundledHash,
						}
						if saveErr := writeSlotState(slotsDir, rolledBack); saveErr != nil {
							logWarn("[static-pages] 持久化回滚状态失败: " + saveErr.Error())
						}
						logInfo("[static-pages] 已自动回滚到上一可用槽位: " + state.PreviousSlot)
						return prevDir, state.PreviousSlot
					} else {
						logWarn("[static-pages] 备用热更新槽位同样损坏(" + state.PreviousSlot + "): " + valErr.Error())
					}
				}
				// 双槽均不可用时，清理无效状态并安全回退到内置前端
				logWarn("[static-pages] 热更新槽位均不可用，回退到内置前端资源")
				_ = os.Remove(filepath.Join(slotsDir, slotStateFileName))
			}
		}

		// 兼容旧版单目录热更新缓存（userData/static-pages）
		legacyDir := filepath.Join(userDataDir, "static-pages")
		savedHashBytes, readErr := os.ReadFile(filepath.Join(legacyDir, baseHashFileName))
		if readErr == nil && strings.TrimSpace(string(savedHashBytes)) == bundledHash {
			if valErr := validateStaticDir(legacyDir); valErr == nil {
				return legacyDir, ""
			}
		}
	}

	return bundledDir, ""
}

// installFrontendToInactiveSlot 将校验后的新前端写入非当前运行的空闲槽位并原子切换状态，失败时零影响
func installFrontendToInactiveSlot(extractedDir, bundledDir, userDataDir, currentSlot, version string) (string, error) {
	if err := validateStaticDir(extractedDir); err != nil {
		return "", fmt.Errorf("前端更新包校验失败: %w", err)
	}
	bundledHash, err := fileSHA256(filepath.Join(bundledDir, "index.html"))
	if err != nil {
		return "", fmt.Errorf("读取内置前端基底校验值失败: %w", err)
	}
	if strings.TrimSpace(userDataDir) == "" {
		return "", fmt.Errorf("用户数据目录无效")
	}

	slotsDir := filepath.Join(userDataDir, staticSlotsDirName)
	if err := os.MkdirAll(slotsDir, 0o755); err != nil {
		return "", wrapPermError(err)
	}

	targetSlot := slotNameA
	if currentSlot == slotNameA {
		targetSlot = slotNameB
	}
	targetDir := filepath.Join(slotsDir, targetSlot)

	// 清空目标空闲槽位并标记未完成，写入完成后再移除标记
	if err := os.RemoveAll(targetDir); err != nil {
		return "", wrapPermError(err)
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return "", wrapPermError(err)
	}
	markerPath := filepath.Join(targetDir, slotIncompleteMarker)
	if err := os.WriteFile(markerPath, []byte("staging"), 0o644); err != nil {
		_ = os.RemoveAll(targetDir)
		return "", wrapPermError(err)
	}

	if err := syncDir(extractedDir, targetDir); err != nil {
		_ = os.RemoveAll(targetDir)
		return "", err
	}
	if err := os.Remove(markerPath); err != nil && !os.IsNotExist(err) {
		_ = os.RemoveAll(targetDir)
		return "", wrapPermError(err)
	}
	if err := validateStaticDir(targetDir); err != nil {
		_ = os.RemoveAll(targetDir)
		return "", fmt.Errorf("写入后的静态资源完整性校验失败: %w", err)
	}

	prevSlot := ""
	if isValidSlotName(currentSlot) && currentSlot != targetSlot {
		prevSlot = currentSlot
	} else if oldState, readErr := readSlotState(slotsDir); readErr == nil &&
		strings.TrimSpace(oldState.BaseHash) == bundledHash &&
		isValidSlotName(oldState.ActiveSlot) &&
		oldState.ActiveSlot != targetSlot {
		prevSlot = oldState.ActiveSlot
	}

	nextState := staticSlotState{
		ActiveSlot:   targetSlot,
		PreviousSlot: prevSlot,
		BaseHash:     bundledHash,
		Version:      strings.TrimSpace(version),
	}
	if err := writeSlotState(slotsDir, nextState); err != nil {
		_ = os.RemoveAll(targetDir)
		return "", fmt.Errorf("提交前端热更新状态失败: %w", err)
	}

	return targetSlot, nil
}

// resolveStaticPagesDir 解析当前应提供服务的前端静态资源目录
func resolveStaticPagesDir() (string, error) {
	if mygo.IsDev() {
		if cwd, err := os.Getwd(); err == nil {
			devDist := filepath.Join(cwd, "hqhelper", "dist")
			if _, statErr := os.Stat(filepath.Join(devDist, "index.html")); statErr == nil {
				setRunningStaticInfo("", devDist)
				return devDist, nil
			}
		}
	}

	bundledDir, err := bundledStaticDir()
	if err != nil {
		return "", err
	}
	userDataDir, _ := mygo.App.Path(mygo.PathUserData)
	resolvedDir, activeSlot := resolveStaticPagesDirIn(bundledDir, userDataDir)
	setRunningStaticInfo(activeSlot, resolvedDir)
	return resolvedDir, nil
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

// isDirWritable 探测目标目录是否可写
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

