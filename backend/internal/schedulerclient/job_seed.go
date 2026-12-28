package schedulerclient

import (
	"context"
	"errors"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	schedStatusEnabled  = "0"
	schedStatusDisabled = "1"
	schedTriggerCron    = "cron"
	// schedBlock* 是「同任务叠拍策略」（注册时可编辑），不是「占全局 worker 槽」。
	// serial=同 job 排队；parallel=同 job 允许多实例（有界）；discard=本 job 已在跑则丢本拍。
	// 真正不挡其它任务：handler 尽快 return / 独立有界池，见 Client.handlerSlots。
	schedBlockSerial     = "serial"
	schedBlockParallel   = "parallel"
	schedBlockDiscard    = "discard"
	schedRouteRoundRobin = "round_robin"
	schedExecuteCluster  = "cluster"
)

// schedJobDefinition 对齐 scheduler 库表 job_definition（独立库，默认 jarvis_scheduler）。
// 不引用 scheduler 模块，避免 backend 跨 module 依赖。
type schedJobDefinition struct {
	ID            int64  `gorm:"primaryKey"`
	GroupName     string `gorm:"size:64;default:default;index"`
	Name          string `gorm:"size:128;not null"`
	Handler       string `gorm:"size:64;not null;index"`
	TriggerType   string `gorm:"size:16;default:cron"`
	CronExpr      string `gorm:"size:64"`
	Params        string `gorm:"type:text"`
	BlockStrategy string `gorm:"size:32;default:parallel"`
	RouteStrategy string `gorm:"size:32;default:round_robin"`
	ExecuteMode   string `gorm:"size:32;default:cluster"`
	Status        string `gorm:"size:8;default:0;index"`
	Description   string `gorm:"size:512"`
	TimeoutSec    int    `gorm:"default:300"`
	RetryCount    int    `gorm:"default:0"`
	RetryInterval int    `gorm:"default:60"`
	ParallelCount int    `gorm:"default:1"`
	// CreatedAt/UpdatedAt 必须与 scheduler.JobDefinition 对齐。缺字段时 AutoMigrate
	// 建表不含时间列、Create 也不写；调度服务后补 DATETIME NOT NULL 会落成 0000-00-00，
	// 后台 PUT Save 再把零值写回即 Error 1292。
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (schedJobDefinition) TableName() string { return "job_definition" }

// SchedJobSpec 描述一个幂等 seed 的 cron 任务。Handler 是唯一业务键；Name 仅作调度台展示。
// 调度引擎是 cron.New(cron.WithSeconds())，CronExpr 必须 6 段（秒 分 时 日 月 周），时区跟 scheduler TZ。
type SchedJobSpec struct {
	Handler       string
	Name          string
	CronExpr      string
	Description   string
	TimeoutSec    int
	RetryCount    int
	RetryInterval int
	// Status 缺省启用；传 schedStatusDisabled 可只入库不派活。
	Status string
	// BlockStrategy 缺省 serial；仅在新行/存量空值时生效，运营在调度台改过的值不被覆盖。
	BlockStrategy string
}

// SeedSchedJob 把 spec 幂等写入调度表。已存在同 handler：只更新 cron/描述/超时等声明字段，
// 不重复插、不覆盖调度台已改的 block_strategy。返回 created / updated / unchanged。
func SeedSchedJob(ctx context.Context, db *gorm.DB, spec SchedJobSpec) (string, error) {
	if db == nil {
		return "", errors.New("调度库未打开")
	}
	if spec.Handler == "" || spec.Name == "" || spec.CronExpr == "" {
		return "", errors.New("调度任务 spec 缺 handler/name/cron")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	status := spec.Status
	if status == "" {
		status = schedStatusEnabled
	}
	block := spec.BlockStrategy
	if block == "" {
		block = schedBlockSerial
	}

	var existing schedJobDefinition
	err := db.WithContext(ctx).Where("handler = ?", spec.Handler).First(&existing).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}
	if err == nil {
		now := time.Now()
		updates := map[string]any{}
		if existing.CronExpr != spec.CronExpr {
			updates["cron_expr"] = spec.CronExpr
		}
		if existing.Description != spec.Description {
			updates["description"] = spec.Description
		}
		if spec.TimeoutSec > 0 && existing.TimeoutSec != spec.TimeoutSec {
			updates["timeout_sec"] = spec.TimeoutSec
		}
		if existing.Status != status {
			updates["status"] = status
		}
		// 禁止 Save 整行：零值 created_at 会被写成 0000-00-00。
		if existing.CreatedAt.IsZero() {
			updates["created_at"] = now
		}
		seedBackfillBlockStrategyIfEmpty(&existing, updates, block)
		if len(updates) == 0 {
			return "unchanged", nil
		}
		updates["updated_at"] = now
		if err := db.WithContext(ctx).Model(&existing).Updates(updates).Error; err != nil {
			return "", err
		}
		return "updated", nil
	}

	var nameHit int64
	if err := db.WithContext(ctx).Model(&schedJobDefinition{}).
		Where("name = ?", spec.Name).Count(&nameHit).Error; err != nil {
		return "", err
	}
	if nameHit > 0 {
		return "", errors.New("调度任务同名冲突，请在调度台核对 handler=" + spec.Handler)
	}

	timeoutSec := spec.TimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = 300
	}
	retryInterval := spec.RetryInterval
	if retryInterval <= 0 {
		retryInterval = 60
	}
	job := schedJobDefinition{
		GroupName:     "default",
		Name:          spec.Name,
		Handler:       spec.Handler,
		TriggerType:   schedTriggerCron,
		CronExpr:      spec.CronExpr,
		Params:        `{}`,
		BlockStrategy: normalizeBlockStrategy(block),
		RouteStrategy: schedRouteRoundRobin,
		ExecuteMode:   schedExecuteCluster,
		Status:        status,
		Description:   spec.Description,
		TimeoutSec:    timeoutSec,
		RetryCount:    spec.RetryCount,
		RetryInterval: retryInterval,
		ParallelCount: 1,
	}
	if err := db.WithContext(ctx).Create(&job).Error; err != nil {
		return "", err
	}
	return "created", nil
}

