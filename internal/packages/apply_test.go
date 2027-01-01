// Copyright (c) 2025 Rich Haase
// Licensed under the MIT License. See LICENSE file in the project root for license information.

package packages

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/richhaase/plonk/internal/lock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubManager struct {
	installed    map[string]bool
	isInstalledE map[string]error
	installE     map[string]error
	checkedNow   []string
	installedNow []string
}

func (s *stubManager) IsInstalled(_ context.Context, name string) (bool, error) {
	s.checkedNow = append(s.checkedNow, name)
	if err := s.isInstalledE[name]; err != nil {
		return false, err
	}
	return s.installed[name], nil
}

func (s *stubManager) Install(_ context.Context, name string) error {
	if err := s.installE[name]; err != nil {
		return err
	}
	s.installedNow = append(s.installedNow, name)
	s.installed[name] = true
	return nil
}

func setCachedManager(name string, mgr Manager) {
	managerMu.Lock()
	defer managerMu.Unlock()
	managerCache[name] = mgr
}

func writeLockFile(t *testing.T, configDir string, mutate func(*lock.LockV3)) {
	t.Helper()
	svc := lock.NewLockV3Service(configDir)
	l := lock.NewLockV3()
	mutate(l)
	require.NoError(t, svc.Write(l))
}

func TestSimpleApply_DryRun(t *testing.T) {
	ResetManagerCache()
	t.Cleanup(ResetManagerCache)

	tmpDir := t.TempDir()
	writeLockFile(t, tmpDir, func(l *lock.LockV3) {
		l.AddPackage("brew", "ripgrep")
		l.AddPackage("brew", "fd")
	})

	mgr := &stubManager{installed: map[string]bool{"ripgrep": true, "fd": false}}
	setCachedManager("brew", mgr)

	result, err := SimpleApply(context.Background(), tmpDir, true)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"brew:ripgrep"}, result.Skipped)
	assert.ElementsMatch(t, []string{"brew:fd"}, result.WouldInstall)
	assert.Empty(t, result.Installed)
	assert.Empty(t, result.Failed)
	assert.Empty(t, mgr.installedNow)
}

func TestSimpleApply_InstallSuccess(t *testing.T) {
	ResetManagerCache()
	t.Cleanup(ResetManagerCache)

	tmpDir := t.TempDir()
	writeLockFile(t, tmpDir, func(l *lock.LockV3) {
		l.AddPackage("brew", "fd")
	})

	mgr := &stubManager{installed: map[string]bool{"fd": false}}
	setCachedManager("brew", mgr)

	result, err := SimpleApply(context.Background(), tmpDir, false)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"brew:fd"}, result.Installed)
	assert.ElementsMatch(t, []string{"fd"}, mgr.installedNow)
	assert.Empty(t, result.Failed)
}

func TestSimpleApply_RejectsInvalidLockPackageBeforeManagerCalls(t *testing.T) {
	ResetManagerCache()
	t.Cleanup(ResetManagerCache)

	const (
		hostile = "-toolexec=/bin/sh -c 'id;#@'"
		valid   = "example.com/tools/gopls@v1.2.3"
	)
	tmpDir := t.TempDir()
	writeLockFile(t, tmpDir, func(l *lock.LockV3) {
		l.AddPackage("go", hostile)
		l.AddPackage("go", valid)
	})

	mgr := &stubManager{installed: map[string]bool{valid: false}}
	setCachedManager("go", mgr)

	result, err := SimpleApply(context.Background(), tmpDir, false)
	require.Error(t, err)
	assert.Equal(t, []string{"go:" + hostile}, result.Failed)
	assert.Equal(t, []string{valid}, mgr.checkedNow)
	assert.Equal(t, []string{valid}, mgr.installedNow)
	require.Len(t, result.Errors, 1)
	assert.Contains(t, result.Errors[0].Error(), "must not start with '-'")
}

