package main

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/syndtr/goleveldb/leveldb"
)

func encodeUTF16LEWithPrefix(s string) []byte {
	u16 := utf16.Encode([]rune(s))
	buf := make([]byte, 1+len(u16)*2)
	buf[0] = 0x00
	for i, v := range u16 {
		binary.LittleEndian.PutUint16(buf[1+i*2:], v)
	}
	return buf
}

func encodeLatin1WithPrefix(s string) []byte {
	buf := make([]byte, 1+len(s))
	buf[0] = 0x01
	copy(buf[1:], s)
	return buf
}

func TestDecodeChromiumString(t *testing.T) {
	if got, ok := decodeChromiumString(nil); !ok || got != "" {
		t.Fatalf("empty bytes expected ('', true), got (%q, %v)", got, ok)
	}

	zhJSON := `{"language_ui":"zh","theme":"dark"}`
	if got, ok := decodeChromiumString(encodeUTF16LEWithPrefix(zhJSON)); !ok || got != zhJSON {
		t.Fatalf("utf16le mismatch: got (%q, %v), want %q", got, ok, zhJSON)
	}

	if got, ok := decodeChromiumString(encodeLatin1WithPrefix("locale_zh")); !ok || got != "locale_zh" {
		t.Fatalf("latin1 mismatch: got (%q, %v)", got, ok)
	}

	// 验证超过 ASCII 范围的 Latin-1 单字节可正确转为 UTF-8
	if got, ok := decodeChromiumString([]byte{0x01, 'A', 0xe9}); !ok || got != "Aé" {
		t.Fatalf("extended latin1 mismatch: got (%q, %v)", got, ok)
	}

	if _, ok := decodeChromiumString([]byte{0x02, 'x'}); ok {
		t.Fatal("expected unknown prefix byte 0x02 to fail")
	}

	if _, ok := decodeChromiumString([]byte{0x00, 'a'}); ok {
		t.Fatal("expected odd utf16 byte count to fail")
	}
}

func TestReadChromiumLocalStorage(t *testing.T) {
	tmpRoot := t.TempDir()
	ldbDir := filepath.Join(tmpRoot, "Local Storage", "leveldb")

	db, err := leveldb.OpenFile(ldbDir, nil)
	if err != nil {
		t.Fatalf("open test leveldb failed: %v", err)
	}

	// 写入有效键、中文 JSON 值、待删除键以及非 file:// 键
	if err := db.Put(append([]byte("_file://\x00"), encodeLatin1WithPrefix("user_config")...), encodeUTF16LEWithPrefix(`{"language_ui":"简体中文"}`), nil); err != nil {
		t.Fatalf("put user_config failed: %v", err)
	}
	if err := db.Put(append([]byte("_file://\x00"), encodeLatin1WithPrefix("locale")...), encodeLatin1WithPrefix("zh"), nil); err != nil {
		t.Fatalf("put locale failed: %v", err)
	}
	if err := db.Put(append([]byte("_file://\x00"), encodeLatin1WithPrefix("deleted_key")...), encodeLatin1WithPrefix("old"), nil); err != nil {
		t.Fatalf("put deleted_key failed: %v", err)
	}
	if err := db.Delete(append([]byte("_file://\x00"), encodeLatin1WithPrefix("deleted_key")...), nil); err != nil {
		t.Fatalf("delete key failed: %v", err)
	}
	if err := db.Put([]byte("META:file://"), []byte("meta"), nil); err != nil {
		t.Fatalf("put meta failed: %v", err)
	}
	if err := db.Put(append([]byte("_http://localhost:5173\x00"), encodeLatin1WithPrefix("other_origin")...), encodeLatin1WithPrefix("v"), nil); err != nil {
		t.Fatalf("put other origin failed: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close test leveldb failed: %v", err)
	}

	// 模拟运行过 Electron 留下的 LOCK 占位文件，确保只读复制可安全跳过
	lockPath := filepath.Join(ldbDir, "LOCK")
	if err := os.WriteFile(lockPath, []byte("locked"), 0o644); err != nil {
		t.Fatalf("write LOCK failed: %v", err)
	}

	got, err := readChromiumLocalStorage(ldbDir)
	if err != nil {
		t.Fatalf("readChromiumLocalStorage failed: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 migrated keys, got %d (%+v)", len(got), got)
	}
	if got["user_config"] != `{"language_ui":"简体中文"}` {
		t.Fatalf("unexpected user_config: %q", got["user_config"])
	}
	if got["locale"] != "zh" {
		t.Fatalf("unexpected locale: %q", got["locale"])
	}
	if _, exists := got["deleted_key"]; exists {
		t.Fatal("deleted_key tombstone should not appear in migrated data")
	}
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("source LOCK file should remain untouched: %v", err)
	}
}

