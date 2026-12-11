package main

import (
	"context"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func setupBundledDir(t *testing.T, html string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "bundled")
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(html), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "assets", "app.js"), []byte("console.log('bundled')"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func createFakePEBytes(size int) []byte {
	if size < minWindowsInstallerLen {
		size = minWindowsInstallerLen
	}
	buf := make([]byte, size)
	buf[0] = 'M'
	buf[1] = 'Z'
	const peOffset = 0x80
	binary.LittleEndian.PutUint32(buf[60:64], peOffset)
	copy(buf[peOffset:peOffset+4], []byte{'P', 'E', 0, 0})
	return buf
}

func TestStaticSlotSwitchAndRollback(t *testing.T) {
	bundledDir := setupBundledDir(t, "<!doctype html><html><body>bundled</body></html>")
	userDataDir := t.TempDir()

	// 初始应返回内置目录
	gotDir, gotSlot := resolveStaticPagesDirIn(bundledDir, userDataDir)
	if gotDir != bundledDir || gotSlot != "" {
		t.Fatalf("expected bundled dir, got (%q, %q)", gotDir, gotSlot)
	}

	// 第一次热更新应写入 slot-a，且不影响内置目录
	v1Extract := filepath.Join(t.TempDir(), "v1")
	if err := os.MkdirAll(filepath.Join(v1Extract, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(v1Extract, "index.html"), []byte("<!doctype html><html><body>v1</body></html>"), 0o644)
	_ = os.WriteFile(filepath.Join(v1Extract, "assets", "v1.js"), []byte("1"), 0o644)

	slot1, err := installFrontendToInactiveSlot(v1Extract, bundledDir, userDataDir, gotSlot, "2.6.0")
	if err != nil || slot1 != slotNameA {
		t.Fatalf("install v1 failed: slot=%q err=%v", slot1, err)
	}

	gotDir, gotSlot = resolveStaticPagesDirIn(bundledDir, userDataDir)
	if gotSlot != slotNameA || !strings.HasSuffix(gotDir, slotNameA) {
		t.Fatalf("expected slot-a, got (%q, %q)", gotDir, gotSlot)
	}

	// 第二次热更新在 slot-a 运行期间应写入 slot-b，不触碰 slot-a
	v2Extract := filepath.Join(t.TempDir(), "v2")
	if err := os.MkdirAll(filepath.Join(v2Extract, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(v2Extract, "index.html"), []byte("<!doctype html><html><body>v2</body></html>"), 0o644)
	_ = os.WriteFile(filepath.Join(v2Extract, "assets", "v2.js"), []byte("2"), 0o644)

	slot2, err := installFrontendToInactiveSlot(v2Extract, bundledDir, userDataDir, gotSlot, "2.6.1")
	if err != nil || slot2 != slotNameB {
		t.Fatalf("install v2 failed: slot=%q err=%v", slot2, err)
	}
	// 确认仍在运行的 slot-a 完整未被修改
	slotAHTML, err := os.ReadFile(filepath.Join(userDataDir, staticSlotsDirName, slotNameA, "index.html"))
	if err != nil || !strings.Contains(string(slotAHTML), "v1") {
		t.Fatalf("expected running slot-a untouched, got %q, err=%v", string(slotAHTML), err)
	}

	// 模拟 slot-b 损坏（删除 index.html），重启解析应自动回滚到 slot-a
	if err := os.Remove(filepath.Join(userDataDir, staticSlotsDirName, slotNameB, "index.html")); err != nil {
		t.Fatal(err)
	}
	gotDir, gotSlot = resolveStaticPagesDirIn(bundledDir, userDataDir)
	if gotSlot != slotNameA || !strings.HasSuffix(gotDir, slotNameA) {
		t.Fatalf("expected automatic rollback to slot-a, got (%q, %q)", gotDir, gotSlot)
	}

	// 模拟 slot-a 也损坏，重启解析应安全回退到内置 bundledDir
	if err := os.Remove(filepath.Join(userDataDir, staticSlotsDirName, slotNameA, "index.html")); err != nil {
		t.Fatal(err)
	}
	gotDir, gotSlot = resolveStaticPagesDirIn(bundledDir, userDataDir)
	if gotDir != bundledDir || gotSlot != "" {
		t.Fatalf("expected fallback to bundledDir, got (%q, %q)", gotDir, gotSlot)
	}
}

func TestStaticSlotResetsWhenBundledChanges(t *testing.T) {
	bundledDir := setupBundledDir(t, "<!doctype html><html><body>bundled-v1</body></html>")
	userDataDir := t.TempDir()

	v1Extract := filepath.Join(t.TempDir(), "v1")
	_ = os.MkdirAll(v1Extract, 0o755)
	_ = os.WriteFile(filepath.Join(v1Extract, "index.html"), []byte("<!doctype html><html><body>hotfix</body></html>"), 0o644)

	if _, err := installFrontendToInactiveSlot(v1Extract, bundledDir, userDataDir, "", "2.6.0"); err != nil {
		t.Fatalf("install hotfix failed: %v", err)
	}

	// 模拟客户端升级带来新的内置前端
	_ = os.WriteFile(filepath.Join(bundledDir, "index.html"), []byte("<!doctype html><html><body>bundled-v2</body></html>"), 0o644)

	gotDir, gotSlot := resolveStaticPagesDirIn(bundledDir, userDataDir)
	if gotDir != bundledDir || gotSlot != "" {
		t.Fatalf("expected bundledDir after client upgrade, got (%q, %q)", gotDir, gotSlot)
	}
}

func TestPrepareFrontendAutoUpdateFallbackAndCorruptRejection(t *testing.T) {
	bundledDir := setupBundledDir(t, "<!doctype html><html><body>bundled</body></html>")
	userDataDir := t.TempDir()

	validZipPath := createTestZip(t, map[string]string{
		"dist/index.html":    "<!doctype html><html><body>updated-2.6.2</body></html>",
		"dist/assets/app.js": "console.log('updated')",
	})
	validZipBytes, err := os.ReadFile(validZipPath)
	if err != nil {
		t.Fatal(err)
	}
	corruptZipPath := createTestZip(t, map[string]string{
		"dist/readme.txt": "missing index.html",
	})
	corruptZipBytes, err := os.ReadFile(corruptZipPath)
	if err != nil {
		t.Fatal(err)
	}

	var badMirrorHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bad-mirror":
			badMirrorHits.Add(1)
			w.WriteHeader(http.StatusBadGateway)
		case "/good-pack.zip":
			_, _ = w.Write(validZipBytes)
		case "/corrupt-pack.zip":
			_, _ = w.Write(corruptZipBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// 测试首源失败时自动降级到备用源并成功写入备用槽位
	state, err := prepareFrontendAutoUpdateIn(context.Background(), bundledDir, userDataDir, "", AutoUpdateRequest{
		Kind:    "frontend",
		Version: "2.6.2",
		URLs:    []string{srv.URL + "/bad-mirror", srv.URL + "/good-pack.zip"},
	})
	if err != nil || state == nil || state.Version != "2.6.2" {
		t.Fatalf("prepareFrontendAutoUpdateIn failed: state=%+v err=%v", state, err)
	}
	if badMirrorHits.Load() != 1 {
		t.Fatalf("expected 1 hit on failed primary mirror, got %d", badMirrorHits.Load())
	}

	// 测试损坏更新包被拒绝，且已提交的 2.6.2 槽位不受任何影响
	_, err = prepareFrontendAutoUpdateIn(context.Background(), bundledDir, userDataDir, slotNameA, AutoUpdateRequest{
		Kind:    "frontend",
		Version: "2.6.3",
		URLs:    []string{srv.URL + "/corrupt-pack.zip"},
	})
	if err == nil {
		t.Fatal("expected error for corrupt frontend zip without index.html")
	}

	gotDir, gotSlot := resolveStaticPagesDirIn(bundledDir, userDataDir)
	if gotSlot != slotNameA {
		t.Fatalf("expected slot-a preserved after corrupt update, got (%q, %q)", gotDir, gotSlot)
	}
}

func TestValidateWindowsInstallerFile(t *testing.T) {
	dir := t.TempDir()

	validPath := filepath.Join(dir, "valid.exe")
	if err := os.WriteFile(validPath, createFakePEBytes(minWindowsInstallerLen+128), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := validateWindowsInstallerFile(validPath); err != nil {
		t.Fatalf("expected valid PE file to pass, got: %v", err)
	}

	htmlErrPath := filepath.Join(dir, "error.exe")
	if err := os.WriteFile(htmlErrPath, []byte("<html>404 Not Found</html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := validateWindowsInstallerFile(htmlErrPath); err == nil {
		t.Fatal("expected HTML error page to fail PE validation")
	}

	badSig := createFakePEBytes(minWindowsInstallerLen)
	badSig[0x80] = 'X'
	badSigPath := filepath.Join(dir, "badsig.exe")
	if err := os.WriteFile(badSigPath, badSig, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := validateWindowsInstallerFile(badSigPath); err == nil {
		t.Fatal("expected corrupted PE signature to fail validation")
	}
}
