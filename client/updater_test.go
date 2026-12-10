package main

import (
	"archive/zip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func createTestZip(t *testing.T, files map[string]string) string {
	t.Helper()
	zipPath := filepath.Join(t.TempDir(), "test.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return zipPath
}

func TestExtractZipFileAndSyncDir(t *testing.T) {
	zipPath := createTestZip(t, map[string]string{
		"dist/index.html":    "<html>new</html>",
		"dist/assets/app.js": "console.log(1)",
	})
	extractDir := filepath.Join(t.TempDir(), "extract")
	if err := extractZipFile(zipPath, extractDir); err != nil {
		t.Fatalf("extractZipFile failed: %v", err)
	}

	targetDir := filepath.Join(t.TempDir(), "target")
	if err := os.MkdirAll(filepath.Join(targetDir, "old-dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetDir, "stale.txt"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetDir, baseHashFileName), []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := syncDir(filepath.Join(extractDir, "dist"), targetDir); err != nil {
		t.Fatalf("syncDir failed: %v", err)
	}

	gotHTML, err := os.ReadFile(filepath.Join(targetDir, "index.html"))
	if err != nil || string(gotHTML) != "<html>new</html>" {
		t.Fatalf("index.html mismatch: got %q, err %v", string(gotHTML), err)
	}
	if _, err := os.Stat(filepath.Join(targetDir, "stale.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected stale.txt to be removed")
	}
	if _, err := os.Stat(filepath.Join(targetDir, "old-dir")); !os.IsNotExist(err) {
		t.Fatalf("expected old-dir to be removed")
	}
	if _, err := os.Stat(filepath.Join(targetDir, baseHashFileName)); err != nil {
		t.Fatalf("expected base hash file to be preserved: %v", err)
	}
}

func TestExtractZipFileRejectsZipSlip(t *testing.T) {
	zipPath := createTestZip(t, map[string]string{
		"../evil.txt": "bad",
	})
	err := extractZipFile(zipPath, filepath.Join(t.TempDir(), "extract"))
	if err == nil {
		t.Fatal("expected Zip Slip error, got nil")
	}
}

func TestHTTPGet(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/missing":
			w.WriteHeader(http.StatusNotFound)
		case "/slow":
			time.Sleep(300 * time.Millisecond)
			_, _ = w.Write([]byte("slow"))
		}
	}))
	defer srv.Close()

	body, err := HTTPGet(context.Background(), srv.URL+"/ok", 2000)
	if err != nil || body != `{"ok":true}` {
		t.Fatalf("HTTPGet /ok unexpected: body=%q err=%v", body, err)
	}

	_, err = HTTPGet(context.Background(), srv.URL+"/missing", 2000)
	if err == nil || !strings.Contains(err.Error(), "AxiosError: Request failed with status code 404") {
		t.Fatalf("expected AxiosError 404 message, got: %v", err)
	}

	_, err = HTTPGet(context.Background(), srv.URL+"/slow", 50)
	if err == nil {
		t.Fatal("expected timeout error, got nil")
	}
}
