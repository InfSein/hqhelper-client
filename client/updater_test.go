package main

import (
	"archive/zip"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/netproxy"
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

func TestSimulatePing(t *testing.T) {
	var redirectTargetHit atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			if r.Method != http.MethodHead {
				t.Errorf("expected HEAD request, got %s", r.Method)
			}
			w.WriteHeader(http.StatusOK)
		case "/redirect":
			http.Redirect(w, r, "/redirect-target", http.StatusFound)
		case "/redirect-target":
			redirectTargetHit.Store(true)
			w.WriteHeader(http.StatusOK)
		case "/method-not-allowed":
			w.WriteHeader(http.StatusMethodNotAllowed)
		case "/bad-gateway":
			w.WriteHeader(http.StatusBadGateway)
		case "/gateway-timeout":
			w.WriteHeader(http.StatusGatewayTimeout)
		case "/proxy-auth":
			w.WriteHeader(http.StatusProxyAuthRequired)
		case "/slow":
			time.Sleep(250 * time.Millisecond)
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	res, err := SimulatePing(context.Background(), srv.URL+"/ok")
	if err != nil {
		t.Fatalf("SimulatePing /ok error: %v", err)
	}
	if ms, ok := res.(int64); !ok || ms < 0 {
		t.Fatalf("SimulatePing /ok expected non-negative int64, got %T (%v)", res, res)
	}

	res, err = SimulatePing(context.Background(), srv.URL+"/redirect")
	if err != nil {
		t.Fatalf("SimulatePing /redirect error: %v", err)
	}
	if _, ok := res.(int64); !ok {
		t.Fatalf("SimulatePing /redirect expected int64 latency, got %T (%v)", res, res)
	}
	if redirectTargetHit.Load() {
		t.Fatal("SimulatePing should not follow redirects")
	}

	res, err = SimulatePing(context.Background(), srv.URL+"/method-not-allowed")
	if err != nil {
		t.Fatalf("SimulatePing /method-not-allowed error: %v", err)
	}
	if _, ok := res.(int64); !ok {
		t.Fatalf("SimulatePing /method-not-allowed expected int64 latency, got %T (%v)", res, res)
	}

	for _, tc := range []struct {
		name  string
		input string
		want  string
	}{
		{"empty", "   ", "error"},
		{"unsupported scheme", "ftp://example.com", "error"},
		{"bad gateway", srv.URL + "/bad-gateway", "error"},
		{"proxy auth required", srv.URL + "/proxy-auth", "error"},
		{"gateway timeout", srv.URL + "/gateway-timeout", "timeout"},
	} {
		got, err := SimulatePing(context.Background(), tc.input)
		if err != nil || got != tc.want {
			t.Fatalf("SimulatePing(%s) = (%v, %v), want (%q, nil)", tc.name, got, err, tc.want)
		}
	}

	timeoutCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	got, err := SimulatePing(timeoutCtx, srv.URL+"/slow")
	if err != nil || got != "timeout" {
		t.Fatalf("SimulatePing /slow = (%v, %v), want (\"timeout\", nil)", got, err)
	}
}

func TestTransportsUseSystemProxy(t *testing.T) {
	wantPtr := reflect.ValueOf(netproxy.Proxy).Pointer()
	if sharedHTTPTransport.Proxy == nil || reflect.ValueOf(sharedHTTPTransport.Proxy).Pointer() != wantPtr {
		t.Fatal("sharedHTTPTransport does not use netproxy.Proxy")
	}
	if pingHTTPTransport.Proxy == nil || reflect.ValueOf(pingHTTPTransport.Proxy).Pointer() != wantPtr {
		t.Fatal("pingHTTPTransport does not use netproxy.Proxy")
	}
	if !pingHTTPTransport.DisableKeepAlives {
		t.Fatal("pingHTTPTransport should disable keep-alives")
	}
}

func TestHTTPGetDownloadAndPingRouteViaProxy(t *testing.T) {
	var (
		httpGetHit  atomic.Bool
		downloadHit atomic.Bool
		pingHTTPHit atomic.Bool
		pingConnect atomic.Bool
	)
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			if r.Host == "connect-test.invalid:443" {
				pingConnect.Store(true)
			}
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		switch r.URL.Path {
		case "/api/data":
			httpGetHit.Store(true)
			_, _ = w.Write([]byte("proxied-ok"))
		case "/update/pack.zip":
			downloadHit.Store(true)
			_, _ = w.Write([]byte("zip-bytes"))
		case "/ping":
			if r.Method == http.MethodHead {
				pingHTTPHit.Store(true)
			}
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer proxySrv.Close()

	proxyURL, err := url.Parse(proxySrv.URL)
	if err != nil {
		t.Fatal(err)
	}

	origShared := sharedHTTPTransport
	origPing := pingHTTPTransport
	t.Cleanup(func() {
		sharedHTTPTransport = origShared
		pingHTTPTransport = origPing
	})

	clonedShared := origShared.Clone()
	clonedShared.Proxy = http.ProxyURL(proxyURL)
	sharedHTTPTransport = clonedShared
	pingHTTPTransport = newPingHTTPTransport()

	body, err := HTTPGet(context.Background(), "http://proxy-test.invalid/api/data", 2000)
	if err != nil || body != "proxied-ok" || !httpGetHit.Load() {
		t.Fatalf("HTTPGet via proxy failed: body=%q err=%v hit=%v", body, err, httpGetHit.Load())
	}

	destPath := filepath.Join(t.TempDir(), "pack.zip")
	if err := downloadFileWithProgress(context.Background(), nil, "http://proxy-test.invalid/update/pack.zip", destPath); err != nil {
		t.Fatalf("downloadFileWithProgress via proxy failed: %v", err)
	}
	downloaded, err := os.ReadFile(destPath)
	if err != nil || string(downloaded) != "zip-bytes" || !downloadHit.Load() {
		t.Fatalf("downloaded file mismatch: content=%q err=%v hit=%v", string(downloaded), err, downloadHit.Load())
	}

	pingRes, err := SimulatePing(context.Background(), "http://proxy-test.invalid/ping")
	if err != nil || !pingHTTPHit.Load() {
		t.Fatalf("SimulatePing HTTP via proxy failed: res=%v err=%v hit=%v", pingRes, err, pingHTTPHit.Load())
	}
	if _, ok := pingRes.(int64); !ok {
		t.Fatalf("SimulatePing HTTP via proxy expected int64 latency, got %T (%v)", pingRes, pingRes)
	}

	// 未带协议的域名默认按 https 走系统代理（发起 CONNECT 隧道）
	connectRes, err := SimulatePing(context.Background(), "connect-test.invalid")
	if err != nil || connectRes != "error" || !pingConnect.Load() {
		t.Fatalf("SimulatePing bare host expected CONNECT via proxy: res=%v err=%v connectHit=%v", connectRes, err, pingConnect.Load())
	}
}
