package openplatform

import (
	"context"
	"sync"
	"time"

	"jarvis-core/backend/internal/pkg/logx"
	"jarvis-core/backend/internal/store"
)

const (
	syncMinute         = 5
	syncLockTTL        = 10 * time.Minute
	catchUpScanCount   = 200
	quotaFlushInterval = 2 * time.Minute
	quotaFlushLockKey  = "open:quota:flush:lock"
	quotaFlushLockTTL  = 90 * time.Second
	quotaFlushScanCount = 500
)

// StatSync 每小时 :05 将上一小时 Redis 统计同步到 MySQL（集群分布式锁 + 补偿扫描）；
// 并每 2 分钟将配额余额/调用次数批量刷回 MySQL。
type StatSync struct {
	store      *StatStore
	quotaStore *QuotaStore
	startOnce  sync.Once
	wg         sync.WaitGroup
}

func NewStatSync(store *StatStore, quotaStore *QuotaStore) *StatSync {
	return &StatSync{store: store, quotaStore: quotaStore}
}

func (s *StatSync) Enabled() bool {
	return s.store != nil && s.store.Enabled()
}

// Start 启动定时同步；同一进程仅启动一次。
func (s *StatSync) Start(ctx context.Context) {
	if !s.Enabled() {
		return
	}
	s.startOnce.Do(func() {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.runLoop(ctx)
		}()
	})
}

// Wait 等待后台同步协程退出（应在取消 Start 所用 ctx 之后调用）。
func (s *StatSync) Wait() {
	if s == nil {
		return
	}
	s.wg.Wait()
}

func (s *StatSync) runLoop(ctx context.Context) {
	logx.Infof("[openplatform] stat sync started (hourly at :05, quota flush every %s)", quotaFlushInterval)
	s.runCatchUp(ctx)
	s.flushAllQuota(ctx)

	timer := time.NewTimer(time.Until(nextSyncAt(time.Now())))
	defer timer.Stop()
	quotaTicker := time.NewTicker(quotaFlushInterval)
	defer quotaTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			s.flushAllQuota(context.Background())
			return
		case now := <-timer.C:
			s.syncPreviousHour(ctx, now)
			s.runCatchUp(ctx)
			timer.Reset(time.Until(nextSyncAt(now)))
		case <-quotaTicker.C:
			s.flushAllQuota(ctx)
		}
	}
}

// nextSyncAt 返回下一次整点过 5 分的触发时间。
func nextSyncAt(now time.Time) time.Time {
	loc := now.Location()
	next := time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), syncMinute, 0, 0, loc)
	if !now.Before(next) {
		next = next.Add(time.Hour)
	}
	return next
}

func previousHourKey(now time.Time) string {
	return time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 0, 0, 0, now.Location()).
		Add(-time.Hour).Format("2006010215")
}

func (s *StatSync) syncPreviousHour(ctx context.Context, now time.Time) {
	hourKey := previousHourKey(now)
	if err := s.syncHour(ctx, hourKey); err != nil {
		logx.Infof("[openplatform] stat sync hour=%s failed: %v", hourKey, err)
	}
}

// runCatchUp 扫描 Redis 中已结束但未同步的小时桶，防止跨天或宕机漏同步。
func (s *StatSync) runCatchUp(ctx context.Context) {
	rdb := s.store.rdb
	if rdb == nil {
		return
	}
	keys, err := rdb.ScanKeys(ctx, statHourKeyPrefix+"*", catchUpScanCount)
	if err != nil {
		logx.Infof("[openplatform] stat catch-up scan failed: %v", err)
		return
	}
	cutoff := time.Now().Format("2006010215")
	for _, key := range keys {
		hourKey, ok := ParseHourKey(key)
		if !ok || hourKey >= cutoff {
			continue
		}
		if err := s.syncHour(ctx, hourKey); err != nil {
			logx.Infof("[openplatform] stat catch-up hour=%s failed: %v", hourKey, err)
		}
	}
}

