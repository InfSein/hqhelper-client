package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

const (
	autoUpdateDirName      = "auto-update"
	autoUpdateIdleTimeout  = 30 * time.Second
	minWindowsInstallerLen = 64 * 1024
)

// AutoUpdateRequest 描述前端发起的后台静默更新任务参数
type AutoUpdateRequest struct {
	Kind     string   `json:"kind"`
	Version  string   `json:"version"`
	URLs     []string `json:"urls"`
	FileName string   `json:"fileName,omitempty"`
}

// AutoUpdateResult 返回后台静默更新的最终就绪状态
type AutoUpdateResult struct {
	Ready   bool   `json:"ready"`
	Kind    string `json:"kind,omitempty"`
	Version string `json:"version,omitempty"`
	Error   string `json:"error,omitempty"`
}

// pendingUpdateState 保存内存中已就绪、待重启或退出时生效的更新上下文
type pendingUpdateState struct {
	Kind          string
	Version       string
	InstallerPath string
	ReadyMetaPath string
	MacReplaced   bool
	Applied       bool
}

// AutoUpdater 管理客户端与前端的静默自动更新、防并发重入与退出触发逻辑
type AutoUpdater struct {
	mu       sync.Mutex
	inFlight bool
	pending  *pendingUpdateState
}

// NewAutoUpdater 创建自动更新管理器实例
func NewAutoUpdater() *AutoUpdater {
	return &AutoUpdater{}
}

// CleanupAfterStartup 在应用启动就绪后执行上次更新遗留备份的安全清理
func (u *AutoUpdater) CleanupAfterStartup() {
	userDir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return
	}
	cleanupPlatformUpdateArtifacts(userDir)
}

// PrepareAutoUpdate 按规则在后台静默下载、校验并准备前端或客户端更新
func (u *AutoUpdater) PrepareAutoUpdate(ctx context.Context, req AutoUpdateRequest) AutoUpdateResult {
	kind := strings.TrimSpace(req.Kind)
	version := strings.TrimSpace(req.Version)
	urls := sanitizeCandidateURLs(req.URLs)

	if kind != "client" && kind != "frontend" {
		return AutoUpdateResult{Ready: false, Error: "不支持的更新类型: " + kind}
	}
	if version == "" || len(urls) == 0 {
		return AutoUpdateResult{Ready: false, Error: "缺少目标版本号或有效下载地址"}
	}

	u.mu.Lock()
	if u.pending != nil {
		// 遵循“客户端与前端同时有更新则优先客户端”的规则：客户端更新已就绪时不再降级为前端更新
		if u.pending.Kind == "client" && kind == "frontend" {
			res := AutoUpdateResult{Ready: true, Kind: u.pending.Kind, Version: u.pending.Version}
			u.mu.Unlock()
			return res
		}
		if u.pending.Kind == kind && u.pending.Version == version && !u.pending.Applied {
			res := AutoUpdateResult{Ready: true, Kind: u.pending.Kind, Version: u.pending.Version}
			u.mu.Unlock()
			return res
		}
	}
	if u.inFlight {
		u.mu.Unlock()
		return AutoUpdateResult{Ready: false, Error: "已有自动更新任务正在进行"}
	}
	u.inFlight = true
	u.mu.Unlock()

	defer func() {
		u.mu.Lock()
		u.inFlight = false
		u.mu.Unlock()
	}()

	userDir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		logWarn("[auto-update] 获取用户数据目录失败: " + err.Error())
		return AutoUpdateResult{Ready: false, Error: err.Error()}
	}

	req.Kind = kind
	req.Version = version
	req.URLs = urls

	var (
		nextState *pendingUpdateState
		prepErr   error
	)
	if kind == "client" {
		logInfo("[auto-update] 开始后台准备客户端更新，目标版本: " + version)
		nextState, prepErr = preparePlatformClientUpdate(ctx, userDir, req)
	} else {
		logInfo("[auto-update] 开始后台准备前端资源更新，目标版本: " + version)
		nextState, prepErr = prepareFrontendAutoUpdate(ctx, userDir, req)
	}

	if prepErr != nil {
		logWarn("[auto-update] 后台准备更新失败(" + kind + "): " + prepErr.Error())
		return AutoUpdateResult{Ready: false, Error: prepErr.Error()}
	}

	u.mu.Lock()
	u.pending = nextState
	u.mu.Unlock()

	logInfo("[auto-update] 新版本已就绪(" + nextState.Kind + " " + nextState.Version + ")")
	return AutoUpdateResult{
		Ready:   true,
		Kind:    nextState.Kind,
		Version: nextState.Version,
	}
}

