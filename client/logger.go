package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

const maxLogFileSize = 10024300 // 单日日志文件上限约 10MB，与原 Electron 配置对齐

type dailyLogger struct {
	mu  sync.Mutex
	dir string
}

var appLogger = &dailyLogger{}

// initLogger 初始化日志目录（开发环境写到当前目录 log/，打包后写到系统日志目录）
func initLogger() {
	if mygo.IsDev() {
		appLogger.setDir("log")
		return
	}
	dir, err := mygo.App.Path(mygo.PathLogs)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[logger] 获取系统日志目录失败，回退到相对路径 log: %v\n", err)
		appLogger.setDir("log")
		return
	}
	appLogger.setDir(dir)
}

func (l *dailyLogger) setDir(dir string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.dir = dir
}

func (l *dailyLogger) write(level, msg string) {
	now := time.Now()
	line := fmt.Sprintf("[%s.%03d] [%s] %s\n", now.Format("2006-01-02 15:04:05"), now.Nanosecond()/1e6, level, msg)

	l.mu.Lock()
	dir := l.dir
	if dir == "" {
		dir = "log"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		l.mu.Unlock()
		fmt.Fprintf(os.Stderr, "[logger] 创建日志目录失败 (%s): %v | %s", dir, err, line)
		return
	}
	fileName := fmt.Sprintf("%d-%d-%d.log", now.Year(), int(now.Month()), now.Day())
	logPath := filepath.Join(dir, fileName)

	if info, err := os.Stat(logPath); err == nil && info.Size() >= maxLogFileSize {
		l.mu.Unlock()
		return
	}

	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		l.mu.Unlock()
		fmt.Fprintf(os.Stderr, "[logger] 打开日志文件失败 (%s): %v | %s", logPath, err, line)
		return
	}
	_, writeErr := f.WriteString(line)
	closeErr := f.Close()
	l.mu.Unlock()

	if writeErr != nil {
		fmt.Fprintf(os.Stderr, "[logger] 写入日志失败: %v\n", writeErr)
	}
	if closeErr != nil {
		fmt.Fprintf(os.Stderr, "[logger] 关闭日志文件失败: %v\n", closeErr)
	}
}

func logDebug(msg string) { appLogger.write("debug", msg) }
func logInfo(msg string)  { appLogger.write("info", msg) }
func logWarn(msg string)  { appLogger.write("warn", msg) }
func logError(msg string) { appLogger.write("error", msg) }
