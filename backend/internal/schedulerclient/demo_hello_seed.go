package schedulerclient

import "context"

// HandlerDemoHello demo.hello 示例任务 handler（注册见 handlers.go）。
const HandlerDemoHello = "demo.hello"

const (
	// 与 scheduler/internal/database/seed.go 展示名对齐，避免同 handler 不同名并存。
	DemoHelloJobName = "示例-Hello定时任务"

	// DemoHelloCron 每 30 分钟一次。
	// 调度引擎 6 段（含秒），TZ 跟 scheduler TZ 配置。
	DemoHelloCron = "0 */30 * * * *"
)

const demoHelloDesc = "demo.hello 示例任务。cron 0 */30 * * * *（每 30 分钟）。SCHEDULER_ENABLE 关闭时本行仍写入调度表，启用后按 cron 派活到 backend worker 本地 handler，不走 HTTP 自调。仅演示 seed 写库后自动注册链路，可在调度台停用或删除。"

func SeedDemoHelloJobFromEnv(ctx context.Context) error {
	return SeedSchedJobFromEnv(ctx, SchedJobSpec{
		Handler:     HandlerDemoHello,
		Name:        DemoHelloJobName,
		CronExpr:    DemoHelloCron,
		Description: demoHelloDesc,
		TimeoutSec:  60,
	})
}
