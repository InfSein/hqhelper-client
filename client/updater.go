package main

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/netproxy"
)

// DownloadProgressInfo 对应前端 env.electron.d.ts 中的下载进度结构
type DownloadProgressInfo struct {
	Total      string `json:"total,omitempty"`
	Downloaded string `json:"downloaded,omitempty"`
	Speed      string `json:"speed,omitempty"`
}

// ProgressError 对应前端 env.electron.d.ts 中的错误结构
type ProgressError struct {
	Msg     string `json:"msg"`
	Onstage string `json:"onstage"`
}

// ProgressData 对应前端 env.electron.d.ts 中的更新进度事件载荷
type ProgressData struct {
	Stage    string                `json:"stage"`
	Progress *DownloadProgressInfo `json:"progress"`
	Error    *ProgressError        `json:"error,omitempty"`
}

const simulatePingTimeout = 3 * time.Second

var (
	sharedHTTPTransport = netproxy.Transport()
	pingHTTPTransport   = newPingHTTPTransport()
)

func newPingHTTPTransport() *http.Transport {
	t := sharedHTTPTransport.Clone()
	// 测速每次建立新连接，避免复用空闲连接导致延迟失真
	t.DisableKeepAlives = true
	return t
}

func newHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Transport: sharedHTTPTransport,
		Timeout:   timeout,
	}
}

func newPingHTTPClient() *http.Client {
	return &http.Client{
		Transport: pingHTTPTransport,
		// 仅测量首跳可达性，不跟随重定向以免叠加额外耗时或偏离目标站
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// HTTPGet 发送 GET 请求并返回文本响应，状态码异常时按 Axios 风格报错以兼容前端解析
func HTTPGet(ctx context.Context, targetURL string, timeoutMs int) (string, error) {
	if timeoutMs <= 0 {
		timeoutMs = 3000
	}
	reqCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", err
	}

	resp, err := newHTTPClient(0).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("AxiosError: Request failed with status code %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	return string(body), nil
}

// normalizePingURL 将域名或地址规范化为 HTTP(S) 测速地址，未指定协议时默认使用 https
func normalizePingURL(rawHost string) (string, bool) {
	target := strings.TrimSpace(rawHost)
	if target == "" {
		return "", false
	}
	if !strings.Contains(target, "://") {
		target = "https://" + target
	}
	parsed, err := url.Parse(target)
	if err != nil || parsed.Hostname() == "" {
		return "", false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", false
	}
	return parsed.String(), true
}

// SimulatePing 经由系统代理（若启用）发送 HTTP HEAD 请求测量目标延迟（ms），失败时返回 "timeout" 或 "error"
func SimulatePing(ctx context.Context, rawHost string) (any, error) {
	targetURL, ok := normalizePingURL(rawHost)
	if !ok {
		return "error", nil
	}

	reqCtx, cancel := context.WithTimeout(ctx, simulatePingTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodHead, targetURL, nil)
	if err != nil {
		return "error", nil
	}

	start := time.Now()
	resp, err := newPingHTTPClient().Do(req)
	if err != nil {
		var netErr net.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
			return "timeout", nil
		}
		return "error", nil
	}
	defer resp.Body.Close()

	// 网关超时、代理鉴权失败或 5xx 服务端异常视为不可达，避免经由 HTTP 代理访问失效站点时误报成功
	if resp.StatusCode == http.StatusGatewayTimeout {
		return "timeout", nil
	}
	if resp.StatusCode == http.StatusProxyAuthRequired || resp.StatusCode >= http.StatusInternalServerError {
		return "error", nil
	}
	return time.Since(start).Milliseconds(), nil
}

func emitUpdateProgress(win *mygo.Window, stage string, progress *DownloadProgressInfo, errInfo *ProgressError) {
	if progress == nil {
		progress = &DownloadProgressInfo{}
	}
	payload := ProgressData{
		Stage:    stage,
		Progress: progress,
		Error:    errInfo,
	}
	if win != nil && !win.IsDestroyed() {
		_ = UpdateProgressEvent.Emit(win, payload)
		return
	}
	_ = UpdateProgressEvent.Broadcast(payload)
}

// downloadFileWithProgress 流式下载指定 URL 到本地文件并节流推送下载进度
func downloadFileWithProgress(ctx context.Context, win *mygo.Window, rawURL, destPath string) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}

	resp, err := newHTTPClient(0).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("AxiosError: Request failed with status code %d", resp.StatusCode)
	}

	out, err := os.Create(destPath)
	if err != nil {
		return err
	}
	cleanupOnErr := true
	defer func() {
		_ = out.Close()
		if cleanupOnErr {
			_ = os.Remove(destPath)
		}
	}()

	totalBytes := resp.ContentLength
	var downloadedBytes int64
	lastEmit := time.Now()
	lastBytes := int64(0)
	buf := make([]byte, 32*1024)

	sendTick := func(now time.Time) {
		elapsed := now.Sub(lastEmit).Seconds()
		speed := 0.0
		if elapsed > 0 {
			speed = float64(downloadedBytes-lastBytes) / (1024 * 1024) / elapsed
		}
		totalMB := -1.0 / (1024 * 1024)
		if totalBytes >= 0 {
			totalMB = float64(totalBytes) / (1024 * 1024)
		}
		emitUpdateProgress(win, "downloading", &DownloadProgressInfo{
			Total:      fmt.Sprintf("%.2f", totalMB),
			Downloaded: fmt.Sprintf("%.2f", float64(downloadedBytes)/(1024*1024)),
			Speed:      fmt.Sprintf("%.2f", speed),
		}, nil)
		lastEmit = now
		lastBytes = downloadedBytes
	}

	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := out.Write(buf[:n]); wErr != nil {
				return wErr
			}
			downloadedBytes += int64(n)
			if now := time.Now(); now.Sub(lastEmit) >= 150*time.Millisecond {
				sendTick(now)
			}
		}
		if readErr == io.EOF {
			sendTick(time.Now())
			break
		}
		if readErr != nil {
			return readErr
		}
	}

	if err := out.Close(); err != nil {
		return err
	}
	cleanupOnErr = false
	return nil
}

