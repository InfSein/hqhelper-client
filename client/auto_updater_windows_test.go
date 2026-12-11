//go:build windows

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestWindowsClientUpdateCacheReuse(t *testing.T) {
	userDataDir := t.TempDir()
	fakeExe := createFakePEBytes(minWindowsInstallerLen + 256)

	var downloadCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downloadCount.Add(1)
		_, _ = w.Write(fakeExe)
	}))
	defer srv.Close()

	req := AutoUpdateRequest{
		Kind:     "client",
		Version:  "v8",
		URLs:     []string{srv.URL + "/HqHelper.WinSetup.exe"},
		FileName: "HqHelper.WinSetup.exe",
	}

	st1, err := prepareWindowsClientUpdateIn(context.Background(), userDataDir, req)
	if err != nil || st1 == nil || st1.InstallerPath == "" {
		t.Fatalf("first prepare failed: state=%+v err=%v", st1, err)
	}
	if downloadCount.Load() != 1 {
		t.Fatalf("expected 1 download, got %d", downloadCount.Load())
	}

	// 同版本二次准备应直接复用本地已校验安装包，不再触发网络下载
	st2, err := prepareWindowsClientUpdateIn(context.Background(), userDataDir, req)
	if err != nil || st2 == nil || st2.InstallerPath != st1.InstallerPath {
		t.Fatalf("second prepare failed: state=%+v err=%v", st2, err)
	}
	if downloadCount.Load() != 1 {
		t.Fatalf("expected cached installer reuse without re-downloading, got %d downloads", downloadCount.Load())
	}
}
