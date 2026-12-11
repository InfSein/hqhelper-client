//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/egoist/mygo"
)

const (
	winReadyMetaFileName = "ready.json"
	winUpdaterScriptName = "apply-client-update.ps1"
	winCreateNoWindow    = 0x08000000
	winDetachedProcess   = 0x00000008
)

type windowsReadyInstallerMeta struct {
	Version       string `json:"version"`
	InstallerPath string `json:"installerPath"`
	SHA256        string `json:"sha256"`
}

func readWindowsReadyMeta(metaPath string) (*windowsReadyInstallerMeta, error) {
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		return nil, err
	}
	var meta windowsReadyInstallerMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return nil, err
	}
	return &meta, nil
}

func writeWindowsReadyMeta(metaPath string, meta windowsReadyInstallerMeta) error {
	raw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(metaPath, raw, 0o644)
}

func cleanupPlatformUpdateArtifacts(userDir string) {
	clientUpdateRoot := filepath.Join(userDir, autoUpdateDirName, "client")
	metaPath := filepath.Join(clientUpdateRoot, winReadyMetaFileName)
	meta, err := readWindowsReadyMeta(metaPath)
	if err == nil && strings.TrimSpace(clientVersion) != "" && strings.TrimSpace(meta.Version) == strings.TrimSpace(clientVersion) {
		logInfo("[auto-update] 当前已是目标客户端版本(" + clientVersion + ")，清理已完成的安装包缓存")
		_ = os.RemoveAll(clientUpdateRoot)
	}
	_ = os.RemoveAll(filepath.Join(userDir, autoUpdateDirName, "backup"))
}

// preparePlatformClientUpdate 在 Windows 后台静默下载并校验 NSIS 安装包，支持同版本缓存复用
func preparePlatformClientUpdate(ctx context.Context, userDir string, req AutoUpdateRequest) (*pendingUpdateState, error) {
	if mygo.IsDev() {
		return nil, errors.New("开发模式下跳过客户端本体自动更新")
	}
	return prepareWindowsClientUpdateIn(ctx, userDir, req)
}

func prepareWindowsClientUpdateIn(ctx context.Context, userDir string, req AutoUpdateRequest) (*pendingUpdateState, error) {
	clientRoot := filepath.Join(userDir, autoUpdateDirName, "client")
	metaPath := filepath.Join(clientRoot, winReadyMetaFileName)

	// 若同版本安装包已在本地下载且校验完好，直接复用，避免重复下载
	if existing, err := readWindowsReadyMeta(metaPath); err == nil &&
		strings.TrimSpace(existing.Version) == req.Version &&
		strings.TrimSpace(existing.InstallerPath) != "" {
		if hash, hashErr := fileSHA256(existing.InstallerPath); hashErr == nil && hash == existing.SHA256 {
			if valErr := validateWindowsInstallerFile(existing.InstallerPath); valErr == nil {
				logInfo("[auto-update] 复用已校验的本地客户端安装包: " + existing.InstallerPath)
				return &pendingUpdateState{
					Kind:          "client",
					Version:       req.Version,
					InstallerPath: existing.InstallerPath,
					ReadyMetaPath: metaPath,
				}, nil
			}
		}
	}

	safeVer := sanitizeVersionPath(req.Version)
	fileName := filepath.Base(strings.TrimSpace(req.FileName))
	if fileName == "" || fileName == "." || fileName == string(filepath.Separator) || !strings.HasSuffix(strings.ToLower(fileName), ".exe") {
		fileName = "HqHelper.WinSetup.exe"
	}

	versionDir := filepath.Join(clientRoot, safeVer)
	installerPath := filepath.Join(versionDir, fileName)
	if err := os.MkdirAll(versionDir, 0o755); err != nil {
		return nil, err
	}

	if err := downloadFileSilentFromCandidates(ctx, req.URLs, installerPath); err != nil {
		return nil, fmt.Errorf("静默下载 Windows 客户端安装包失败: %w", err)
	}

	if err := validateWindowsInstallerFile(installerPath); err != nil {
		_ = os.Remove(installerPath)
		return nil, fmt.Errorf("Windows 安装包完整性校验失败: %w", err)
	}

	digest, err := fileSHA256(installerPath)
	if err != nil {
		_ = os.Remove(installerPath)
		return nil, fmt.Errorf("计算安装包校验值失败: %w", err)
	}

	meta := windowsReadyInstallerMeta{
		Version:       req.Version,
		InstallerPath: installerPath,
		SHA256:        digest,
	}
	if err := writeWindowsReadyMeta(metaPath, meta); err != nil {
		return nil, fmt.Errorf("保存客户端更新元数据失败: %w", err)
	}

	// 清理其他旧版本遗留的安装包目录
	if entries, readErr := os.ReadDir(clientRoot); readErr == nil {
		for _, entry := range entries {
			if entry.IsDir() && entry.Name() != safeVer {
				_ = os.RemoveAll(filepath.Join(clientRoot, entry.Name()))
			}
		}
	}

	return &pendingUpdateState{
		Kind:          "client",
		Version:       req.Version,
		InstallerPath: installerPath,
		ReadyMetaPath: metaPath,
	}, nil
}