// extractZipFile 将压缩包安全解压到目标目录，并防范 Zip Slip 路径穿越
func extractZipFile(zipPath, destDir string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer r.Close()

	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}
	cleanDest := filepath.Clean(destDir) + string(filepath.Separator)

	for _, f := range r.File {
		targetPath := filepath.Join(destDir, f.Name)
		cleanTarget := filepath.Clean(targetPath)
		if cleanTarget != filepath.Clean(destDir) && !strings.HasPrefix(cleanTarget, cleanDest) {
			return fmt.Errorf("非法压缩包路径: %s", f.Name)
		}

		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(cleanTarget, 0o755); err != nil {
				return err
			}
			continue
		}

		if err := os.MkdirAll(filepath.Dir(cleanTarget), 0o755); err != nil {
			return err
		}

		srcFile, err := f.Open()
		if err != nil {
			return err
		}
		dstFile, err := os.OpenFile(cleanTarget, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			_ = srcFile.Close()
			return err
		}
		_, copyErr := io.Copy(dstFile, srcFile)
		closeDstErr := dstFile.Close()
		_ = srcFile.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeDstErr != nil {
			return closeDstErr
		}
	}
	return nil
}

// syncDir 将源目录完整同步到目标目录，并清理目标目录中已不存在的旧文件
func syncDir(srcDir, dstDir string) error {
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return wrapPermError(err)
	}

	srcEntries, err := os.ReadDir(srcDir)
	if err != nil {
		return err
	}
	srcSet := make(map[string]struct{}, len(srcEntries))

	for _, entry := range srcEntries {
		name := entry.Name()
		srcSet[name] = struct{}{}
		srcPath := filepath.Join(srcDir, name)
		dstPath := filepath.Join(dstDir, name)

		if entry.IsDir() {
			if err := syncDir(srcPath, dstPath); err != nil {
				return err
			}
			continue
		}

		if err := copyFileAtomic(srcPath, dstPath); err != nil {
			return wrapPermError(err)
		}
	}

	dstEntries, err := os.ReadDir(dstDir)
	if err != nil {
		return wrapPermError(err)
	}
	for _, entry := range dstEntries {
		name := entry.Name()
		if name == baseHashFileName {
			continue
		}
		if _, exists := srcSet[name]; !exists {
			if err := os.RemoveAll(filepath.Join(dstDir, name)); err != nil {
				return wrapPermError(err)
			}
		}
	}
	return nil
}

func copyFileAtomic(srcPath, dstPath string) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()

	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		return err
	}
	return dst.Close()
}

// wrapPermError 补充 EPERM 提示标记，以适配前端内置更新错误弹窗的提示识别
func wrapPermError(err error) error {
	if err != nil && errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("EPERM: operation not permitted, copyfile: %w", err)
	}
	return err
}