// ApplyPendingUpdate 应用已就绪的更新；relaunch 为 true 时重启应用，false 时在退出阶段静默执行
func (u *AutoUpdater) ApplyPendingUpdate(relaunch bool) bool {
	u.mu.Lock()
	if u.pending == nil || u.pending.Applied {
		u.mu.Unlock()
		return false
	}
	state := *u.pending
	u.pending.Applied = true
	u.mu.Unlock()

	if state.Kind == "frontend" || state.MacReplaced {
		if relaunch {
			logInfo("[auto-update] 即将重启应用以启用新版本(" + state.Kind + " " + state.Version + ")")
			go func() {
				time.Sleep(150 * time.Millisecond)
				mygo.App.Relaunch()
			}()
		}
		return true
	}

	if state.Kind == "client" && state.InstallerPath != "" {
		userDir, err := mygo.App.Path(mygo.PathUserData)
		if err != nil {
			u.resetApplied()
			logError("[auto-update] 无法获取用户数据目录以启动安装守护: " + err.Error())
			return false
		}
		if err := applyPlatformClientUpdate(userDir, state, relaunch); err != nil {
			u.resetApplied()
			logError("[auto-update] 启动客户端更新安装器失败: " + err.Error())
			return false
		}
		if relaunch {
			logInfo("[auto-update] 客户端安装守护已就绪，正在退出当前进程以完成更新并重启")
			go func() {
				time.Sleep(150 * time.Millisecond)
				mygo.App.Quit()
			}()
		} else {
			logInfo("[auto-update] 已在应用退出时触发后台静默客户端更新")
		}
		return true
	}

	u.resetApplied()
	return false
}

// TriggerPendingUpdateOnQuit 在应用正常退出时触发尚未应用的客户端更新（用户此前选择了“稍后再说”）
func (u *AutoUpdater) TriggerPendingUpdateOnQuit() {
	u.mu.Lock()
	shouldTrigger := u.pending != nil && !u.pending.Applied && u.pending.Kind == "client" && u.pending.InstallerPath != ""
	u.mu.Unlock()
	if !shouldTrigger {
		return
	}
	u.ApplyPendingUpdate(false)
}

func (u *AutoUpdater) resetApplied() {
	u.mu.Lock()
	if u.pending != nil {
		u.pending.Applied = false
	}
	u.mu.Unlock()
}

// prepareFrontendAutoUpdate 下载并校验前端热更新包，写入非当前运行槽位并原子提交
func prepareFrontendAutoUpdate(ctx context.Context, userDir string, req AutoUpdateRequest) (*pendingUpdateState, error) {
	bundledDir, err := bundledStaticDir()
	if err != nil {
		return nil, fmt.Errorf("解析内置前端目录失败: %w", err)
	}
	currentSlot, _ := getRunningStaticInfo()
	return prepareFrontendAutoUpdateIn(ctx, bundledDir, userDir, currentSlot, req)
}

func prepareFrontendAutoUpdateIn(ctx context.Context, bundledDir, userDir, currentSlot string, req AutoUpdateRequest) (*pendingUpdateState, error) {
	workDir := filepath.Join(userDir, autoUpdateDirName, "frontend")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return nil, err
	}

	stamp := fmt.Sprintf("%d", time.Now().UnixNano())
	zipPath := filepath.Join(workDir, "static-pages-"+stamp+".zip")
	extractDir := filepath.Join(workDir, "extract-"+stamp)
	defer func() {
		_ = os.Remove(zipPath)
		_ = os.RemoveAll(extractDir)
	}()

	if err := downloadFileSilentFromCandidates(ctx, req.URLs, zipPath); err != nil {
		return nil, fmt.Errorf("下载前端更新包失败: %w", err)
	}

	if err := extractZipFile(zipPath, extractDir); err != nil {
		return nil, fmt.Errorf("解压前端更新包失败: %w", err)
	}

	extractedDir := filepath.Join(extractDir, "dist")
	if _, statErr := os.Stat(filepath.Join(extractedDir, "index.html")); statErr != nil {
		extractedDir = extractDir
	}

	targetSlot, err := installFrontendToInactiveSlot(extractedDir, bundledDir, userDir, currentSlot, req.Version)
	if err != nil {
		return nil, err
	}
	logInfo("[auto-update] 前端资源已写入备用槽位并原子切换: " + targetSlot)

	return &pendingUpdateState{
		Kind:    "frontend",
		Version: req.Version,
	}, nil
}

