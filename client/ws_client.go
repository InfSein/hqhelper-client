package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/websocket"
)

const (
	wsReconnectDelay  = 5 * time.Second
	wsConnectDebounce = 300 * time.Millisecond
	wsTestTimeout     = 5 * time.Second
)

// ConnectionSettings 对应前端传入的 WebSocket 连接配置
type ConnectionSettings struct {
	Port  int    `json:"port"`
	Token string `json:"token"`
}

// ConnectionTestResult 对应前端期待的连接测试结果
type ConnectionTestResult struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

// FishXIVClient 负责连接本地 FishXIVItemReader WebSocket 并向前端广播状态和消息
type FishXIVClient struct {
	mu              sync.Mutex
	ws              *websocket.Conn
	settings        *ConnectionSettings
	status          string
	shouldReconnect bool
	connectTimer    *time.Timer
	reconnectTimer  *time.Timer
	gen             uint64
}

// NewFishXIVClient 创建 WebSocket 客户端实例
func NewFishXIVClient() *FishXIVClient {
	return &FishXIVClient{
		status: "disconnected",
	}
}

func normalizeWsSettings(s ConnectionSettings) (ConnectionSettings, bool) {
	token := strings.TrimSpace(s.Token)
	if s.Port < 1 || s.Port > 65535 || token == "" {
		return ConnectionSettings{}, false
	}
	return ConnectionSettings{Port: s.Port, Token: token}, true
}

func buildFishXIVURL(s ConnectionSettings) string {
	return fmt.Sprintf("ws://127.0.0.1:%d/inventory?token=%s", s.Port, url.QueryEscape(s.Token))
}

func dialWebSocketWithTimeout(rawURL string, timeout time.Duration) (*websocket.Conn, error) {
	cfg, err := websocket.NewConfig(rawURL, "http://127.0.0.1/")
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}

	rawConn, err := net.DialTimeout("tcp", u.Host, timeout)
	if err != nil {
		return nil, err
	}
	if err := rawConn.SetDeadline(time.Now().Add(timeout)); err != nil {
		_ = rawConn.Close()
		return nil, err
	}

	wsConn, err := websocket.NewClient(cfg, rawConn)
	if err != nil {
		_ = rawConn.Close()
		return nil, err
	}
	// 握手完成后清除超时，避免长连接空闲时触发读写截止
	_ = rawConn.SetDeadline(time.Time{})
	return wsConn, nil
}

// Connect 按配置启动防抖后的自动重连 WebSocket 会话
func (c *FishXIVClient) Connect(settings ConnectionSettings) bool {
	normalized, ok := normalizeWsSettings(settings)
	if !ok {
		c.setStatus("error")
		return false
	}

	c.mu.Lock()
	c.settings = &normalized
	c.shouldReconnect = true
	if c.connectTimer != nil {
		c.connectTimer.Stop()
	}
	c.gen++
	expectedGen := c.gen
	done := make(chan struct{})
	c.connectTimer = time.AfterFunc(wsConnectDebounce, func() {
		defer close(done)
		c.openConnection(normalized, expectedGen)
	})
	c.mu.Unlock()

	<-done
	return true
}

// Disconnect 主动断开连接并停止后续自动重连
func (c *FishXIVClient) Disconnect() {
	c.mu.Lock()
	c.shouldReconnect = false
	c.settings = nil
	c.gen++
	if c.connectTimer != nil {
		c.connectTimer.Stop()
		c.connectTimer = nil
	}
	if c.reconnectTimer != nil {
		c.reconnectTimer.Stop()
		c.reconnectTimer = nil
	}
	conn := c.ws
	c.ws = nil
	c.mu.Unlock()

	if conn != nil {
		_ = conn.Close()
	}
	c.setStatus("disconnected")
}

// TestConnection 发起一次性 WebSocket 握手测试并返回中文结果提示
func (c *FishXIVClient) TestConnection(settings ConnectionSettings) ConnectionTestResult {
	normalized, ok := normalizeWsSettings(settings)
	if !ok {
		return ConnectionTestResult{Success: false, Message: "端口或密钥无效"}
	}

	conn, err := dialWebSocketWithTimeout(buildFishXIVURL(normalized), wsTestTimeout)
	if err != nil {
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return ConnectionTestResult{Success: false, Message: "连接超时，请确认插件已启动"}
		}
		msg := err.Error()
		if msg == "" {
			msg = "连接失败，请确认端口和密钥正确"
		}
		return ConnectionTestResult{Success: false, Message: msg}
	}
	_ = conn.Close()
	return ConnectionTestResult{Success: true, Message: "连接成功"}
}

func (c *FishXIVClient) openConnection(settings ConnectionSettings, expectedGen uint64) {
	c.mu.Lock()
	if c.gen != expectedGen || !c.shouldReconnect {
		c.mu.Unlock()
		return
	}
	if c.reconnectTimer != nil {
		c.reconnectTimer.Stop()
		c.reconnectTimer = nil
	}
	oldConn := c.ws
	c.ws = nil
	c.mu.Unlock()

	if oldConn != nil {
		_ = oldConn.Close()
	}
	c.setStatus("connecting")

	conn, err := dialWebSocketWithTimeout(buildFishXIVURL(settings), wsTestTimeout)
	if err != nil {
		c.mu.Lock()
		stillCurrent := c.gen == expectedGen && c.shouldReconnect
		c.mu.Unlock()
		if !stillCurrent {
			return
		}
		logError("[FishXIVItemReader] WebSocket 连接失败: " + err.Error())
		c.setStatus("error")
		c.scheduleReconnect(expectedGen)
		return
	}

	c.mu.Lock()
	if c.gen != expectedGen || !c.shouldReconnect {
		c.mu.Unlock()
		_ = conn.Close()
		return
	}
	c.ws = conn
	c.mu.Unlock()

	c.setStatus("connected")
	go c.readLoop(conn, expectedGen)
}

func (c *FishXIVClient) readLoop(conn *websocket.Conn, expectedGen uint64) {
	for {
		var raw string
		err := websocket.Message.Receive(conn, &raw)
		if err != nil {
			c.mu.Lock()
			isCurrent := c.gen == expectedGen && c.ws == conn
			if isCurrent {
				c.ws = nil
			}
			shouldRetry := isCurrent && c.shouldReconnect
			c.mu.Unlock()

			_ = conn.Close()
			if !isCurrent {
				return
			}
			if !errors.Is(err, io.EOF) {
				logError("[FishXIVItemReader] WebSocket 错误: " + err.Error())
				c.setStatus("error")
			}
			c.setStatus("disconnected")
			if shouldRetry {
				c.scheduleReconnect(expectedGen)
			}
			return
		}

		var payload any
		if err := json.Unmarshal([]byte(raw), &payload); err != nil {
			logError("[FishXIVItemReader] 消息解析失败: " + err.Error())
			continue
		}
		_ = WsMessageEvent.Broadcast(payload)
	}
}

func (c *FishXIVClient) scheduleReconnect(expectedGen uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != expectedGen || !c.shouldReconnect || c.settings == nil || c.reconnectTimer != nil {
		return
	}
	settings := *c.settings
	c.reconnectTimer = time.AfterFunc(wsReconnectDelay, func() {
		c.mu.Lock()
		c.reconnectTimer = nil
		c.mu.Unlock()
		c.openConnection(settings, expectedGen)
	})
}

func (c *FishXIVClient) setStatus(status string) {
	c.mu.Lock()
	if c.status == status {
		c.mu.Unlock()
		return
	}
	c.status = status
	c.mu.Unlock()
	_ = WsStatusEvent.Broadcast(status)
}
