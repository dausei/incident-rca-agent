package faults

import (
	"context"
	"runtime/debug"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func (m *Manager) launch(ctx context.Context, f *fault) {
	switch p := f.params.(type) {
	case PoolParams:
		go m.holdConns(ctx, p.HeldConns)
	case CPUParams:
		for range p.Cores {
			go burnCPU(ctx)
		}
	case LeakParams:
		go leakMemory(ctx, p)
	}
}

func (m *Manager) holdConns(ctx context.Context, n int) {
	held := make([]*pgxpool.Conn, 0, n)
	defer func() {
		for _, c := range held {
			c.Release()
		}
	}()
	for len(held) < n {
		c, err := m.pool.Acquire(ctx)
		if err != nil {
			if sleep(ctx, 100*time.Millisecond) != nil {
				return
			}
			continue
		}
		held = append(held, c)
	}
	<-ctx.Done()
}

var sink atomic.Uint64

func burnCPU(ctx context.Context) {
	x := uint64(1)
	for ctx.Err() == nil {
		for range 1_000_000 {
			x = x*6364136223846793005 + 1442695040888963407
		}
	}
	sink.Store(x)
}

// Growth stops at max_mb so the container stays under its memory limit and the fault never turns into a crash.
func leakMemory(ctx context.Context, p LeakParams) {
	var held [][]byte
	chunk := p.RateMBPerS << 20
	limit := p.MaxMB << 20
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			held = nil
			debug.FreeOSMemory()
			return
		case <-tick.C:
			if (len(held)+1)*chunk > limit {
				continue
			}
			b := make([]byte, chunk)
			for i := 0; i < len(b); i += 4096 {
				b[i] = 1
			}
			held = append(held, b)
		}
	}
}
