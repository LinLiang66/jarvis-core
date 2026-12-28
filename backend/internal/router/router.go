package router

import (
	"context"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"jarvis-core/backend/internal/config"
	"jarvis-core/backend/internal/database"
	"jarvis-core/backend/internal/handler/auth"
	"jarvis-core/backend/internal/handler/health"
	openh "jarvis-core/backend/internal/handler/openplatform"
	schedh "jarvis-core/backend/internal/handler/scheduler"
	"jarvis-core/backend/internal/handler/system"
	"jarvis-core/backend/internal/middleware"
	"jarvis-core/backend/internal/pkg/logx"
	"jarvis-core/backend/internal/schedulerclient"
	"jarvis-core/backend/internal/model"
	storagesvc "jarvis-core/backend/internal/service/storage"
	opsvc "jarvis-core/backend/internal/service/openplatform"
)

// Setup 装配路由；ctx 用于 CallLogBuffer / StatSync 可取消退出。
// 返回的 shutdown 应在 HTTP Shutdown 之后调用：取消 ctx → Wait/Flush 调用日志 → Flush 统计/配额。
func Setup(ctx context.Context, cfg *config.Config, app *database.App) (*gin.Engine, func()) {
	if logx.IsDebug() {
		gin.SetMode(gin.DebugMode)
	} else {
		gin.SetMode(gin.ReleaseMode)
	}

	r := gin.New()
	r.Use(middleware.AccessLogger(), gin.Recovery())
	r.Use(func(c *gin.Context) {
		c.Header("Access-Control-Allow-Origin", "*")
		c.Header("Access-Control-Allow-Methods", "GET,POST,PUT,DELETE,OPTIONS")
		c.Header("Access-Control-Allow-Headers", "Authorization,Content-Type,api-key")
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(204)
			return
		}
		c.Next()
	})

	r.GET("/health", health.New(app).Health)

	api := r.Group("/api/v1")
	authH := auth.New(app, cfg)
	authH.Register(api.Group("/auth"))

	opSession := opsvc.NewSessionStore(app.Redis)
	opStatStore := opsvc.NewStatStore(app.Redis, app.Stores.OpenAPIStat)
	opAppCache := opsvc.NewAppCache(app.Stores.OpenApp, app.Redis)
	opQuotaStore := opsvc.NewQuotaStore(app.Redis, app.Stores.OpenApp)
	opStatSync := opsvc.NewStatSync(opStatStore, opQuotaStore)
	opStatSync.Start(ctx)
	opCallLogs := opsvc.NewCallLogBuffer(app.Stores.OpenAPIStat)
	opCallLogs.Start(ctx)
	if opStatStore.Enabled() {
		log.Println("[openplatform] stat store: redis hourly buckets, sync to mysql at :05 each hour")
		log.Println("[openplatform] quota store: redis real-time deduct/calls, mysql flushed every 2m + hourly stat sync")
	} else {
		log.Println("[openplatform] stat store: mysql direct fallback (enable REDIS_ENABLE for cluster)")
	}
	log.Println("[openplatform] call log: async buffer batch insert to mysql")
	log.Println("[openplatform] app meta cache: local TTL + redis, auth path avoids per-request open_apps SELECT")
	opService := opsvc.NewService(app.Stores.OpenApp, app.Stores.OpenAPIStat, app.Stores.OpenAPIAction, opStatStore, opQuotaStore, opSession, opCallLogs, opAppCache)

	go func() {
		t := time.Now()
		n, err := opService.SyncActionRegistry(context.Background())
		if err != nil {
			log.Printf("[openplatform] action registry sync failed: %v", err)
			return
		}
		log.Printf("[openplatform] action registry synced: %d actions in %v", n, time.Since(t))
	}()
	openh.NewGatewayHandler(opService).Register(api.Group("/open"))

	secured := api.Group("")
	secured.Use(middleware.Auth(cfg, app.Session))
	openAdmin := openh.NewAdminHandler(app.Stores, opService)
	openAdmin.Register(secured.Group("/open-app"))
	openh.NewActionHandler(opService).Register(secured.Group("/open-app"))
	openh.NewDocHandler(opService).Register(secured.Group("/open-app"))
	system.Register(secured, app, cfg)
	schedh.New(cfg).Register(secured.Group("/scheduler"))

	fileStorage := storagesvc.NewService(cfg, app.Stores)
	schedulerclient.StartDefault(context.Background(), schedulerclient.ConfigFromEnv(), fileStorage)
	// seed 直写 job_definition 后 POST reload，通知调度引擎挂 cron（与 SCHEDULER_ENABLE 无关）。
	schedulerclient.SeedAllJobsFromEnvAsync()

	registerLocalStatic(r, cfg, app)

	return r, func() {
		// ctx 已取消：先等后台协程排空各自缓冲，再 Flush 兜底。
		opCallLogs.Wait()
		opCallLogs.Flush()
		opStatSync.Wait()
		opStatSync.Flush()
	}
}

func registerLocalStatic(r *gin.Engine, cfg *config.Config, app *database.App) {
	list, err := app.Stores.SysStorage.List(context.Background(), model.StorageTypeLocal)
	if err != nil {
		return
	}
	for _, st := range list {
		if st.Status != "0" {
			continue
		}
		root := strings.TrimSpace(st.BucketName)
		if root == "" {
			root = cfg.UploadDir
		}
		_ = storagesvc.EnsureLocalDir(root)
		prefix := strings.TrimRight(cfg.StaticURLPrefix, "/") + "/" + st.Code
		r.Static(prefix, root)
	}
}
