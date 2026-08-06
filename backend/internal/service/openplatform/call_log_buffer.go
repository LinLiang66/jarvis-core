package openplatform

import (
	"context"
	"sync"
	"time"

	"jarvis-core/backend/internal/model"
	"jarvis-core/backend/internal/pkg/logx"
	"jarvis-core/backend/internal/store"
)

const (
	callLogChanSize      = 4096
	callLogBatchSize     = 100
	callLogFlushInterval = 2 * time.Second
)

// CallLogBuffer 请求路径入队，定时/阈值批量 INSERT 调用明细，避免每请求写 MySQL。
type CallLogBuffer struct {
	stats     *store.OpenAPIStatRepository
	ch        chan *model.OpenAPICallLog
	batchSize int
	interval  time.Duration
	startOnce sync.Once
	wg        sync.WaitGroup
}

func NewCallLogBuffer(stats *store.OpenAPIStatRepository) *CallLogBuffer {
	return &CallLogBuffer{
		stats:     stats,
		ch:        make(chan *model.OpenAPICallLog, callLogChanSize),
		batchSize: callLogBatchSize,
		interval:  callLogFlushInterval,
	}
}

// Start 启动后台 flush；同一进程仅启动一次。
func (b *CallLogBuffer) Start(ctx context.Context) {
	if b == nil || b.stats == nil {
		return
	}
	b.startOnce.Do(func() {
		b.wg.Add(1)
		go b.run(ctx)
		logx.Infof("[openplatform] call log buffer started (interval=%s batch=%d)", b.interval, b.batchSize)
	})
}

// Enqueue 非阻塞入队；队列满时同步写库，尽量不丢。
func (b *CallLogBuffer) Enqueue(log *model.OpenAPICallLog) {
	if b == nil || log == nil {
		return
	}
	if b.stats == nil {
		return
	}
	select {
	case b.ch <- log:
	default:
		if err := b.stats.RecordCallLog(context.Background(), log); err != nil {
			logx.Infof("[openplatform] call log sync fallback failed: %v", err)
		}
	}
}

// Wait 等待后台 flush 协程退出（应在取消 Start 所用 ctx 之后调用）。
func (b *CallLogBuffer) Wait() {
	if b == nil {
		return
	}
	b.wg.Wait()
}

// Flush 尽量排空通道并批量入库（进程退出前可调用）。
func (b *CallLogBuffer) Flush() {
	if b == nil || b.stats == nil {
		return
	}
	buf := make([]*model.OpenAPICallLog, 0, b.batchSize)
	for {
		select {
		case item := <-b.ch:
			buf = append(buf, item)
			if len(buf) >= b.batchSize {
				b.writeBatch(buf)
				buf = buf[:0]
			}
		default:
			if len(buf) > 0 {
				b.writeBatch(buf)
			}
			return
		}
	}
}

func (b *CallLogBuffer) run(ctx context.Context) {
	defer b.wg.Done()
	ticker := time.NewTicker(b.interval)
	defer ticker.Stop()

	buf := make([]*model.OpenAPICallLog, 0, b.batchSize)
	flush := func() {
		if len(buf) == 0 {
			return
		}
		b.writeBatch(buf)
		buf = buf[:0]
	}

	for {
		select {
		case <-ctx.Done():
			// 排空剩余再退出
			for {
				select {
				case item := <-b.ch:
					buf = append(buf, item)
					if len(buf) >= b.batchSize {
						flush()
					}
				default:
					flush()
					return
				}
			}
		case item := <-b.ch:
			buf = append(buf, item)
			if len(buf) >= b.batchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}

func (b *CallLogBuffer) writeBatch(logs []*model.OpenAPICallLog) {
	if len(logs) == 0 {
		return
	}
	// 拷贝切片，避免调用方复用底层数组时并发写坏
	batch := make([]*model.OpenAPICallLog, len(logs))
	copy(batch, logs)
	ctx := context.Background()
	if err := b.stats.RecordCallLogsBatch(ctx, batch); err == nil {
		return
	} else {
		logx.Infof("[openplatform] call log batch insert failed n=%d err=%v, retry once", len(batch), err)
	}
	// 短暂抖动后重试一次；仍失败则逐条写入，尽量降低整批丢失。
	time.Sleep(100 * time.Millisecond)
	if err := b.stats.RecordCallLogsBatch(ctx, batch); err == nil {
		return
	} else {
		logx.Infof("[openplatform] call log batch retry failed n=%d err=%v, fallback per-row", len(batch), err)
	}
	var failN int
	for _, item := range batch {
		if item == nil {
			continue
		}
		if err := b.stats.RecordCallLog(ctx, item); err != nil {
			failN++
		}
	}
	if failN > 0 {
		logx.Infof("[openplatform] call log per-row fallback lost=%d/%d", failN, len(batch))
	}
}
