package schedulerclient

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

// NotifySchedulerReloadJobs 在 seed 直写 job_definition 之后，通知调度进程按库行 ReloadJob。
// 业务决策：长期有效的 cron 靠 Start 一次挂上 + Admin 保存时 ReloadJob，不靠分钟轮询补登；
// backend seed 故意不走管理 API 写库，故写完后必须主动 reload，否则新行会一直只在库里、引擎内存无 entry。
// SCHEDULER_ENABLE 不影响；只要 SCHEDULER_SERVER_URL + Admin Token 可达就通知。
// 单 job 失败有限重试；仍失败只打日志（调度整段宕机时等其重启 Start 仍会 ListEnabledJobs 挂上）。
func NotifySchedulerReloadJobs(ctx context.Context, handlers []string) {
	if len(handlers) == 0 {
		return
	}
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("SCHEDULER_SERVER_URL")), "/")
	token := firstNonEmptyEnv("SCHEDULER_ADMIN_TOKEN", "ADMIN_TOKEN")
	if base == "" || token == "" {
		log.Printf("[schedulerclient] skip reload-notify: 未配置 SCHEDULER_SERVER_URL / SCHEDULER_ADMIN_TOKEN")
		return
	}
	db, closer, err := openSchedulerJobDBFromEnv()
	if err != nil {
		log.Printf("[schedulerclient] reload-notify open db: %v", err)
		return
	}
	if db == nil {
		return
	}
	defer closer()

	seen := make(map[string]struct{}, len(handlers))
	uniq := make([]string, 0, len(handlers))
	for _, h := range handlers {
		h = strings.TrimSpace(h)
		if h == "" {
			continue
		}
		if _, ok := seen[h]; ok {
			continue
		}
		seen[h] = struct{}{}
		uniq = append(uniq, h)
	}

	client := &http.Client{Timeout: 5 * time.Second}
	okN, failN, missN := 0, 0, 0
	for _, handler := range uniq {
		var job schedJobDefinition
		if err := db.WithContext(ctx).Where("handler = ?", handler).First(&job).Error; err != nil {
			missN++
			log.Printf("[schedulerclient] reload-notify miss handler=%s: %v", handler, err)
			continue
		}
		if err := postSchedulerJobReload(ctx, client, base, token, job.ID); err != nil {
			failN++
			log.Printf("[schedulerclient] reload-notify job=%d handler=%s: %v", job.ID, handler, err)
			continue
		}
		okN++
	}
	log.Printf("[schedulerclient] reload-notify done ok=%d fail=%d miss=%d handlers=%d", okN, failN, missN, len(uniq))
}

const reloadNotifyAttempts = 3

func postSchedulerJobReload(ctx context.Context, client *http.Client, base, token string, jobID int64) error {
	url := fmt.Sprintf("%s/admin/v1/jobs/%d/reload", base, jobID)
	var lastErr error
	for attempt := 1; attempt <= reloadNotifyAttempts; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
		if err != nil {
			return err
		}
		req.Header.Set("X-Scheduler-Token", token)
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
		} else {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return nil
			}
			lastErr = fmt.Errorf("http %d %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		if attempt < reloadNotifyAttempts {
			log.Printf("[schedulerclient] reload-notify retry job=%d attempt=%d/%d: %v", jobID, attempt, reloadNotifyAttempts, lastErr)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt) * time.Second):
			}
		}
	}
	return lastErr
}
