// Package pbtest shares one migrated PocketBase data directory per test
// binary. Tests copy it into their own temp directory, so each case keeps an
// isolated database and storage while the schema is built only once.
//
// It is used by Go test files only. Packages that call Cleanup from TestMain
// remove the template when the binary exits; without it the OS temp directory
// is cleaned by the runner.
package pbtest

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	_ "ganigeorgiev.com/pocketbase/pocketbase/migrations"
	_ "github.com/compdani/lineledger/migrations"
)

var template struct {
	once sync.Once
	dir  string
	err  error
}

// Dir returns a fresh copy of the migrated template in t.TempDir().
func Dir(t testing.TB) string {
	t.Helper()
	template.once.Do(func() {
		dir, err := os.MkdirTemp("", "lineledger-template-")
		if err != nil {
			template.err = err
			return
		}
		app := core.NewBaseApp(core.BaseAppConfig{DataDir: dir})
		if err := app.Bootstrap(); err != nil {
			template.err = fmt.Errorf("bootstrap template: %w", err)
			return
		}
		app.Settings().Logs.MaxDays = 0
		if err := app.RunAppMigrations(); err != nil {
			_ = app.ClearBootstrap()
			template.err = fmt.Errorf("migrate template: %w", err)
			return
		}
		if err := app.ClearBootstrap(); err != nil {
			template.err = fmt.Errorf("close template: %w", err)
			return
		}
		template.dir = dir
	})
	if template.err != nil {
		t.Fatalf("prepare migrated template: %v", template.err)
	}
	dst := t.TempDir()
	if err := copyDir(template.dir, dst); err != nil {
		t.Fatalf("copy migrated template: %v", err)
	}
	return dst
}

// Cleanup removes the template directory. Call it from TestMain after m.Run.
func Cleanup() {
	if template.dir == "" {
		return
	}
	_ = os.RemoveAll(template.dir)
	template.dir = ""
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		target := filepath.Join(dst, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			_ = out.Close()
			return err
		}
		return out.Close()
	})
}
