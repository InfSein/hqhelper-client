package main

import (
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	"golang.org/x/net/websocket"
)

func TestNormalizeWsSettings(t *testing.T) {
	if _, ok := normalizeWsSettings(ConnectionSettings{Port: 0, Token: "abc"}); ok {
		t.Fatal("expected port 0 to fail")
	}
	if _, ok := normalizeWsSettings(ConnectionSettings{Port: 70000, Token: "abc"}); ok {
		t.Fatal("expected port 70000 to fail")
	}
	if _, ok := normalizeWsSettings(ConnectionSettings{Port: 8080, Token: "   "}); ok {
		t.Fatal("expected empty token to fail")
	}
	got, ok := normalizeWsSettings(ConnectionSettings{Port: 12345, Token: " secret "})
	if !ok || got.Port != 12345 || got.Token != "secret" {
		t.Fatalf("unexpected normalized settings: %+v ok=%v", got, ok)
	}
}

func TestFishXIVClientTestConnectionAndConnect(t *testing.T) {
	receivedToken := make(chan string, 1)
	srv := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		receivedToken <- ws.Request().URL.Query().Get("token")
		_ = websocket.Message.Send(ws, `{"type":"inventory","items":[1,2]}`)
		var dummy string
		_ = websocket.Message.Receive(ws, &dummy)
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}

	client := NewFishXIVClient()
	invalid := client.TestConnection(ConnectionSettings{Port: -1, Token: ""})
	if invalid.Success {
		t.Fatalf("expected invalid settings test to fail: %+v", invalid)
	}

	res := client.TestConnection(ConnectionSettings{Port: port, Token: "tok-1"})
	if !res.Success {
		t.Fatalf("expected TestConnection success, got: %+v", res)
	}
	if got := <-receivedToken; got != "tok-1" {
		t.Fatalf("expected token tok-1, got %q", got)
	}

	if !client.Connect(ConnectionSettings{Port: port, Token: "tok-2"}) {
		t.Fatal("expected Connect to return true")
	}
	if got := <-receivedToken; got != "tok-2" {
		t.Fatalf("expected token tok-2, got %q", got)
	}
	client.Disconnect()
}