func TestSimpleApply_ShortCircuitsOnIsInstalledFailure(t *testing.T) {
	ResetManagerCache()
	t.Cleanup(ResetManagerCache)

	// Packages are sorted, so order is: bad-check, ok, other.
	// Once bad-check fails IsInstalled, ok and other are short-circuited.
	tmpDir := t.TempDir()
	writeLockFile(t, tmpDir, func(l *lock.LockV3) {
		l.AddPackage("brew", "ok")
		l.AddPackage("brew", "bad-check")
		l.AddPackage("brew", "other")
	})

	mgr := &stubManager{
		installed:    map[string]bool{"ok": false, "bad-check": false, "other": false},
		isInstalledE: map[string]error{"bad-check": errors.New("check failed")},
	}
	setCachedManager("brew", mgr)

	result, err := SimpleApply(context.Background(), tmpDir, false)
	require.Error(t, err)
	// bad-check fails first (sorted), then ok and other are short-circuited
	assert.Contains(t, err.Error(), "3 package(s) failed")
	assert.ElementsMatch(t, []string{"brew:bad-check", "brew:ok", "brew:other"}, result.Failed)
	require.Len(t, result.Errors, 3)
}

func TestSimpleApply_InstallFailureDoesNotShortCircuit(t *testing.T) {
	ResetManagerCache()
	t.Cleanup(ResetManagerCache)

	tmpDir := t.TempDir()
	writeLockFile(t, tmpDir, func(l *lock.LockV3) {
		l.AddPackage("brew", "bad-install")
		l.AddPackage("brew", "ok")
	})

	mgr := &stubManager{
		installed: map[string]bool{"bad-install": false, "ok": false},
		installE:  map[string]error{"bad-install": errors.New("install failed")},
	}
	setCachedManager("brew", mgr)

	result, err := SimpleApply(context.Background(), tmpDir, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "1 package(s) failed")
	assert.ElementsMatch(t, []string{"brew:bad-install"}, result.Failed)
	assert.ElementsMatch(t, []string{"brew:ok"}, result.Installed)
}

func TestSimpleApply_ShortCircuitsAfterFirstIsInstalledError(t *testing.T) {
	ResetManagerCache()
	t.Cleanup(ResetManagerCache)

	tmpDir := t.TempDir()
	writeLockFile(t, tmpDir, func(l *lock.LockV3) {
		l.AddPackage("brew", "aaa")
		l.AddPackage("brew", "bbb")
		l.AddPackage("brew", "ccc")
	})

	callCount := 0
	mgr := &stubManager{
		installed: map[string]bool{},
		isInstalledE: map[string]error{
			"aaa": errors.New("manager broken"),
		},
	}
	// Wrap to count calls
	wrapper := &countingManager{inner: mgr, calls: &callCount}
	setCachedManager("brew", wrapper)

	result, err := SimpleApply(context.Background(), tmpDir, false)
	require.Error(t, err)
	assert.Len(t, result.Failed, 3)
	// Only one actual IsInstalled call should be made; the rest short-circuit.
	assert.Equal(t, 1, callCount)
}

// countingManager wraps a Manager to count IsInstalled calls
type countingManager struct {
	inner Manager
	calls *int
}

func (c *countingManager) IsInstalled(ctx context.Context, name string) (bool, error) {
	*c.calls++
	return c.inner.IsInstalled(ctx, name)
}

func (c *countingManager) Install(ctx context.Context, name string) error {
	return c.inner.Install(ctx, name)
}

func TestSimpleApply_UnsupportedManagerFailsEachPackage(t *testing.T) {
	ResetManagerCache()
	t.Cleanup(ResetManagerCache)

	tmpDir := t.TempDir()
	writeLockFile(t, tmpDir, func(l *lock.LockV3) {
		l.AddPackage("npm", "typescript")
		l.AddPackage("npm", "eslint")
	})

	result, err := SimpleApply(context.Background(), tmpDir, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "2 package(s) failed")
	assert.ElementsMatch(t, []string{"npm:eslint", "npm:typescript"}, result.Failed)
	require.Len(t, result.Errors, 2)
	assert.Contains(t, result.Errors[0].Error()+result.Errors[1].Error(), "manager not available")
}