// SeedSchedJobFromEnv 启动时连调度库并 seed 单个任务。
// 业务决策：不走 HTTP 调调度管理 API / 不打本机 backend；直写 job_definition。
// 未配调度库连接则跳过（打日志），不阻断 backend 启动。
// 注意：本函数只写库，不通知引擎挂 cron；批量 seed 完后统一走 NotifySchedulerReloadJobs。
func SeedSchedJobFromEnv(ctx context.Context, spec SchedJobSpec) error {
	db, closer, err := openSchedulerJobDBFromEnv()
	if err != nil {
		return err
	}
	if db == nil {
		log.Printf("[schedulerclient] skip seed %s: 未配置 SCHEDULER_MYSQL_* / MYSQL_HOST，无法写 job_definition（SCHEDULER_ENABLE 开关不影响入库）",
			spec.Handler)
		return nil
	}
	defer closer()
	if err := db.WithContext(ctx).AutoMigrate(&schedJobDefinition{}); err != nil {
		return err
	}
	action, err := SeedSchedJob(ctx, db, spec)
	if err != nil {
		return err
	}
	log.Printf("[schedulerclient] seed %s action=%s cron=%s", spec.Handler, action, spec.CronExpr)
	return nil
}

func openSchedulerJobDBFromEnv() (*gorm.DB, func(), error) {
	dsn, ok := schedulerJobDSNFromEnv()
	if !ok {
		return nil, func() {}, nil
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Warn),
	})
	if err != nil {
		return nil, nil, err
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, nil, err
	}
	sqlDB.SetMaxOpenConns(2)
	sqlDB.SetMaxIdleConns(1)
	return db, func() { _ = sqlDB.Close() }, nil
}

// schedulerJobDSNFromEnv 优先 SCHEDULER_MYSQL_DSN / SCHEDULER_MYSQL_*，缺省回落业务 MYSQL_* + 库名 jarvis_scheduler。
func schedulerJobDSNFromEnv() (string, bool) {
	if dsn := strings.TrimSpace(os.Getenv("SCHEDULER_MYSQL_DSN")); dsn != "" {
		return dsn, true
	}
	host := firstNonEmptyEnv("SCHEDULER_MYSQL_HOST", "MYSQL_HOST")
	dbName := strings.TrimSpace(os.Getenv("SCHEDULER_MYSQL_DATABASE"))
	if dbName == "" {
		dbName = "jarvis_scheduler"
	}
	if host == "" || dbName == "" {
		return "", false
	}
	port := 3306
	if raw := strings.TrimSpace(firstNonEmptyEnv("SCHEDULER_MYSQL_PORT", "MYSQL_PORT")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			port = n
		}
	}
	user := firstNonEmptyEnv("SCHEDULER_MYSQL_USER", "MYSQL_USER")
	if user == "" {
		user = "root"
	}
	pass := firstNonEmptyEnv("SCHEDULER_MYSQL_PASSWORD", "MYSQL_PASSWORD")
	charset := firstNonEmptyEnv("SCHEDULER_MYSQL_CHARSET", "MYSQL_CHARSET")
	if charset == "" {
		charset = "utf8mb4"
	}
	return user + ":" + pass + "@tcp(" + host + ":" + strconv.Itoa(port) + ")/" + dbName +
		"?charset=" + charset + "&parseTime=True&loc=Local&timeout=5s&readTimeout=10s&writeTimeout=10s", true
}

func firstNonEmptyEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func normalizeBlockStrategy(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case schedBlockParallel:
		return schedBlockParallel
	case schedBlockSerial:
		return schedBlockSerial
	case schedBlockDiscard:
		return schedBlockDiscard
	default:
		// 未知/读库失败：只丢本拍，禁止当成无界并行。
		return schedBlockDiscard
	}
}

func seedBackfillBlockStrategyIfEmpty(existing *schedJobDefinition, updates map[string]any, fallback string) {
	if existing == nil || updates == nil {
		return
	}
	// 只补空：运营已在调度台改过的 parallel/discard/serial 禁止被 seed 覆盖。
	if strings.TrimSpace(existing.BlockStrategy) == "" {
		updates["block_strategy"] = normalizeBlockStrategy(fallback)
	}
}
