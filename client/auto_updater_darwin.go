//go:build darwin

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
)

const macBackupMetaFileName = "mac-backup.json"

type macBackupMeta struct {
	BackupAppPath string `json:"backupAppPath"`
	Version       string `json:"version"`
}

func cleanupPlatformUpdateArtifacts(userDir string) {
	metaPath := filepath.Join(userDir, autoUpdateDirName, macBackupMetaFileName)
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		return
	}
	var meta macBackupMeta
	if err := json.Unmarshal(raw, &meta); err == nil && strings.TrimSpace(meta.BackupAppPath) != "" {
		if strings.HasSuffix(meta.BackupAppPath, ".app.bak") {
			logInfo("[auto-update] 新版 macOS 应用已正常启动，清理旧版本备份: " + meta.BackupAppPath)
			_ = os.RemoveAll(meta.BackupAppPath)
		}
	}
	_ = os.Remove(metaPath)
}

// currentMacAppBundlePath 根据当前可执行文件路径向上定位 .app 应用包根目录
func currentMacAppBundlePath() (string, error) {
	exePath, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, evalErr := filepath.EvalSymlinks(exePath); evalErr == nil {
		exePath = resolved
	}
	dir := filepath.Dir(exePath)
	for i := 0; i < 6; i++ {
		if strings.HasSuffix(dir, ".app") {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", errors.New("当前进程未运行在 .app 应用包内")
}

// validateMacAppBundle 校验 .app 应用包是否包含完整的 Info.plist 与主可执行文件
func validateMacAppBundle(appPath string) error {
	plistPath := filepath.Join(appPath, "Contents", "Info.plist")
	if info, err := os.Stat(plistPath); err != nil || info.IsDir() || info.Size() == 0 {
		return errors.New("无效的 .app 包：缺少 Contents/Info.plist")
	}
	macOSDir := filepath.Join(appPath, "Contents", "MacOS")
	entries, err := os.ReadDir(macOSDir)
	if err != nil || len(entries) == 0 {
		return errors.New("无效的 .app 包：Contents/MacOS 为空")
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			return nil
		}
	}
	return errors.New("无效的 .app 包：未找到可执行文件")
}

// preparePlatformClientUpdate 在 macOS 后台静默下载 DMG、挂载校验并原子替换当前 .app，失败自动回滚
func preparePlatformClientUpdate(ctx context.Context, userDir string, req AutoUpdateRequest) (*pendingUpdateState, error) {
	if mygo.IsDev() {
		return nil, errors.New("开发模式下跳过 macOS 客户端本体自动更新")
	}

	appPath, err := currentMacAppBundlePath()
	if err != nil {
		return nil, err
	}
	parentDir := filepath.Dir(appPath)
	if !isDirWritable(parentDir) {
		return nil, fmt.Errorf("当前应用目录不可写，无法后台静默替换: %s", parentDir)
	}

	workDir := filepath.Join(userDir, autoUpdateDirName, "client", sanitizeVersionPath(req.Version))
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return nil, err
	}
	dmgPath := filepath.Join(workDir, "HqHelper.Mac.dmg")
	mountPoint := filepath.Join(workDir, fmt.Sprintf("mount-%d", time.Now().UnixNano()))
	defer func() {
		_ = os.RemoveAll(workDir)
	}()

	if err := downloadFileSilentFromCandidates(ctx, req.URLs, dmgPath); err != nil {
		return nil, fmt.Errorf("静默下载 macOS DMG 安装包失败: %w", err)
	}

	if err := os.MkdirAll(mountPoint, 0o755); err != nil {
		return nil, err
	}
	attachCmd := exec.CommandContext(ctx, "hdiutil", "attach", "-nobrowse", "-readonly", "-mountpoint", mountPoint, dmgPath)
	if out, err := attachCmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("挂载 DMG 失败: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	defer func() {
		_ = exec.Command("hdiutil", "detach", "-force", mountPoint).Run()
	}()

	entries, err := os.ReadDir(mountPoint)
	if err != nil {
		return nil, err
	}
	srcAppPath := ""
	for _, entry := range entries {
		if entry.IsDir() && strings.HasSuffix(entry.Name(), ".app") {
			srcAppPath = filepath.Join(mountPoint, entry.Name())
			break
		}
	}
	if srcAppPath == "" {
		return nil, errors.New("DMG 镜像中未找到 .app 应用包")
	}
	if err := validateMacAppBundle(srcAppPath); err != nil {
		return nil, err
	}

	newAppPath := appPath + ".new"
	backupAppPath := appPath + ".bak"
	_ = os.RemoveAll(newAppPath)

	dittoCmd := exec.CommandContext(ctx, "ditto", srcAppPath, newAppPath)
	if out, err := dittoCmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(newAppPath)
		return nil, fmt.Errorf("复制新版 .app 失败: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	_ = exec.Command("xattr", "-dr", "com.apple.quarantine", newAppPath).Run()
	if err := validateMacAppBundle(newAppPath); err != nil {
		_ = os.RemoveAll(newAppPath)
		return nil, fmt.Errorf("复制后的新版 .app 校验失败: %w", err)
	}

	// 原子替换并保留旧版本备份，任一步失败立即回滚
	_ = os.RemoveAll(backupAppPath)
	if err := os.Rename(appPath, backupAppPath); err != nil {
		_ = os.RemoveAll(newAppPath)
		return nil, fmt.Errorf("备份原 .app 目录失败: %w", err)
	}
	if err := os.Rename(newAppPath, appPath); err != nil {
		_ = os.RemoveAll(appPath)
		if rbErr := os.Rename(backupAppPath, appPath); rbErr != nil {
			logError("[auto-update] 回滚原 macOS .app 失败: " + rbErr.Error())
		}
		_ = os.RemoveAll(newAppPath)
		return nil, fmt.Errorf("替换新版 .app 失败并已回滚: %w", err)
	}
	if err := validateMacAppBundle(appPath); err != nil {
		_ = os.RemoveAll(appPath)
		_ = os.Rename(backupAppPath, appPath)
		return nil, fmt.Errorf("替换后校验失败并已回滚: %w", err)
	}

	metaPath := filepath.Join(userDir, autoUpdateDirName, macBackupMetaFileName)
	if raw, mErr := json.Marshal(macBackupMeta{BackupAppPath: backupAppPath, Version: req.Version}); mErr == nil {
		_ = writeFileAtomic(metaPath, raw, 0o644)
	}

	return &pendingUpdateState{
		Kind:        "client",
		Version:     req.Version,
		MacReplaced: true,
	}, nil
}

func applyPlatformClientUpdate(_ string, _ pendingUpdateState, _ bool) error {
	return nil
}