// buildWindowsUpdateHelperScript 返回负责等待进程退出、安装前备份、静默覆盖安装、失败回滚及按需重启的 PowerShell 守护脚本
func buildWindowsUpdateHelperScript() string {
	return `param(
  [Parameter(Mandatory = $true)][int]$ParentPid,
  [Parameter(Mandatory = $true)][string]$InstallDir,
  [Parameter(Mandatory = $true)][string]$ExeName,
  [Parameter(Mandatory = $true)][string]$InstallerPath,
  [Parameter(Mandatory = $true)][string]$BackupDir,
  [Parameter(Mandatory = $true)][string]$ReadyMetaPath,
  [Parameter(Mandatory = $true)][string]$LogPath,
  [Parameter(Mandatory = $true)][int]$Relaunch
)

$ErrorActionPreference = 'Stop'

function Write-UpdateLog([string]$msg) {
  try {
    $ts = (Get-Date).ToString('yyyy-MM-dd HH:mm:ss')
    Add-Content -LiteralPath $LogPath -Value "[$ts] $msg" -Encoding UTF8
  } catch {}
}

function Copy-BackupItems([string]$srcDir, [string]$dstDir) {
  if (Test-Path -LiteralPath $dstDir) {
    Remove-Item -LiteralPath $dstDir -Recurse -Force -ErrorAction SilentlyContinue
  }
  New-Item -ItemType Directory -Path $dstDir -Force | Out-Null

  $items = @($ExeName, 'Uninstall.exe', '.mygo-files', 'dist')
  foreach ($item in $items) {
    $src = Join-Path $srcDir $item
    if (Test-Path -LiteralPath $src) {
      Copy-Item -LiteralPath $src -Destination (Join-Path $dstDir $item) -Recurse -Force
    }
  }
}

function Restore-FromBackup([string]$srcBackup, [string]$dstInstall) {
  if (-not (Test-Path -LiteralPath $srcBackup)) {
    Write-UpdateLog '回滚失败：未找到备份目录'
    return $false
  }
  try {
    Get-ChildItem -LiteralPath $srcBackup -Force | ForEach-Object {
      Copy-Item -LiteralPath $_.FullName -Destination (Join-Path $dstInstall $_.Name) -Recurse -Force
    }
    Write-UpdateLog '已通过普通权限从备份回滚安装目录'
    return $true
  } catch {
    Write-UpdateLog "普通权限回滚失败，尝试提权回滚: $($_.Exception.Message)"
  }

  try {
    $restoreScript = Join-Path $env:TEMP ("hqhelper-rollback-" + [guid]::NewGuid().ToString('N') + ".ps1")
    $scriptBody = @'
param([string]$Src, [string]$Dst)
$ErrorActionPreference = 'Stop'
Get-ChildItem -LiteralPath $Src -Force | ForEach-Object {
  Copy-Item -LiteralPath $_.FullName -Destination (Join-Path $Dst $_.Name) -Recurse -Force
}
'@
    [IO.File]::WriteAllText($restoreScript, $scriptBody, [Text.UTF8Encoding]::new($true))
    $p = Start-Process -FilePath 'powershell.exe' -ArgumentList @(
      '-NoProfile', '-NonInteractive', '-WindowStyle', 'Hidden', '-ExecutionPolicy', 'Bypass',
      '-File', $restoreScript, '-Src', $srcBackup, '-Dst', $dstInstall
    ) -Verb RunAs -Wait -PassThru -WindowStyle Hidden
    Remove-Item -LiteralPath $restoreScript -Force -ErrorAction SilentlyContinue
    if ($p -and $p.ExitCode -eq 0) {
      Write-UpdateLog '已通过提权成功回滚安装目录'
      return $true
    }
  } catch {
    Write-UpdateLog "提权回滚失败: $($_.Exception.Message)"
  }
  return $false
}

function Test-InstallHealthy([string]$dir, [string]$exe) {
  $exeFile = Join-Path $dir $exe
  $indexFile = Join-Path $dir 'dist\index.html'
  if (-not (Test-Path -LiteralPath $exeFile)) { return $false }
  if ((Get-Item -LiteralPath $exeFile).Length -le 0) { return $false }
  if (-not (Test-Path -LiteralPath $indexFile)) { return $false }
  return $true
}

$exePath = Join-Path $InstallDir $ExeName
Write-UpdateLog "启动 Windows 客户端更新守护: pid=$ParentPid, installDir=$InstallDir, relaunch=$Relaunch"

# 等待主程序进程完全退出，避免覆盖安装时发生文件句柄冲突
$deadline = (Get-Date).AddSeconds(30)
while ((Get-Date) -lt $deadline) {
  $alive = Get-Process -Id $ParentPid -ErrorAction SilentlyContinue
  if (-not $alive) { break }
  Start-Sleep -Milliseconds 200
}
Start-Sleep -Milliseconds 300

if (-not (Test-Path -LiteralPath $InstallerPath)) {
  Write-UpdateLog "安装包不存在: $InstallerPath"
  if ($Relaunch -eq 1 -and (Test-Path -LiteralPath $exePath)) {
    Start-Process -FilePath $exePath -WorkingDirectory $InstallDir
  }
  exit 1
}

# 安装前创建只读备份，用于安装中途异常破坏安装目录时自动恢复
$backupCreated = $false
try {
  Copy-BackupItems -srcDir $InstallDir -dstDir $BackupDir
  $backupCreated = $true
  Write-UpdateLog "安装前备份完成: $BackupDir"
} catch {
  Write-UpdateLog "安装前备份失败（继续执行安装）: $($_.Exception.Message)"
}

$installSuccess = $false
try {
  # NSIS 约定：/D= 必须位于命令行末尾且路径不能用双引号包裹
  $cleanInstallDir = $InstallDir.TrimEnd('\')
  $nsiArgs = "/S /D=$cleanInstallDir"
  Write-UpdateLog "开始静默执行安装包: $InstallerPath $nsiArgs"
  $proc = Start-Process -FilePath $InstallerPath -ArgumentList $nsiArgs -Wait -PassThru -WindowStyle Hidden
  if ($proc -and $proc.ExitCode -eq 0 -and (Test-InstallHealthy -dir $InstallDir -exe $ExeName)) {
    $installSuccess = $true
    Write-UpdateLog '客户端静默覆盖安装成功'
  } else {
    $code = if ($proc) { $proc.ExitCode } else { -1 }
    Write-UpdateLog "客户端静默安装未成功: exitCode=$code"
  }
} catch {
  Write-UpdateLog "启动或执行安装包被取消/异常: $($_.Exception.Message)"
}

if ($installSuccess) {
  try { Remove-Item -LiteralPath $ReadyMetaPath -Force -ErrorAction SilentlyContinue } catch {}
  try { Remove-Item -LiteralPath (Split-Path -Parent $InstallerPath) -Recurse -Force -ErrorAction SilentlyContinue } catch {}
  try { Remove-Item -LiteralPath $BackupDir -Recurse -Force -ErrorAction SilentlyContinue } catch {}

  if ($Relaunch -eq 1 -and (Test-Path -LiteralPath $exePath)) {
    Write-UpdateLog "以当前普通用户权限重新启动新版应用: $exePath"
    Start-Process -FilePath $exePath -WorkingDirectory $InstallDir
  }
  exit 0
}

# 安装失败：若原安装目录已受损则自动回滚
if (-not (Test-InstallHealthy -dir $InstallDir -exe $ExeName)) {
  Write-UpdateLog '检测到原安装目录受损，开始执行回滚'
  if ($backupCreated) {
    [void](Restore-FromBackup -srcBackup $BackupDir -dstInstall $InstallDir)
  }
} else {
  Write-UpdateLog '原安装目录完好，无需覆盖回滚'
}

try { Remove-Item -LiteralPath $BackupDir -Recurse -Force -ErrorAction SilentlyContinue } catch {}

# 若用户主动点击了“立即重启”，在失败或取消 UAC 后拉起原应用避免程序直接消失
if ($Relaunch -eq 1 -and (Test-Path -LiteralPath $exePath)) {
  Write-UpdateLog "更新未完成，重新拉起当前版本应用: $exePath"
  Start-Process -FilePath $exePath -WorkingDirectory $InstallDir
}
exit 1
`
}

