package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/egoist/mygo"
	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/opt"
)

const (
	migrationMarkerFile    = ".electron-migrated.json"
	maxBackgroundBlobBytes = 30 * 1024 * 1024
	chromiumFileKeyPrefix  = "_file://\x00"
)

// ElectronMigrationData 保存从旧版 Electron 客户端提取到的待迁移数据
type ElectronMigrationData struct {
	UserDataDir    string            `json:"-"`
	SourceDir      string            `json:"-"`
	LocalStorage   map[string]string `json:"localStorage,omitempty"`
	BackgroundPath string            `json:"-"`
	BackgroundMIME string            `json:"-"`
	HasBackground  bool              `json:"hasBackground,omitempty"`
	ShouldMigrate  bool              `json:"-"`
}

// MigratedBackground 表示返回给前端写入 IndexedDB 的自定义背景图数据
type MigratedBackground struct {
	DataBase64 string `json:"dataBase64"`
	MimeType   string `json:"mimeType"`
}

type migrationMarker struct {
	Status     string `json:"status"`
	SourceDir  string `json:"sourceDir,omitempty"`
	MigratedAt string `json:"migratedAt"`
	KeyCount   int    `json:"keyCount"`
}

// electronCandidateDirs 按优先级生成旧版 Electron userData 候选目录列表
func electronCandidateDirs(configRoot, configuredName, appName string) []string {
	if configRoot == "" {
		return nil
	}

	var names []string
	if n := strings.TrimSpace(configuredName); n != "" {
		names = append(names, n)
	}
	if strings.Contains(strings.ToLower(appName), "beta") {
		names = append(names, "hqhelper-client--beta", "hqhelper-client")
	} else {
		names = append(names, "hqhelper-client")
	}
	names = append(names, "hqhelper-dawntrail")

	seen := make(map[string]struct{}, len(names))
	dirs := make([]string, 0, len(names))
	for _, n := range names {
		if n == "" {
			continue
		}
		if _, ok := seen[n]; ok {
			continue
		}
		seen[n] = struct{}{}
		dirs = append(dirs, filepath.Join(configRoot, n))
	}
	return dirs
}

// hasElectronMigrationSource 判断候选目录中是否存在可迁移的 Electron 数据
func hasElectronMigrationSource(dir string) bool {
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return false
	}
	candidates := []string{
		filepath.Join(dir, "Local Storage", "leveldb"),
		filepath.Join(dir, "windowSizes.json"),
		filepath.Join(dir, "windowPositions.json"),
		filepath.Join(dir, "IndexedDB", "file__0.indexeddb.blob"),
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

// decodeChromiumString 解码 Chromium LevelDB 中带编码前缀字节的字符串
func decodeChromiumString(raw []byte) (string, bool) {
	if len(raw) == 0 {
		return "", true
	}
	payload := raw[1:]
	switch raw[0] {
	case 0x00:
		if len(payload)%2 != 0 {
			return "", false
		}
		u16 := make([]uint16, len(payload)/2)
		for i := range u16 {
			u16[i] = binary.LittleEndian.Uint16(payload[i*2:])
		}
		return string(utf16.Decode(u16)), true
	case 0x01:
		var b strings.Builder
		b.Grow(len(payload))
		for _, ch := range payload {
			b.WriteRune(rune(ch))
		}
		return b.String(), true
	default:
		return "", false
	}
}

// copyDirFilesForLevelDB 将源 LevelDB 目录中的有效数据文件复制到临时目录（跳过 LOCK/LOG）
func copyDirFilesForLevelDB(srcDir, dstDir string) error {
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == "LOCK" || name == "LOG" || name == "LOG.old" {
			continue
		}
		srcPath := filepath.Join(srcDir, name)
		dstPath := filepath.Join(dstDir, name)
		if err := copyRegularFile(srcPath, dstPath); err != nil {
			return err
		}
	}
	return nil
}

