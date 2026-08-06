package openplatform

import (
	"context"
	"strconv"

	goredis "github.com/redis/go-redis/v9"

	infraredis "jarvis-core/backend/internal/infra/redis"
	"jarvis-core/backend/internal/model"
	"jarvis-core/backend/internal/store"
)

const (
	quotaBalPrefix   = "open:quota:bal:"
	quotaCallsPrefix = "open:quota:calls:"
)

// QuotaStore Redis 实时配额余额与累计调用；MySQL 由定时批量刷回，请求路径不打库。
type QuotaStore struct {
	rdb  *infraredis.Client
	apps *store.OpenAppRepository
	// 冷启动读库合并，避免 Redis 空窗时并发打穿 open_apps。
	initSF appLoadGroup
}

func NewQuotaStore(rdb *infraredis.Client, apps *store.OpenAppRepository) *QuotaStore {
	return &QuotaStore{rdb: rdb, apps: apps}
}

func (q *QuotaStore) Enabled() bool {
	return q.rdb != nil && infraredis.Available()
}

func (q *QuotaStore) balanceKey(appID string) string {
	return quotaBalPrefix + appID
}

func (q *QuotaStore) callsKey(appID string) string {
	return quotaCallsPrefix + appID
}

// SyncBalanceFromDB 将 MySQL 余额写入 Redis（创建/充值/编辑配额时强制覆盖）。
func (q *QuotaStore) SyncBalanceFromDB(ctx context.Context, appID string, balance int) error {
	if !q.Enabled() {
		return nil
	}
	return q.rdb.SetStr(ctx, q.balanceKey(appID), strconv.Itoa(balance), 0)
}

func (q *QuotaStore) loadAppForQuota(ctx context.Context, appID string) (*model.OpenApp, error) {
	// 必须读 MySQL 真值：鉴权 AppCache 中的 TotalQuota/TotalCalls 可能过期，不可用于冷启动灌 Redis。
	return q.initSF.Do(appID, func() (*model.OpenApp, error) {
		return q.apps.GetByAppID(ctx, appID)
	})
}

// ensureInit 冷启动：余额与调用次数均不存在时从 MySQL 加载；SETNX 避免并发覆盖已扣减值。
func (q *QuotaStore) ensureInit(ctx context.Context, appID string) error {
	if !q.Enabled() {
		return nil
	}
	balOK, err := q.rdb.Exists(ctx, q.balanceKey(appID))
	if err != nil {
		return err
	}
	callsOK, err := q.rdb.Exists(ctx, q.callsKey(appID))
	if err != nil {
		return err
	}
	if balOK && callsOK {
		return nil
	}
	app, err := q.loadAppForQuota(ctx, appID)
	if err != nil {
		return err
	}
	if !balOK {
		if _, err := q.rdb.SetNX(ctx, q.balanceKey(appID), strconv.Itoa(app.TotalQuota), 0); err != nil {
			return err
		}
	}
	if !callsOK {
		if _, err := q.rdb.SetNX(ctx, q.callsKey(appID), strconv.FormatInt(app.TotalCalls, 10), 0); err != nil {
			return err
		}
	}
	return nil
}

// TryDeduct 原子预扣 Redis 余额。
func (q *QuotaStore) TryDeduct(ctx context.Context, appID string) (bool, error) {
	if err := q.ensureInit(ctx, appID); err != nil {
		return false, err
	}
	const script = `
local v = tonumber(redis.call('GET', KEYS[1]) or '-1')
if v <= 0 then return 0 end
redis.call('DECR', KEYS[1])
return 1`
	n, err := q.rdb.EvalInt64(ctx, script, []string{q.balanceKey(appID)})
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// Refund 失败退还 Redis 余额。
func (q *QuotaStore) Refund(ctx context.Context, appID string) error {
	if !q.Enabled() {
		return nil
	}
	_, err := q.rdb.IncrBy(ctx, q.balanceKey(appID), 1)
	return err
}

// IncrCalls 成功调用：仅递增 Redis 累计次数，不写 MySQL。
func (q *QuotaStore) IncrCalls(ctx context.Context, appID string) error {
	if !q.Enabled() {
		return nil
	}
	if err := q.ensureInit(ctx, appID); err != nil {
		return err
	}
	_, err := q.rdb.IncrBy(ctx, q.callsKey(appID), 1)
	return err
}

// FlushAppToDB 将 Redis 余额与累计调用一次性刷回 MySQL（SET，非再次扣减）。
func (q *QuotaStore) FlushAppToDB(ctx context.Context, appID string) error {
	if !q.Enabled() || appID == "" {
		return nil
	}
	balStr, balErr := q.rdb.GetStr(ctx, q.balanceKey(appID))
	callsStr, callsErr := q.rdb.GetStr(ctx, q.callsKey(appID))

	hasBal := balErr == nil
	hasCalls := callsErr == nil
	if balErr != nil && balErr != goredis.Nil {
		return balErr
	}
	if callsErr != nil && callsErr != goredis.Nil {
		return callsErr
	}
	if !hasBal && !hasCalls {
		return nil
	}

	var balance *int
	var totalCalls *int64
	if hasBal {
		v, err := strconv.Atoi(balStr)
		if err != nil {
			return err
		}
		balance = &v
	}
	if hasCalls {
		v, err := strconv.ParseInt(callsStr, 10, 64)
		if err != nil {
			return err
		}
		totalCalls = &v
	}
	return q.apps.SetQuotaAndCalls(ctx, appID, balance, totalCalls)
}

// FlushBalanceToDB 兼容旧调用：等价于 FlushAppToDB。
func (q *QuotaStore) FlushBalanceToDB(ctx context.Context, appID string) error {
	return q.FlushAppToDB(ctx, appID)
}

// ListBalanceAppIDs 扫描 Redis 中已加载余额的 app，供定时刷库。
func (q *QuotaStore) ListBalanceAppIDs(ctx context.Context, count int64) ([]string, error) {
	if !q.Enabled() {
		return nil, nil
	}
	if count <= 0 {
		count = 200
	}
	keys, err := q.rdb.ScanKeys(ctx, quotaBalPrefix+"*", count)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		if len(key) <= len(quotaBalPrefix) {
			continue
		}
		out = append(out, key[len(quotaBalPrefix):])
	}
	return out, nil
}