// sanitizeCandidateURLs 过滤非法地址并保持原始优先级去重
func sanitizeCandidateURLs(rawURLs []string) []string {
	seen := make(map[string]struct{}, len(rawURLs))
	result := make([]string, 0, len(rawURLs))
	for _, raw := range rawURLs {
		u := strings.TrimSpace(raw)
		if u == "" {
			continue
		}
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			continue
		}
		if _, ok := seen[u]; ok {
			continue
		}
		seen[u] = struct{}{}
		result = append(result, u)
	}
	return result
}

// sanitizeVersionPath 将版本号转换为安全的本地目录名片段
func sanitizeVersionPath(version string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(version) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "._-")
	if out == "" {
		return "latest"
	}
	return out
}

// downloadFileSilentFromCandidates 按优先级依次尝试从候选下载地址静默下载文件，支持故障自动切换镜像
func downloadFileSilentFromCandidates(ctx context.Context, urls []string, destPath string) error {
	var lastErr error
	for idx, rawURL := range urls {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := downloadFileSilent(ctx, rawURL, destPath); err == nil {
			return nil
		} else {
			lastErr = err
			logWarn(fmt.Sprintf("[auto-update] 候选源 %d/%d 下载失败 (%s): %v", idx+1, len(urls), rawURL, err))
		}
	}
	if lastErr == nil {
		return errors.New("没有可用的下载地址")
	}
	return lastErr
}

// downloadFileSilent 流式静默下载到临时 .part 文件并校验完整性后再原子重命名
func downloadFileSilent(ctx context.Context, rawURL, destPath string) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}

	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// 若响应头或数据流长时间停滞，自动取消当前连接以便快速切换备用源
	idleTimer := time.AfterFunc(autoUpdateIdleTimeout, cancel)
	defer idleTimer.Stop()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}

	resp, err := newHTTPClient(0).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP 状态码异常: %d", resp.StatusCode)
	}

	partPath := destPath + ".part"
	_ = os.Remove(partPath)

	out, err := os.OpenFile(partPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	cleanupPart := true
	defer func() {
		_ = out.Close()
		if cleanupPart {
			_ = os.Remove(partPath)
		}
	}()

	var written int64
	buf := make([]byte, 32*1024)
	for {
		idleTimer.Reset(autoUpdateIdleTimeout)
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := out.Write(buf[:n]); wErr != nil {
				return wErr
			}
			written += int64(n)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}

	if written <= 0 {
		return errors.New("下载文件为空")
	}
	if resp.ContentLength > 0 && written != resp.ContentLength {
		return fmt.Errorf("下载长度不完整: 期望 %d 字节，实际 %d 字节", resp.ContentLength, written)
	}

	if err := out.Sync(); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}

	_ = os.Remove(destPath)
	if err := os.Rename(partPath, destPath); err != nil {
		return err
	}
	cleanupPart = false
	return nil
}

// validateWindowsInstallerFile 校验下载的 Windows 安装包体积与 PE 可执行文件头，防止误下载错误页面或残缺文件
func validateWindowsInstallerFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() || info.Size() < minWindowsInstallerLen {
		return fmt.Errorf("安装包体积异常(%d 字节)", info.Size())
	}

	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	dosHeader := make([]byte, 64)
	if _, err := io.ReadFull(f, dosHeader); err != nil {
		return fmt.Errorf("读取 PE DOS 头失败: %w", err)
	}
	if dosHeader[0] != 'M' || dosHeader[1] != 'Z' {
		return errors.New("文件不是有效的 Windows 可执行文件(缺少 MZ 标识)")
	}

	peOffset := int64(binary.LittleEndian.Uint32(dosHeader[60:64]))
	if peOffset < 64 || peOffset+4 > info.Size() {
		return errors.New("PE 头偏移量非法")
	}
	if _, err := f.Seek(peOffset, io.SeekStart); err != nil {
		return err
	}
	peSig := make([]byte, 4)
	if _, err := io.ReadFull(f, peSig); err != nil {
		return err
	}
	if peSig[0] != 'P' || peSig[1] != 'E' || peSig[2] != 0 || peSig[3] != 0 {
		return errors.New("文件缺少有效的 PE 签名")
	}
	return nil
}
