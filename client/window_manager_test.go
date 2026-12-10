package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeChildWindowURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{
			in:   "http://mygo.localhost/#/gatherclock?mode=overlay",
			want: "mygo://localhost/#/gatherclock?mode=overlay",
		},
		{
			in:   "HTTP://MYGO.LOCALHOST/index.html#/workflow_process?mode=overlay",
			want: "mygo://localhost/index.html#/workflow_process?mode=overlay",
		},
		{
			in:   "http://localhost:5173/#/gatherclock?mode=overlay",
			want: "http://localhost:5173/#/gatherclock?mode=overlay",
		},
		{
			in:   "mygo://localhost/#/gatherclock?mode=overlay",
			want: "mygo://localhost/#/gatherclock?mode=overlay",
		},
	}

	for _, tc := range cases {
		if got := normalizeChildWindowURL(tc.in); got != tc.want {
			t.Fatalf("normalizeChildWindowURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestWindowStateJSONRoundtrip(t *testing.T) {
	dir := t.TempDir()
	sizesPath := filepath.Join(dir, "windowSizes.json")
	positionsPath := filepath.Join(dir, "windowPositions.json")

	sizes := map[string]windowSize{"gatherclock": {Width: 800, Height: 600}}
	if err := saveJSONMap(sizesPath, sizes); err != nil {
		t.Fatalf("saveJSONMap sizes failed: %v", err)
	}
	gotSizes := loadJSONMap[windowSize](sizesPath)
	if gotSizes["gatherclock"].Width != 800 || gotSizes["gatherclock"].Height != 600 {
		t.Fatalf("unexpected sizes loaded: %+v", gotSizes)
	}

	positions := map[string]windowPosition{"gatherclock": {X: 120, Y: 240}}
	if err := saveJSONMap(positionsPath, positions); err != nil {
		t.Fatalf("saveJSONMap positions failed: %v", err)
	}
	gotPositions := loadJSONMap[windowPosition](positionsPath)
	if gotPositions["gatherclock"].X != 120 || gotPositions["gatherclock"].Y != 240 {
		t.Fatalf("unexpected positions loaded: %+v", gotPositions)
	}
}

func TestBuildPreloadScript(t *testing.T) {
	s := buildPreloadScript("v7", nil)
	if strings.Contains(s, "__HQHELPER_CLIENT_VERSION__") {
		t.Fatal("expected __HQHELPER_CLIENT_VERSION__ placeholder to be replaced")
	}
	if !strings.Contains(s, `"v7"`) {
		t.Fatal("expected injected version string \"v7\"")
	}
	if !strings.Contains(s, "resetMainWindowBounds") || !strings.Contains(s, "ElectronAPI.ResetMainWindowBounds") {
		t.Fatal("expected preload script to expose resetMainWindowBounds bridge")
	}
}
