package jobs

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/hook"
)

const leaseDuration = 2 * time.Minute

type Handler struct {
	Queue Queue
	Kind  string
	// Serial runs at most one intent of this kind per company at a time.
	Serial bool
	Run    func(context.Context, *Lease) error
}

const boundKey = "llDurableWorkerBound"

// Bind starts a fixed-size worker pool after serve initialization and joins it
// before PocketBase closes the database. Handlers must honor cancellation.
func Bind(app core.App, concurrency int, handlers ...Handler) error {
	if concurrency < 1 || concurrency > 16 || len(handlers) == 0 {
		return errors.New("durable worker requires 1–16 slots and at least one handler")
	}
	registered := make(map[[2]string]bool, len(handlers))
	for _, h := range handlers {
		key := [2]string{string(h.Queue), h.Kind}
		if (h.Queue != Job && h.Queue != Outbox) || h.Kind == "" || h.Run == nil || registered[key] {
			return errors.New("invalid or duplicate durable handler")
		}
		registered[key] = true
	}
	// A second pool would replace the first one's start hook, and everything the
	// first one runs would silently stop.
	if app.Store().Has(boundKey) {
		return errors.New("the durable worker is already bound; add handlers to the existing one")
	}
	app.Store().Set(boundKey, true)
	handlers = append([]Handler(nil), handlers...)

	var mu sync.Mutex
	var cancel context.CancelFunc
	var workers sync.WaitGroup
	var cursor atomic.Uint64
	app.OnServe().Bind(&hook.Handler[*core.ServeEvent]{
		Id: "llDurableWorker", Priority: 998,
		Func: func(e *core.ServeEvent) error {
			if err := e.Next(); err != nil {
				return err
			}
			mu.Lock()
			defer mu.Unlock()
			if cancel == nil {
				var ctx context.Context
				ctx, cancel = context.WithCancel(context.Background())
				for range concurrency {
					workers.Go(func() { workLoop(ctx, app, handlers, &cursor) })
				}
			}
			return nil
		},
	})
	app.OnBootstrapClear().BindFunc(func(e *core.BootstrapEvent) error {
		mu.Lock()
		if cancel != nil {
			cancel()
			workers.Wait()
			cancel = nil
		}
		mu.Unlock()
		return e.Next()
	})
	return nil
}

func workLoop(ctx context.Context, app core.App, handlers []Handler, cursor *atomic.Uint64) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		delay := time.Second
		first := cursor.Add(1) - 1
		for offset := range handlers {
			if ctx.Err() != nil {
				return
			}
			h := handlers[(first+uint64(offset))%uint64(len(handlers))]
			lease, err := claim(app, h.Queue, h.Kind, time.Now, leaseDuration, h.Serial)
			if err != nil {
				app.Logger().Error("durable claim failed", "queue", h.Queue, "kind", h.Kind)
				continue
			}
			if lease != nil {
				_ = runHandler(ctx, lease, h)
				delay = 0
				break
			}
		}
		timer.Reset(delay)
	}
}

// RunOne claims one due item of this kind and runs it, for a command that does
// the work itself instead of leaving it to the server. The claim is the same, so
// the server cannot run the item as well. It reports whether there was one and
// whether the handler succeeded.
func RunOne(ctx context.Context, app core.App, h Handler) (found bool, err error) {
	lease, err := claim(app, h.Queue, h.Kind, time.Now, leaseDuration, h.Serial)
	if err != nil || lease == nil {
		return false, err
	}
	return true, runHandler(ctx, lease, h)
}

func runHandler(parent context.Context, lease *Lease, h Handler) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	renewed := make(chan struct{})
	go func() {
		defer close(renewed)
		ticker := time.NewTicker(leaseDuration / 3)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := lease.renew(leaseDuration); err != nil {
					cancel()
					return
				}
			}
		}
	}()
	err := invoke(ctx, lease, h)
	cancel()
	<-renewed
	if finishErr := lease.finish(err); finishErr != nil {
		lease.app.Logger().Error("durable completion failed", "queue", h.Queue, "kind", h.Kind, "work_id", lease.id)
		return errors.Join(err, finishErr)
	}
	return err
}

func invoke(ctx context.Context, lease *Lease, h Handler) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("handler panicked")
		}
	}()
	return h.Run(ctx, lease)
}
