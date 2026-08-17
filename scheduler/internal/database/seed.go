package database

import (
	"context"
	"log"

	"jarvis-core/scheduler/internal/model"
	"jarvis-core/scheduler/internal/store"
)

const (
	demoJobName    = "示例-Hello定时任务"
	demoJobHandler = "demo.hello"

	cleanupJobName    = "文件清理-按日期目录(feishu)"
	cleanupJobHandler = "file.cleanup.datedir"
)

// Seed 幂等写入示例定时任务（同名或同 handler 已存在则跳过）。
func Seed(ctx context.Context, s *store.Stores) error {
	if err := seedDemoJob(ctx, s); err != nil {
		return err
	}
	return seedFileCleanupDateDirJob(ctx, s)
}

func seedDemoJob(ctx context.Context, s *store.Stores) error {
	exists, err := s.JobExistsByNameOrHandler(ctx, demoJobName, demoJobHandler)
	if err != nil {
		return err
	}
	if exists {
		log.Printf("[seed] demo job already exists, skip name=%s handler=%s", demoJobName, demoJobHandler)
		return nil
	}

	job := model.JobDefinition{
		GroupName:     "default",
		Name:          demoJobName,
		Handler:       demoJobHandler,
		TriggerType:   model.TriggerCron,
		CronExpr:      "0 */5 * * * *",
		Params:        `{}`,
		BlockStrategy: model.BlockSerial,
		RouteStrategy: model.RouteRoundRobin,
		ExecuteMode:   model.ExecuteCluster,
		Status:        model.StatusEnabled,
		Description:   "示例任务，每5分钟打印日志",
		TimeoutSec:    60,
		RetryCount:    0,
		RetryInterval: 60,
		ParallelCount: 1,
	}
	if err := s.CreateJob(ctx, &job); err != nil {
		return err
	}
	log.Printf("[seed] created demo job id=%d name=%s handler=%s cron=%s", job.ID, job.Name, job.Handler, job.CronExpr)
	return nil
}

func seedFileCleanupDateDirJob(ctx context.Context, s *store.Stores) error {
	exists, err := s.JobExistsByName(ctx, cleanupJobName)
	if err != nil {
		return err
	}
	if exists {
		log.Printf("[seed] cleanup job already exists, skip name=%s handler=%s", cleanupJobName, cleanupJobHandler)
		return nil
	}

	job := model.JobDefinition{
		GroupName:     "default",
		Name:          cleanupJobName,
		Handler:       cleanupJobHandler,
		TriggerType:   model.TriggerCron,
		CronExpr:      "0 0 3 * * *",
		Params:        `{"folder":"feishu,other","retain_days":7}`,
		BlockStrategy: model.BlockSerial,
		RouteStrategy: model.RouteRoundRobin,
		ExecuteMode:   model.ExecuteCluster,
		Status:        model.StatusDisabled,
		Description:   "清理各 folder 下过期 YYYY/MM/DD 日目录树（含子文件，磁盘+文件表）。folder 支持英文逗号多分隔，如 feishu,other。默认禁用，确认参数后启用。",
		TimeoutSec:    1800,
		RetryCount:    1,
		RetryInterval: 300,
		ParallelCount: 1,
	}
	if err := s.CreateJob(ctx, &job); err != nil {
		return err
	}
	log.Printf("[seed] created cleanup job id=%d name=%s handler=%s cron=%s status=disabled", job.ID, job.Name, job.Handler, job.CronExpr)
	return nil
}