func resolvePowerShellExecutable() string {
	winDir := os.Getenv("WINDIR")
	if winDir != "" {
		sysnative := filepath.Join(winDir, "Sysnative", "WindowsPowerShell", "v1.0", "powershell.exe")
		if _, err := os.Stat(sysnative); err == nil {
			return sysnative
		}
		system32 := filepath.Join(winDir, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		if _, err := os.Stat(system32); err == nil {
			return system32
		}
	}
	return "powershell.exe"
}

// applyPlatformClientUpdate 启动独立的隐藏 PowerShell 守护进程执行静默安装、回滚保护与按需重启
func applyPlatformClientUpdate(userDir string, state pendingUpdateState, relaunch bool) error {
	if _, err := os.Stat(state.InstallerPath); err != nil {
		return fmt.Errorf("待安装文件不存在: %w", err)
	}
	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("获取当前可执行文件路径失败: %w", err)
	}
	if resolved, evalErr := filepath.EvalSymlinks(exePath); evalErr == nil {
		exePath = resolved
	}
	installDir := filepath.Dir(exePath)
	exeName := filepath.Base(exePath)

	updateRoot := filepath.Join(userDir, autoUpdateDirName)
	if err := os.MkdirAll(updateRoot, 0o755); err != nil {
		return err
	}

	scriptPath := filepath.Join(updateRoot, winUpdaterScriptName)
	backupDir := filepath.Join(updateRoot, "backup")
	logPath := filepath.Join(updateRoot, "windows-update.log")

	// 写入 UTF-8 BOM 以确保 Windows PowerShell 5.1 正确解析中文路径与注释
	bom := []byte{0xEF, 0xBB, 0xBF}
	scriptBytes := append(bom, []byte(buildWindowsUpdateHelperScript())...)
	if err := writeFileAtomic(scriptPath, scriptBytes, 0o644); err != nil {
		return fmt.Errorf("写入 Windows 更新守护脚本失败: %w", err)
	}

	relaunchFlag := "0"
	if relaunch {
		relaunchFlag = "1"
	}

	cmd := exec.Command(
		resolvePowerShellExecutable(),
		"-NoProfile",
		"-NonInteractive",
		"-WindowStyle", "Hidden",
		"-ExecutionPolicy", "Bypass",
		"-File", scriptPath,
		"-ParentPid", strconv.Itoa(os.Getpid()),
		"-InstallDir", installDir,
		"-ExeName", exeName,
		"-InstallerPath", state.InstallerPath,
		"-BackupDir", backupDir,
		"-ReadyMetaPath", state.ReadyMetaPath,
		"-LogPath", logPath,
		"-Relaunch", relaunchFlag,
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: winCreateNoWindow | winDetachedProcess,
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动 Windows 更新守护进程失败: %w", err)
	}
	return nil
}
