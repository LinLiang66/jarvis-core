package middleware

import (
	"fmt"
	"time"

	"github.com/gin-gonic/gin"

	"jarvis-core/backend/internal/pkg/logx"
)

// AccessLogger 按应用日志级别输出 HTTP 访问日志：
// 2xx/3xx → info，4xx → warn，5xx → error
func AccessLogger() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()

		level := accessLogLevel(c.Writer.Status())
		if !logx.Enabled(level) {
			return
		}

		path := c.Request.URL.Path
		if raw := c.Request.URL.RawQuery; raw != "" {
			path = path + "?" + raw
		}

		now := time.Now()
		msg := fmt.Sprintf("[GIN] %s | %3d | %15s | %-7s %s",
			now.Format("2006/01/02 - 15:04:05"),
			c.Writer.Status(),
			c.ClientIP(),
			c.Request.Method,
			path,
		)

		switch level {
		case logx.LevelError:
			logx.Errorf("%s", msg)
		case logx.LevelWarn:
			logx.Warnf("%s", msg)
		default:
			logx.Infof("%s", msg)
		}
	}
}

func accessLogLevel(status int) logx.Level {
	switch {
	case status >= 500:
		return logx.LevelError
	case status >= 400:
		return logx.LevelWarn
	default:
		return logx.LevelInfo
	}
}
