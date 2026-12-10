package appmeta

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParsePackageMeta(t *testing.T) {
	raw := []byte(`{
		"name": " hqhelper-client ",
		"productName": " HqHelper ",
		"slug": " hqhelper ",
		"appId": " com.infSein.hqhelperDawntrail ",
		"version": " 3.1.0 ",
		"clientVersion": " v9 "
	}`)
	got, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse returned error: %v", err)
	}
	if got.Name != "hqhelper-client" ||
		got.ProductName != "HqHelper" ||
		got.Slug != "hqhelper" ||
		got.AppID != "com.infSein.hqhelperDawntrail" ||
		got.Version != "3.1.0" ||
		got.ClientVersion != "v9" {
		t.Fatalf("unexpected parsed meta: %+v", got)
	}

	// 未提供 productName 时回退至 name
	fallback, err := Parse([]byte(`{"name":"my-app","version":"1.0.0","clientVersion":"v8"}`))
	if err != nil {
		t.Fatalf("Parse fallback returned error: %v", err)
	}
	if fallback.ProductName != "my-app" {
		t.Fatalf("expected ProductName to fallback to 'my-app', got %q", fallback.ProductName)
	}
}

func TestLoadEmbeddedAndWorkingDirMeta(t *testing.T) {
	embedded, err := Load(false)
	if err != nil {
		t.Fatalf("Load(false) returned error: %v", err)
	}
	if embedded.Name == "" || embedded.ProductName == "" || embedded.Slug == "" || embedded.Version == "" || embedded.ClientVersion == "" {
		t.Fatalf("expected non-empty embedded package meta, got %+v", embedded)
	}

	// 验证磁盘上的 package.json 与嵌入副本保持一致
	rawDisk, err := os.ReadFile("package.json")
	if err != nil {
		t.Fatalf("read disk package.json failed: %v", err)
	}
	diskMeta, err := Parse(rawDisk)
	if err != nil {
		t.Fatalf("parse disk package.json failed: %v", err)
	}
	if embedded != diskMeta {
		t.Fatalf("embedded meta %+v differs from disk meta %+v", embedded, diskMeta)
	}

	// 验证 preferWorkingDir=true 时会优先读取当前工作目录的 package.json
	tmpDir := t.TempDir()
	customPkg := `{"name":"custom-electron","productName":"Custom App","slug":"custom-app","appId":"com.example.custom","version":"9.9.9","clientVersion":"v99"}`
	if err := os.WriteFile(filepath.Join(tmpDir, "package.json"), []byte(customPkg), 0o644); err != nil {
		t.Fatalf("write temp package.json failed: %v", err)
	}
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd failed: %v", err)
	}
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("Chdir failed: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	loaded, err := Load(true)
	if err != nil {
		t.Fatalf("Load(true) failed: %v", err)
	}
	if loaded.ClientVersion != "v99" || loaded.ProductName != "Custom App" || loaded.Name != "custom-electron" {
		t.Fatalf("expected working dir package.json to override embedded, got %+v", loaded)
	}
}
