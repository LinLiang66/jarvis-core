package schedulerclient

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"jarvis-core/backend/internal/pkg/logx"
	storagesvc "jarvis-core/backend/internal/service/storage"
)

// RegisterStatSyncHandler 注册 stat.sync 任务处理器（MVP stub）。
func RegisterStatSyncHandler(c *Client) {
	c.RegisterHandler("stat.sync", func(ctx context.Context, params string) (string, error) {
		logx.Infof("[schedulerclient] stat.sync executed params=%s", params)
		return `{"ok":true,"message":"stat sync stub completed"}`, nil
	})
}

// RegisterDemoHelloHandler 注册 demo.hello 示例任务处理器。
func RegisterDemoHelloHandler(c *Client) {
	c.RegisterHandler(HandlerDemoHello, func(ctx context.Context, params string) (string, error) {
		now := time.Now().Format(time.RFC3339)
		logx.Infof("[schedulerclient] demo.hello executed at=%s params=%s", now, params)
		return fmt.Sprintf(`{"ok":true,"message":"hello at %s"}`, now), nil
	})
}

// RegisterFileCleanupDateDirHandler 注册按日期目录清理文件（磁盘 + 文件表）任务。
// 参数 folder 支持英文逗号分隔多目录，例如 {"folder":"feishu,other","retain_days":7}；
// 对每个 folder 下过期的 YYYY/MM/DD 日目录递归删除其全部子文件/子目录后再剪枝空月/年目录。
func RegisterFileCleanupDateDirHandler(c *Client, svc *storagesvc.Service) {
	c.RegisterHandler(storagesvc.HandlerFileCleanupDateDir, func(ctx context.Context, params string) (string, error) {
		p, err := storagesvc.ParseDateDirCleanupParams(params)
		if err != nil {
			return "", err
		}
		if svc == nil {
			return "", fmt.Errorf("storage service 未注入")
		}
		result, cleanupErr := svc.CleanupExpiredDateDirs(ctx, p)
		raw, marshalErr := json.Marshal(result)
		if marshalErr != nil {
			if cleanupErr != nil {
				return "", fmt.Errorf("%w; 结果序列化失败: %v", cleanupErr, marshalErr)
			}
			return "", marshalErr
		}
		logx.Infof("[schedulerclient] %s folders=%v retain_days=%d deleted_days=%d errors=%d",
			storagesvc.HandlerFileCleanupDateDir, result.Folders, result.RetainDays, result.DeletedDays, len(result.Errors))
		if cleanupErr != nil {
			// scheduler 失败上报只带 error 字符串，把摘要附上便于排查
			return "", fmt.Errorf("%w | result=%s", cleanupErr, string(raw))
		}
		return string(raw), nil
	})
}

// StartDefault 启动默认 worker 并注册内置 handler。
func StartDefault(ctx context.Context, cfg Config, storageSvc *storagesvc.Service) *Client {
	client := New(cfg)
	RegisterStatSyncHandler(client)
	RegisterDemoHelloHandler(client)
	RegisterFileCleanupDateDirHandler(client, storageSvc)
	client.Start(ctx)
	if cfg.Enabled() {
		log.Printf("[schedulerclient] worker enabled url=%s", cfg.ServerURL)
	}
	return client
}
