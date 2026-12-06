package scheduler

import (
	"testing"
	"testing/synctest"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

func TestManagedClockDrainsCallbacksOnBootstrapClear(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		app := core.NewBaseApp(core.BaseAppConfig{DataDir: t.TempDir()})
		BindClock(app)
		started := make(chan struct{}, 2)
		release := make(chan struct{})
		app.Cron().MustAdd("example", "* * * * *", func() {
			started <- struct{}{}
			<-release
		})
		if err := app.OnServe().Trigger(&core.ServeEvent{App: app}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		select {
		case <-started:
		default:
			t.Fatal("managed clock did not dispatch registered job")
		}
		if app.Cron().HasStarted() {
			t.Fatal("PocketBase ticker started")
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if len(started) != 0 {
			t.Fatal("overlapping job dispatched")
		}

		cleared := make(chan error, 1)
		go func() {
			cleared <- app.OnBootstrapClear().Trigger(&core.BootstrapEvent{App: app})
		}()
		synctest.Wait()
		select {
		case <-cleared:
			t.Fatal("clear returned while a cron job was running")
		default:
		}
		close(release)
		if err := <-cleared; err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if len(started) != 0 {
			t.Fatal("job dispatched after shutdown")
		}
	})
}