func copyRegularFile(srcPath, dstPath string) error {
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

// readChromiumLocalStorage 在临时快照副本中只读解析 Electron 的 file:// localStorage 键值
func readChromiumLocalStorage(leveldbDir string) (map[string]string, error) {
	info, err := os.Stat(leveldbDir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("leveldb path is not a directory: %s", leveldbDir)
	}

	tmpDir, err := os.MkdirTemp("", "hqhelper-ldb-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	if err := copyDirFilesForLevelDB(leveldbDir, tmpDir); err != nil {
		return nil, err
	}

	db, err := leveldb.OpenFile(tmpDir, &opt.Options{ErrorIfMissing: true})
	if err != nil {
		return nil, err
	}
	defer db.Close()

	prefix := []byte(chromiumFileKeyPrefix)
	result := make(map[string]string)

	iter := db.NewIterator(nil, nil)
	defer iter.Release()
	for iter.Next() {
		rawKey := iter.Key()
		if !bytes.HasPrefix(rawKey, prefix) {
			continue
		}
		key, ok := decodeChromiumString(rawKey[len(prefix):])
		if !ok || key == "" {
			continue
		}
		val, ok := decodeChromiumString(iter.Value())
		if !ok {
			continue
		}
		result[key] = val
	}
	if err := iter.Error(); err != nil {
		return nil, err
	}
	return result, nil
}

// migrateWindowStateFiles 在目标文件尚未存在时从旧版 Electron 目录复制窗口尺寸与位置记录
func migrateWindowStateFiles(electronDir, userDataDir string) {
	if electronDir == "" || userDataDir == "" {
		return
	}
	if err := os.MkdirAll(userDataDir, 0o755); err != nil {
		logWarn("[migration] 创建用户数据目录失败: " + err.Error())
		return
	}
	for _, name := range []string{"windowSizes.json", "windowPositions.json"} {
		src := filepath.Join(electronDir, name)
		dst := filepath.Join(userDataDir, name)
		if _, err := os.Stat(dst); err == nil {
			continue
		}
		info, err := os.Stat(src)
		if err != nil || info.IsDir() {
			continue
		}
		if err := copyRegularFile(src, dst); err != nil {
			logWarn("[migration] 复制窗口状态文件失败 (" + name + "): " + err.Error())
		} else {
			logInfo("[migration] 已迁移窗口状态文件: " + name)
		}
	}
}

// findElectronBackgroundBlob 在 IndexedDB blob 目录中查找最新的自定义背景图片文件
func findElectronBackgroundBlob(electronDir string) (string, string) {
	blobRoot := filepath.Join(electronDir, "IndexedDB", "file__0.indexeddb.blob")
	info, err := os.Stat(blobRoot)
	if err != nil || !info.IsDir() {
		return "", ""
	}

	var (
		bestPath    string
		bestMIME    string
		bestModTime time.Time
	)

	_ = filepath.WalkDir(blobRoot, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		size := fi.Size()
		if size <= 0 || size > maxBackgroundBlobBytes {
			return nil
		}

		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		head := make([]byte, 512)
		n, readErr := f.Read(head)
		_ = f.Close()
		if n == 0 || (readErr != nil && readErr != io.EOF) {
			return nil
		}

		mimeType := http.DetectContentType(head[:n])
		if !strings.HasPrefix(mimeType, "image/") {
			return nil
		}

		if bestPath == "" || fi.ModTime().After(bestModTime) {
			bestPath = path
			bestMIME = mimeType
			bestModTime = fi.ModTime()
		}
		return nil
	})

	return bestPath, bestMIME
}

// writeMigrationMarker 将迁移完成状态写入用户数据目录标记文件，防止后续启动重复迁移
func writeMigrationMarker(userDataDir, status, sourceDir string, keyCount int) error {
	if userDataDir == "" {
		return nil
	}
	if err := os.MkdirAll(userDataDir, 0o755); err != nil {
		return err
	}
	marker := migrationMarker{
		Status:     status,
		SourceDir:  sourceDir,
		MigratedAt: time.Now().Format(time.RFC3339),
		KeyCount:   keyCount,
	}
	raw, err := json.MarshalIndent(marker, "", "  ")
	if err != nil {
		return err
	}
	markerPath := filepath.Join(userDataDir, migrationMarkerFile)
	return os.WriteFile(markerPath, append(raw, '\n'), 0o644)
}

