package logx

import (
	"encoding/json"
	"fmt"
	"log"
	"strings"
)

// Level 应用日志级别（debug 最详细）
type Level int

const (
	LevelDebug Level = iota
	LevelInfo
	LevelWarn
	LevelError
)

var current = LevelInfo

// Init 从环境变量解析：debug | info | warn | error
func Init(level string) {
	current = parseLevel(level)
	log.Printf("[logx] 日志级别=%s", levelName(current))
}

func parseLevel(s string) Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug", "trace":
		return LevelDebug
	case "warn", "warning":
		return LevelWarn
	case "error", "fatal":
		return LevelError
	default:
		return LevelInfo
	}
}

func levelName(l Level) string {
	switch l {
	case LevelDebug:
		return "debug"
	case LevelInfo:
		return "info"
	case LevelWarn:
		return "warn"
	case LevelError:
		return "error"
	default:
		return "info"
	}
}

// IsDebug 当前是否为 debug 级别
func IsDebug() bool {
	return current <= LevelDebug
}

// Enabled 当前配置是否允许输出该级别日志
func Enabled(level Level) bool {
	return current <= level
}

func Debugf(format string, args ...any) {
	if current > LevelDebug {
		return
	}
	log.Printf("[DEBUG] "+format, args...)
}

func Infof(format string, args ...any) {
	if current > LevelInfo {
		return
	}
	log.Printf("[INFO] "+format, args...)
}

func Warnf(format string, args ...any) {
	if current > LevelWarn {
		return
	}
	log.Printf("[WARN] "+format, args...)
}

func Errorf(format string, args ...any) {
	if current > LevelError {
		return
	}
	log.Printf("[ERROR] "+format, args...)
}

const logContentMaxLen = 300

// TruncateForLog 按 rune 截断日志内容，超过 max 时只保留前 max 并标注总长度。
// max<=0 时使用默认 300。避免按字节切开多字节中文，也避免单条日志过大。
func TruncateForLog(s string, max int) string {
	if max <= 0 {
		max = logContentMaxLen
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return fmt.Sprintf("%s...(truncated, total=%d)", string(runes[:max]), len(runes))
}

// JSON 格式化对象为 JSON 字符串
func JSON(v any) string {
	if v == nil {
		return "null"
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err.Error()
	}
	return string(b)
}
