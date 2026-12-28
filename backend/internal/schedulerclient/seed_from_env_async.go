package schedulerclient

import (
	"context"
	"log"
	"time"
)

// JobSeedStep 一个幂等 seed 步骤：name 用 handler 名，便于 reload-notify 对齐。
type JobSeedStep struct {
	Name string
	Fn   func(context.Context) error
}

// SeedAllJobsFromEnvAsync 异步幂等写入调度库 job_definition；失败打日志，不挡 Listen。
// 写库后统一 NotifySchedulerReloadJobs 通知调度引擎按库行挂/卸 cron（写库后自动注册）。
func SeedAllJobsFromEnvAsync() {
	go func() {
		start := time.Now()
		ctx := context.Background()
		steps := []JobSeedStep{
			{HandlerDemoHello, SeedDemoHelloJobFromEnv},
		}
		var failed []string
		handlers := make([]string, 0, len(steps))
		for _, s := range steps {
			handlers = append(handlers, s.Name)
			if err := s.Fn(ctx); err != nil {
				log.Printf("[schedulerclient] seed %s failed: %v", s.Name, err)
				failed = append(failed, s.Name)
			}
		}
		NotifySchedulerReloadJobs(ctx, handlers)
		elapsed := time.Since(start).Round(time.Millisecond)
		if len(failed) > 0 {
			log.Printf("[schedulerclient] seed finished with failures=%v in %s", failed, elapsed)
			return
		}
		log.Printf("[schedulerclient] seed finished ok in %s", elapsed)
	}()
}