func TestPrepareElectronMigrationLifecycle(t *testing.T) {
	// 隔离日志输出到临时目录，避免运行单元测试在源码目录生成残留日志
	appLogger.setDir(t.TempDir())
	t.Cleanup(func() { appLogger.setDir("") })

	tmpRoot := t.TempDir()
	userDataDir := filepath.Join(tmpRoot, "mygo-userdata")
	configRoot := filepath.Join(tmpRoot, "electron-appdata")
	betaDir := filepath.Join(configRoot, "hqhelper-client--beta")

	// 准备 LevelDB 数据
	db, err := leveldb.OpenFile(filepath.Join(betaDir, "Local Storage", "leveldb"), nil)
	if err != nil {
		t.Fatalf("open beta leveldb failed: %v", err)
	}
	_ = db.Put(append([]byte("_file://\x00"), encodeLatin1WithPrefix("func_config")...), encodeUTF16LEWithPrefix(`{"theme":"dark"}`), nil)
	_ = db.Close()

	// 准备窗口尺寸记录与背景图 blob
	if err := os.WriteFile(filepath.Join(betaDir, "windowSizes.json"), []byte(`{"craft":{}}`), 0o644); err != nil {
		t.Fatalf("write windowSizes.json failed: %v", err)
	}
	blobDir := filepath.Join(betaDir, "IndexedDB", "file__0.indexeddb.blob", "1", "00")
	if err := os.MkdirAll(blobDir, 0o755); err != nil {
		t.Fatalf("mkdir blobDir failed: %v", err)
	}
	pngHeader := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0}
	if err := os.WriteFile(filepath.Join(blobDir, "1"), pngHeader, 0o644); err != nil {
		t.Fatalf("write image blob failed: %v", err)
	}

	first := prepareElectronMigrationInDirs(userDataDir, configRoot, "", "HqHelper Beta")
	if !first.ShouldMigrate {
		t.Fatal("expected ShouldMigrate=true on first run")
	}
	if first.LocalStorage["func_config"] != `{"theme":"dark"}` {
		t.Fatalf("unexpected localStorage value: %+v", first.LocalStorage)
	}
	if !first.HasBackground || first.BackgroundMIME != "image/png" {
		t.Fatalf("expected PNG background blob, got HasBackground=%v MIME=%q", first.HasBackground, first.BackgroundMIME)
	}
	if _, err := os.Stat(filepath.Join(userDataDir, "windowSizes.json")); err != nil {
		t.Fatalf("expected windowSizes.json to be copied: %v", err)
	}
	bgPayload, err := readMigratedBackground(first)
	if err != nil || bgPayload == nil || bgPayload.DataBase64 == "" {
		t.Fatalf("readMigratedBackground failed: payload=%+v err=%v", bgPayload, err)
	}

	if err := writeMigrationMarker(userDataDir, "migrated", first.SourceDir, len(first.LocalStorage)); err != nil {
		t.Fatalf("writeMigrationMarker failed: %v", err)
	}

	// 标记写入后二次启动应跳过迁移
	second := prepareElectronMigrationInDirs(userDataDir, configRoot, "", "HqHelper Beta")
	if second.ShouldMigrate {
		t.Fatal("expected ShouldMigrate=false after marker exists")
	}

	// 验证完全无 Electron 目录时会写入 no_source 标记并快速返回
	emptyUserData := filepath.Join(tmpRoot, "empty-userdata")
	emptyConfig := filepath.Join(tmpRoot, "empty-appdata")
	noSrc := prepareElectronMigrationInDirs(emptyUserData, emptyConfig, "", "HqHelper")
	if noSrc.ShouldMigrate {
		t.Fatal("expected ShouldMigrate=false when no Electron directory exists")
	}
	rawMarker, err := os.ReadFile(filepath.Join(emptyUserData, migrationMarkerFile))
	if err != nil {
		t.Fatalf("expected no_source marker file: %v", err)
	}
	var marker migrationMarker
	if err := json.Unmarshal(rawMarker, &marker); err != nil || marker.Status != "no_source" {
		t.Fatalf("unexpected marker contents: %s (err=%v)", string(rawMarker), err)
	}
}

func TestBuildPreloadScriptWithMigration(t *testing.T) {
	if s := buildPreloadScript("v7", nil); !strings.Contains(s, "const migrationPayload = null;") {
		t.Fatal("expected migrationPayload to be null when migration is nil")
	}

	data := &ElectronMigrationData{
		ShouldMigrate: true,
		LocalStorage: map[string]string{
			"user_config": "{\"note\":\"中文</script>\"}\u2028",
			"locale":      "zh",
		},
		HasBackground: true,
	}
	script := buildPreloadScript("v7", data)
	if strings.Contains(script, "__HQHELPER_MIGRATION_DATA__") {
		t.Fatal("expected __HQHELPER_MIGRATION_DATA__ placeholder to be replaced")
	}
	if strings.Contains(script, "</script>") {
		t.Fatal("expected </script> to be escaped in serialized payload")
	}
	if strings.ContainsRune(script, '\u2028') {
		t.Fatal("expected U+2028 line separator to be escaped")
	}
	if !strings.Contains(script, `"hasBackground":true`) {
		t.Fatal("expected hasBackground flag in serialized payload")
	}
}
