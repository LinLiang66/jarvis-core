package openplatform

import (
	"context"
	"errors"
	"sync"
	"time"

	goredis "github.com/redis/go-redis/v9"

	infraredis "jarvis-core/backend/internal/infra/redis"
	"jarvis-core/backend/internal/model"
	"jarvis-core/backend/internal/store"
)

var errAppMetaNotFound = errors.New("app not found or disabled")

const (
	appMetaRedisPrefix = "open:app:meta:"
	// 本地短 TTL：单节点热点几乎不打库；密钥/状态变更后最多延迟该时间生效（跨节点）。
	appMetaLocalTTL = 30 * time.Second
	// Redis 共享缓存：集群各实例共享，失效时 Del 即可。
	appMetaRedisTTL = 5 * time.Minute
	// 未找到/已禁用的负面缓存，防止无效 appid 刷库。
	appMetaNegTTL = 5 * time.Second
)

// cachedOpenApp Redis 专用结构：model.OpenApp 中 SignSecret 为 json:"-"，不能直接 Marshal。
type cachedOpenApp struct {
	AppID        string `json:"app_id"`
	AppName      string `json:"app_name"`
	SignSecret   string `json:"sign_secret"`
	RSAPublicKey string `json:"rsa_public_key"`
	Status       string `json:"status"`
	TotalQuota   int    `json:"total_quota"`
	TotalCalls   int64  `json:"total_calls"`
	Remark       string `json:"remark,omitempty"`
}

type appCacheEntry struct {
	app       *model.OpenApp // nil 表示负面缓存
	expiresAt time.Time
}

// AppCache 开放平台应用元数据缓存（鉴权热点路径）。
// 查找顺序：本地 TTL -> Redis -> MySQL（singleflight 合并并发打库）。
type AppCache struct {
	apps *store.OpenAppRepository
	rdb  *infraredis.Client

	local sync.Map // appID -> *appCacheEntry
	sf    appLoadGroup
}

func NewAppCache(apps *store.OpenAppRepository, rdb *infraredis.Client) *AppCache {
	return &AppCache{apps: apps, rdb: rdb}
}

func (c *AppCache) redisOK() bool {
	return c != nil && c.rdb != nil && infraredis.Available()
}

func appMetaRedisKey(appID string) string {
	return appMetaRedisPrefix + appID
}

func toCachedOpenApp(app *model.OpenApp) cachedOpenApp {
	return cachedOpenApp{
		AppID:        app.AppID,
		AppName:      app.AppName,
		SignSecret:   app.SignSecret,
		RSAPublicKey: app.RSAPublicKey,
		Status:       app.Status,
		TotalQuota:   app.TotalQuota,
		TotalCalls:   app.TotalCalls,
		Remark:       app.Remark,
	}
}

func fromCachedOpenApp(c cachedOpenApp) *model.OpenApp {
	return &model.OpenApp{
		AppID:        c.AppID,
		AppName:      c.AppName,
		SignSecret:   c.SignSecret,
		RSAPublicKey: c.RSAPublicKey,
		Status:       c.Status,
		TotalQuota:   c.TotalQuota,
		TotalCalls:   c.TotalCalls,
		Remark:       c.Remark,
	}
}

// Get 返回 status=0 的应用；未找到或禁用返回错误。
func (c *AppCache) Get(ctx context.Context, appID string) (*model.OpenApp, error) {
	if c == nil || appID == "" {
		return nil, errAppMetaNotFound
	}
	if v, ok := c.local.Load(appID); ok {
		e := v.(*appCacheEntry)
		if time.Now().Before(e.expiresAt) {
			if e.app == nil {
				return nil, errAppMetaNotFound
			}
			return cloneOpenApp(e.app), nil
		}
		c.local.Delete(appID)
	}

	if c.redisOK() {
		var cached cachedOpenApp
		err := c.rdb.GetJSON(ctx, appMetaRedisKey(appID), &cached)
		if err == nil && cached.AppID != "" && cached.Status == "0" && cached.SignSecret != "" {
			app := fromCachedOpenApp(cached)
			c.storeLocal(appID, app, appMetaLocalTTL)
			return cloneOpenApp(app), nil
		}
		if err == nil {
			// 命中禁用/残缺缓存：删掉后打库，避免脏数据长期占位。
			_ = c.rdb.Del(ctx, appMetaRedisKey(appID))
		} else if err != goredis.Nil {
			// Redis 异常时降级打库，不阻断鉴权
		}
	}

	return c.sf.Do(appID, func() (*model.OpenApp, error) {
		if v, ok := c.local.Load(appID); ok {
			e := v.(*appCacheEntry)
			if time.Now().Before(e.expiresAt) {
				if e.app == nil {
					return nil, errAppMetaNotFound
				}
				return cloneOpenApp(e.app), nil
			}
		}
		app, err := c.apps.GetByAppID(ctx, appID)
		if err != nil {
			c.storeLocal(appID, nil, appMetaNegTTL)
			return nil, err
		}
		c.storeLocal(appID, app, appMetaLocalTTL)
		if c.redisOK() {
			_ = c.rdb.SetJSON(ctx, appMetaRedisKey(appID), toCachedOpenApp(app), appMetaRedisTTL)
		}
		return cloneOpenApp(app), nil
	})
}

// Invalidate 管理端变更密钥/状态/删除后主动失效。
func (c *AppCache) Invalidate(ctx context.Context, appIDs ...string) {
	if c == nil {
		return
	}
	keys := make([]string, 0, len(appIDs))
	for _, id := range appIDs {
		if id == "" {
			continue
		}
		c.local.Delete(id)
		if c.redisOK() {
			keys = append(keys, appMetaRedisKey(id))
		}
	}
	if len(keys) > 0 {
		_ = c.rdb.Del(ctx, keys...)
	}
}

func (c *AppCache) storeLocal(appID string, app *model.OpenApp, ttl time.Duration) {
	var copy *model.OpenApp
	if app != nil {
		copy = cloneOpenApp(app)
	}
	c.local.Store(appID, &appCacheEntry{
		app:       copy,
		expiresAt: time.Now().Add(ttl),
	})
}

func cloneOpenApp(src *model.OpenApp) *model.OpenApp {
	if src == nil {
		return nil
	}
	cp := *src
	return &cp
}

// 简易 singleflight，避免冷启动/缓存失效时并发打穿 MySQL。
type appLoadGroup struct {
	mu sync.Mutex
	m  map[string]*appLoadCall
}

type appLoadCall struct {
	wg  sync.WaitGroup
	val *model.OpenApp
	err error
}

func (g *appLoadGroup) Do(key string, fn func() (*model.OpenApp, error)) (*model.OpenApp, error) {
	g.mu.Lock()
	if g.m == nil {
		g.m = make(map[string]*appLoadCall)
	}
	if c, ok := g.m[key]; ok {
		g.mu.Unlock()
		c.wg.Wait()
		if c.val == nil {
			return nil, c.err
		}
		return cloneOpenApp(c.val), c.err
	}
	c := &appLoadCall{}
	c.wg.Add(1)
	g.m[key] = c
	g.mu.Unlock()

	c.val, c.err = fn()
	c.wg.Done()

	g.mu.Lock()
	delete(g.m, key)
	g.mu.Unlock()

	if c.val == nil {
		return nil, c.err
	}
	return cloneOpenApp(c.val), c.err
}