// DownloadUpdatePack 下载前端热更新压缩包、解压替换并重启应用
func DownloadUpdatePack(ctx context.Context, rawURL string) (string, error) {
	win := mygo.CallerWindow(ctx)
	logInfo("[download-update-pack] 开始下载，URL: " + rawURL)
	emitUpdateProgress(win, "requesting", nil, nil)

	userDir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		logError("[download-update-pack] 获取用户数据目录失败: " + err.Error())
		emitUpdateProgress(win, "end", nil, &ProgressError{Msg: err.Error(), Onstage: "requesting"})
		return "", err
	}

	zipPath := filepath.Join(userDir, "static-pages.zip")
	tempDir := filepath.Join(userDir, "static-pages-temp")
	_ = os.RemoveAll(tempDir)
	_ = os.Remove(zipPath)

	if err := downloadFileWithProgress(ctx, win, rawURL, zipPath); err != nil {
		logError("[download-update-pack] 下载失败: " + err.Error())
		emitUpdateProgress(win, "end", nil, &ProgressError{Msg: err.Error(), Onstage: "downloading"})
		return "", nil
	}
	logInfo("[download-update-pack] 下载完成")

	emitUpdateProgress(win, "extracting", nil, nil)
	if err := extractZipFile(zipPath, tempDir); err != nil {
		logError("[download-update-pack] 解压失败: " + err.Error())
		emitUpdateProgress(win, "end", nil, &ProgressError{Msg: err.Error(), Onstage: "extracting"})
		return "", nil
	}
	logInfo("[download-update-pack] 解压成功")

	extractedDir := filepath.Join(tempDir, "dist")
	if _, statErr := os.Stat(filepath.Join(extractedDir, "index.html")); statErr != nil {
		extractedDir = tempDir
	}

	targetDir, writeBaseHash, bundledHash, err := resolveUpdateTargetDir()
	if err != nil {
		logError("[download-update-pack] 解析目标目录失败: " + err.Error())
		emitUpdateProgress(win, "end", nil, &ProgressError{Msg: err.Error(), Onstage: "replacing"})
		return "", nil
	}

	emitUpdateProgress(win, "replacing", nil, nil)
	logInfo("[download-update-pack] 开始替换本地文件，目标: " + targetDir)
	if err := syncDir(extractedDir, targetDir); err != nil {
		logError("[download-update-pack] 替换本地文件失败: " + err.Error())
		emitUpdateProgress(win, "end", nil, &ProgressError{Msg: err.Error(), Onstage: "replacing"})
		return "", nil
	}

	if writeBaseHash && bundledHash != "" {
		_ = os.WriteFile(filepath.Join(targetDir, baseHashFileName), []byte(bundledHash), 0o644)
	} else if !writeBaseHash {
		// 原地更新内置目录后，清理可能遗留的用户目录热更新缓存
		if uDir, uErr := userStaticDir(); uErr == nil && uDir != targetDir {
			_ = os.RemoveAll(uDir)
		}
	}
	logInfo("[download-update-pack] 替换成功")

	emitUpdateProgress(win, "cleaning", nil, nil)
	if err := os.RemoveAll(tempDir); err != nil {
		logError("[download-update-pack] 清理临时目录失败: " + err.Error())
		emitUpdateProgress(win, "end", nil, &ProgressError{Msg: err.Error(), Onstage: "cleaning"})
		return "", nil
	}
	_ = os.Remove(zipPath)
	logInfo("[download-update-pack] 临时文件清理成功")

	emitUpdateProgress(win, "relaunching", nil, nil)
	time.Sleep(150 * time.Millisecond)
	mygo.App.Relaunch()
	return "", nil
}

// DownloadAndOpen 下载客户端安装包并调用系统默认方式打开
func DownloadAndOpen(ctx context.Context, rawURL, fileName string) (string, error) {
	win := mygo.CallerWindow(ctx)
	logInfo("[download-and-open] 下载URL: " + rawURL)
	emitUpdateProgress(win, "requesting", nil, nil)

	userDir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		logError("[download-and-open] 获取用户数据目录失败: " + err.Error())
		emitUpdateProgress(win, "end", nil, &ProgressError{Msg: err.Error(), Onstage: "requesting"})
		return "", err
	}

	safeName := filepath.Base(strings.TrimSpace(fileName))
	if safeName == "" || safeName == "." || safeName == string(filepath.Separator) {
		safeName = "installer.exe"
	}
	filePath := filepath.Join(userDir, safeName)
	_ = os.Remove(filePath)

	if err := downloadFileWithProgress(ctx, win, rawURL, filePath); err != nil {
		logError("[download-and-open] 下载失败: " + err.Error())
		emitUpdateProgress(win, "end", nil, &ProgressError{Msg: err.Error(), Onstage: "downloading"})
		return "", nil
	}

	emitUpdateProgress(win, "opening", nil, nil)
	if err := mygo.Shell.OpenPath(filePath); err != nil {
		logError("[download-and-open] 打开安装包失败: " + err.Error())
		emitUpdateProgress(win, "end", nil, &ProgressError{Msg: "启动安装包失败: " + err.Error(), Onstage: "opening"})
		return "", nil
	}

	emitUpdateProgress(win, "end", nil, nil)
	return "", nil
}