func (s *StatSync) syncHour(ctx context.Context, hourKey string) error {
	if len(hourKey) != 10 {
		return nil
	}
	rdb := s.store.rdb
	stats := s.store.stats

	already, err := stats.IsHourSynced(ctx, hourKey)
	if err != nil {
		return err
	}
	if already {
		_ = rdb.Del(ctx, statHourKeyPrefix+hourKey)
		return nil
	}

	lockKey := syncLockKey(hourKey)
	token := newLockToken()
	acquired, err := rdb.SetNX(ctx, lockKey, token, syncLockTTL)
	if err != nil {
		return err
	}
	if !acquired {
		return nil
	}
	defer func() { _ = rdb.Unlock(ctx, lockKey, token) }()

	already, err = stats.IsHourSynced(ctx, hourKey)
	if err != nil {
		return err
	}
	if already {
		_ = rdb.Del(ctx, statHourKeyPrefix+hourKey)
		return nil
	}

	hKey := statHourKeyPrefix + hourKey
	fields, err := rdb.HGetAll(ctx, hKey)
	if err != nil {
		return err
	}
	entries := ParseHourHash(fields)
	statDate := HourKeyToStatDate(hourKey)
	if statDate == "" {
		return nil
	}

	synced, err := stats.SyncHourlyToDaily(ctx, hourKey, statDate, entries)
	if err != nil {
		return err
	}
	if synced || len(entries) == 0 {
		s.settleQuotaAfterSync(ctx, entries)
		_ = rdb.Del(ctx, hKey)
		if synced {
			logx.Infof("[openplatform] stat synced hour=%s date=%s entries=%d", hourKey, statDate, len(entries))
		}
	}
	return nil
}

// settleQuotaAfterSync 兜底将本小时涉及 app 的 Redis 配额刷回 MySQL（一次 UPDATE 含余额+调用）。
func (s *StatSync) settleQuotaAfterSync(ctx context.Context, entries []store.HourlyStatEntry) {
	if s.quotaStore == nil || !s.quotaStore.Enabled() {
		return
	}
	appIDs := make(map[string]struct{})
	for _, e := range entries {
		appIDs[e.AppID] = struct{}{}
	}
	for appID := range appIDs {
		if err := s.quotaStore.FlushAppToDB(ctx, appID); err != nil {
			logx.Infof("[openplatform] quota sync flush app=%s err=%v", appID, err)
		}
	}
}

// Flush 进程退出前刷回配额余额/调用次数（可与 ctx 取消后的自动 flush 叠加，幂等）。
func (s *StatSync) Flush() {
	if s == nil || !s.Enabled() {
		return
	}
	s.flushAllQuota(context.Background())
}

// flushAllQuota 低频扫描 Redis 余额 key，批量刷回 MySQL（集群锁，单节点执行）。
func (s *StatSync) flushAllQuota(ctx context.Context) {
	if s.quotaStore == nil || !s.quotaStore.Enabled() || s.store == nil || s.store.rdb == nil {
		return
	}
	rdb := s.store.rdb
	token := newLockToken()
	acquired, err := rdb.SetNX(ctx, quotaFlushLockKey, token, quotaFlushLockTTL)
	if err != nil || !acquired {
		return
	}
	defer func() { _ = rdb.Unlock(ctx, quotaFlushLockKey, token) }()

	appIDs, err := s.quotaStore.ListBalanceAppIDs(ctx, quotaFlushScanCount)
	if err != nil {
		logx.Infof("[openplatform] quota flush scan failed: %v", err)
		return
	}
	var okCount, errCount int
	for _, appID := range appIDs {
		if err := s.quotaStore.FlushAppToDB(ctx, appID); err != nil {
			errCount++
			logx.Infof("[openplatform] quota flush app=%s err=%v", appID, err)
			continue
		}
		okCount++
	}
	if okCount > 0 || errCount > 0 {
		logx.Infof("[openplatform] quota flush done ok=%d err=%d", okCount, errCount)
	}
}