func TestSimpleApply_ProviderFailureContinuesOtherManagers(t *testing.T) {
	ResetManagerCache()
	t.Cleanup(ResetManagerCache)
	tmpDir := t.TempDir()
	writeLockFile(t, tmpDir, func(l *lock.LockV3) {
		l.AddPackage("brew", "pnpm")
		l.AddPackage("pnpm", "typescript")
		l.AddPackage("uv", "ruff")
	})
	setCachedManager("brew", &stubManager{
		installed: map[string]bool{},
		installE:  map[string]error{"pnpm": errors.New("provider install failed")},
	})
	setCachedManager("pnpm", &stubManager{
		isInstalledE: map[string]error{"typescript": errors.New("pnpm unavailable")},
	})
	setCachedManager("uv", &stubManager{installed: map[string]bool{}})

	result, err := SimpleApply(context.Background(), tmpDir, false)
	require.Error(t, err)
	assert.Equal(t, []string{"brew:pnpm", "pnpm:typescript"}, result.Failed)
	assert.Equal(t, []string{"uv:ruff"}, result.Installed)
	assert.Len(t, result.Errors, 2)
}

type contextManager struct {
	check   func(context.Context, string) (bool, error)
	install func(context.Context, string) error
}

func (m contextManager) IsInstalled(ctx context.Context, name string) (bool, error) {
	return m.check(ctx, name)
}

func (m contextManager) Install(ctx context.Context, name string) error {
	return m.install(ctx, name)
}

func TestSimpleApply_CancellationAcrossManagers(t *testing.T) {
	ResetManagerCache()
	t.Cleanup(ResetManagerCache)
	tmpDir := t.TempDir()
	writeLockFile(t, tmpDir, func(l *lock.LockV3) {
		l.AddPackage("brew", "pnpm")
		l.AddPackage("pnpm", "typescript")
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	checkDeadline := func(callCtx context.Context) {
		deadline, ok := callCtx.Deadline()
		require.True(t, ok, "each manager call must have a timeout")
		assert.WithinDuration(t, time.Now().Add(PerPackageTimeout), deadline, time.Second)
	}
	calls := []string{}
	setCachedManager("brew", contextManager{
		check: func(c context.Context, name string) (bool, error) {
			checkDeadline(c)
			calls = append(calls, "check brew:"+name)
			return false, c.Err()
		},
		install: func(c context.Context, name string) error {
			checkDeadline(c)
			calls = append(calls, "install brew:"+name)
			cancel()
			return c.Err()
		},
	})
	setCachedManager("pnpm", contextManager{
		check: func(c context.Context, name string) (bool, error) {
			checkDeadline(c)
			calls = append(calls, "check pnpm:"+name)
			return false, c.Err()
		},
		install: func(context.Context, string) error {
			t.Fatal("must not install after the canceled check")
			return nil
		},
	})

	result, err := SimpleApply(ctx, tmpDir, false)
	require.Error(t, err)
	assert.Equal(t, []string{"check brew:pnpm", "install brew:pnpm", "check pnpm:typescript"}, calls)
	assert.Equal(t, []string{"brew:pnpm", "pnpm:typescript"}, result.Failed)
	require.Len(t, result.Errors, 2)
	for _, resultErr := range result.Errors {
		assert.ErrorIs(t, resultErr, context.Canceled)
	}
}

func (s *stubManager) Uninstall(_ context.Context, _ string) error     { return nil }
func (c *countingManager) Uninstall(_ context.Context, _ string) error { return nil }
func (m contextManager) Uninstall(_ context.Context, _ string) error   { return nil }
