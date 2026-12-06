package scheduler

import (
	"context"
	"sync"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/cron"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/hook"
)

// BindClock replaces only PocketBase's ticker (F-09). The PocketBase Cron
// registry remains the source of expressions, including built-in maintenance
// jobs and schedules added or removed by plugins at runtime.
func BindClock(app core.App) {
	app.OnServe().Unbind("__pbCronStart__")
	var mu sync.Mutex
	var stop func()
	stopClock := func() {
		mu.Lock()
		defer mu.Unlock()
		if stop != nil {
			stop()
			stop = nil
		}
	}

	app.OnServe().Bind(&hook.Handler[*core.ServeEvent]{
		Id: "llCronStart", Priority: 999,
		Func: func(e *core.ServeEvent) error {
			mu.Lock()
			if stop == nil {
				ctx, cancel := context.WithCancel(context.Background())
				done := make(chan struct{})
				serveApp := e.App
				go func() {
					defer close(done)
					runClock(ctx, serveApp)
				}()
				stop = func() {
					cancel()
					<-done
				}
			}
			mu.Unlock()
			if err := e.Next(); err != nil {
				stopClock()
				return err
			}
			return nil
		},
	})
	app.OnBootstrapClear().BindFunc(func(e *core.BootstrapEvent) error {
		stopClock()
		return e.Next()
	})
}

func runClock(ctx context.Context, app core.App) {
	clock := newClock(app)
	defer clock.work.Wait()
	next := time.Now().UTC().Truncate(time.Minute).Add(time.Minute)
	timer := time.NewTimer(time.Until(next))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if ctx.Err() != nil {
				return
			}
			clock.dispatch(next)
			next = time.Now().UTC().Truncate(time.Minute).Add(time.Minute)
			timer.Reset(time.Until(next))
		}
	}
}

type cronClock struct {
	app     core.App
	running sync.Map
	work    sync.WaitGroup
}

func newClock(app core.App) *cronClock {
	return &cronClock{app: app}
}

func (c *cronClock) dispatch(at time.Time) {
	moment := cron.NewMoment(at.UTC())
	for _, job := range c.app.Cron().Jobs() {
		schedule, err := cron.NewSchedule(job.Expression())
		if err != nil || !schedule.IsDue(moment) {
			continue
		}
		if _, busy := c.running.LoadOrStore(job.Id(), struct{}{}); busy {
			continue
		}
		c.work.Go(func() {
			defer c.running.Delete(job.Id())
			defer func() {
				if recover() != nil {
					c.app.Logger().Error("scheduled callback panicked", "job", job.Id())
				}
			}()
			job.Run()
		})
	}
}