// prepareElectronMigrationInDirs 在给定目录配置下探测并准备 Electron 浏览器数据迁移
func prepareElectronMigrationInDirs(userDataDir, configRoot, configuredName, appName string) *ElectronMigrationData {
	if userDataDir == "" {
		return &ElectronMigrationData{}
	}
	markerPath := filepath.Join(userDataDir, migrationMarkerFile)
	if _, err := os.Stat(markerPath); err == nil {
		return &ElectronMigrationData{UserDataDir: userDataDir}
	}

	candidates := electronCandidateDirs(configRoot, configuredName, appName)
	sourceDir := ""
	for _, dir := range candidates {
		if hasElectronMigrationSource(dir) {
			sourceDir = dir
			break
		}
	}

	if sourceDir == "" {
		if err := writeMigrationMarker(userDataDir, "no_source", "", 0); err != nil {
			logWarn("[migration] 写入迁移标记文件失败: " + err.Error())
		}
		return &ElectronMigrationData{UserDataDir: userDataDir}
	}

	migrateWindowStateFiles(sourceDir, userDataDir)

	var lsData map[string]string
	leveldbDir := filepath.Join(sourceDir, "Local Storage", "leveldb")
	if _, statErr := os.Stat(leveldbDir); statErr == nil {
		parsed, err := readChromiumLocalStorage(leveldbDir)
		if err != nil {
			// 读取失败时不写完成标记，保留下次启动重试机会
			logWarn("[migration] 读取 Electron localStorage 失败 (" + leveldbDir + "): " + err.Error())
			return &ElectronMigrationData{UserDataDir: userDataDir}
		}
		lsData = parsed
	}

	bgPath, bgMIME := findElectronBackgroundBlob(sourceDir)
	if len(lsData) == 0 && bgPath == "" {
		if err := writeMigrationMarker(userDataDir, "no_source", sourceDir, 0); err != nil {
			logWarn("[migration] 写入迁移标记文件失败: " + err.Error())
		}
		return &ElectronMigrationData{UserDataDir: userDataDir}
	}

	logInfo(fmt.Sprintf("[migration] 发现旧版 Electron 数据目录 %s，准备迁移 %d 项配置", sourceDir, len(lsData)))
	return &ElectronMigrationData{
		UserDataDir:    userDataDir,
		SourceDir:      sourceDir,
		LocalStorage:   lsData,
		BackgroundPath: bgPath,
		BackgroundMIME: bgMIME,
		HasBackground:  bgPath != "",
		ShouldMigrate:  true,
	}
}

// prepareElectronMigration 探测旧版 Electron 数据目录并提取待注入前端的数据
func prepareElectronMigration() *ElectronMigrationData {
	userDataDir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		logWarn("[migration] 获取应用用户数据目录失败: " + err.Error())
		return &ElectronMigrationData{}
	}
	configRoot, err := os.UserConfigDir()
	if err != nil {
		logWarn("[migration] 获取系统应用配置目录失败: " + err.Error())
		return &ElectronMigrationData{UserDataDir: userDataDir}
	}
	return prepareElectronMigrationInDirs(userDataDir, configRoot, electronAppName, mygo.App.Name())
}

// readMigratedBackground 读取并返回经过安全校验的背景图 base64 载荷
func readMigratedBackground(m *ElectronMigrationData) (*MigratedBackground, error) {
	if m == nil || !m.HasBackground || m.BackgroundPath == "" {
		return nil, nil
	}
	info, err := os.Stat(m.BackgroundPath)
	if err != nil {
		return nil, err
	}
	if info.Size() <= 0 || info.Size() > maxBackgroundBlobBytes {
		return nil, fmt.Errorf("background blob size out of range: %d", info.Size())
	}
	raw, err := os.ReadFile(m.BackgroundPath)
	if err != nil {
		return nil, err
	}
	mimeType := m.BackgroundMIME
	if mimeType == "" {
		mimeType = http.DetectContentType(raw)
	}
	return &MigratedBackground{
		DataBase64: base64.StdEncoding.EncodeToString(raw),
		MimeType:   mimeType,
	}, nil
}
