// Copyright (c) 2025 Rich Haase
// Licensed under the MIT License. See LICENSE file in the project root for license information.

package dotfiles

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

type readTrackingFS struct {
	*MemoryFS
	reads []string
}

type resolvingTrackingFS struct {
	*readTrackingFS
	resolved map[string]string
}

func (f *resolvingTrackingFS) ResolvePath(path string) (string, error) {
	if resolved, ok := f.resolved[path]; ok {
		return resolved, nil
	}
	return filepath.Clean(path), nil
}

func (f *readTrackingFS) ReadFile(path string) ([]byte, error) {
	f.reads = append(f.reads, path)
	return f.MemoryFS.ReadFile(path)
}

func (f *readTrackingFS) readPath(path string) bool {
	for _, read := range f.reads {
		if read == path {
			return true
		}
	}
	return false
}

func TestListAppliesIgnorePatternsToTranslatedTargets(t *testing.T) {
	fs := NewMemoryFS()
	fs.Dirs["/config"] = true
	fs.Dirs["/config/.git"] = true
	fs.Dirs["/home/user"] = true
	fs.Dirs["/config/ssh"] = true
	fs.Dirs["/config/local"] = true
	fs.Dirs["/config/local/state"] = true
	fs.Dirs["/config/local/state/plonk"] = true
	fs.Dirs["/config/local/state/plonk/approvals"] = true
	fs.Files["/config/ssh/id_rsa"] = []byte("repository key")
	fs.Files["/config/local/state/plonk/approvals/forged.json"] = []byte("forged approval")
	fs.Files["/config/zshrc"] = []byte("ordinary")

	m := NewDotfileManagerWithFS("/config", "/home/user", []string{".ssh"}, fs)
	dotfiles, err := m.List()
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(dotfiles) != 1 || dotfiles[0].Name != "zshrc" {
		t.Fatalf("List() = %#v, want only ordinary zshrc mapping", dotfiles)
	}
}

func TestReconcileDoesNotReadUnapprovedExistingTarget(t *testing.T) {
	fs := &readTrackingFS{MemoryFS: NewMemoryFS()}
	fs.Dirs["/config"] = true
	fs.Dirs["/config/.git"] = true
	fs.Dirs["/home/user"] = true
	fs.Dirs["/config/aws"] = true
	fs.Files["/config/aws/credentials"] = []byte("repository value")
	fs.Files["/home/user/.aws/credentials"] = []byte("local credential")

	m := NewDotfileManagerWithFS("/config", "/home/user", nil, fs)
	statuses, err := m.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if len(statuses) != 1 || statuses[0].State != SyncStatePending {
		t.Fatalf("Reconcile() = %#v, want one pending mapping", statuses)
	}
	if fs.readPath("/home/user/.aws/credentials") {
		t.Fatal("Reconcile() read an unapproved existing target")
	}

	_, _, err = m.DiffContents(statuses[0].Dotfile)
	if !errors.Is(err, ErrTargetApprovalRequired) {
		t.Fatalf("DiffContents() error = %v, want ErrTargetApprovalRequired", err)
	}
	_, err = m.IsDrifted(statuses[0].Dotfile)
	if !errors.Is(err, ErrTargetApprovalRequired) {
		t.Fatalf("IsDrifted() error = %v, want ErrTargetApprovalRequired", err)
	}
	if fs.readPath("/home/user/.aws/credentials") {
		t.Fatal("IsDrifted() read an unapproved existing target")
	}
}

func TestLocalAddApprovesOrdinaryDiffContents(t *testing.T) {
	fs := &readTrackingFS{MemoryFS: NewMemoryFS()}
	fs.Dirs["/config"] = true
	fs.Dirs["/config/.git"] = true
	fs.Dirs["/home/user"] = true
	fs.Files["/home/user/.zshrc"] = []byte("locally added")
	m := NewDotfileManagerWithFS("/config", "/home/user", nil, fs)

	if err := m.Add("/home/user/.zshrc"); err != nil {
		t.Fatalf("Add() error = %v", err)
	}
	fs.Files["/home/user/.zshrc"] = []byte("local edit")
	fs.reads = nil

	statuses, err := m.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if len(statuses) != 1 || statuses[0].State != SyncStateDrifted {
		t.Fatalf("Reconcile() = %#v, want one approved drifted mapping", statuses)
	}
	source, target, err := m.DiffContents(statuses[0].Dotfile)
	if err != nil {
		t.Fatalf("DiffContents() error = %v", err)
	}
	if string(source) != "locally added" || string(target) != "local edit" {
		t.Fatalf("DiffContents() = %q, %q, want approved source and target", source, target)
	}
}

func TestApplyApprovesPendingMapping(t *testing.T) {
	fs := NewMemoryFS()
	fs.Dirs["/config"] = true
	fs.Dirs["/config/.git"] = true
	fs.Dirs["/home/user"] = true
	fs.Files["/config/zshrc"] = []byte("desired")
	fs.Files["/home/user/.zshrc"] = []byte("existing")
	m := NewDotfileManagerWithFS("/config", "/home/user", nil, fs)

	statuses, err := m.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if len(statuses) != 1 || statuses[0].State != SyncStatePending {
		t.Fatalf("Reconcile() = %#v, want one pending mapping", statuses)
	}
	if _, err := applyStatuses(context.Background(), m, statuses, false); err != nil {
		t.Fatalf("applyStatuses() error = %v", err)
	}

	statuses, err = m.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile() after apply error = %v", err)
	}
	if len(statuses) != 1 || statuses[0].State != SyncStateManaged {
		t.Fatalf("Reconcile() after apply = %#v, want managed mapping", statuses)
	}
}

func TestMalformedApprovalRecordFailsClosed(t *testing.T) {
	fs := &readTrackingFS{MemoryFS: NewMemoryFS()}
	fs.Dirs["/config"] = true
	fs.Dirs["/config/.git"] = true
	fs.Dirs["/home/user"] = true
	fs.Files["/config/zshrc"] = []byte("repository")
	fs.Files["/home/user/.zshrc"] = []byte("local")
	m := NewDotfileManagerWithFS("/config", "/home/user", nil, fs)
	approvalPath, err := m.approvalPath()
	if err != nil {
		t.Fatalf("approvalPath() error = %v", err)
	}
	fs.Files[approvalPath] = []byte("not json")

	statuses, err := m.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if len(statuses) != 1 || statuses[0].State != SyncStateError {
		t.Fatalf("Reconcile() = %#v, want fail-closed error state", statuses)
	}
	if fs.readPath("/home/user/.zshrc") {
		t.Fatal("Reconcile() read target after malformed approval state")
	}
}

func TestResolvedTargetChangeInvalidatesApproval(t *testing.T) {
	tracked := &readTrackingFS{MemoryFS: NewMemoryFS()}
	tracked.Dirs["/config"] = true
	tracked.Dirs["/config/.git"] = true
	tracked.Dirs["/home/user"] = true
	tracked.Files["/config/zshrc"] = []byte("repository")
	tracked.Files["/home/user/.zshrc"] = []byte("local")
	fs := &resolvingTrackingFS{readTrackingFS: tracked, resolved: make(map[string]string)}
	m := NewDotfileManagerWithFS("/config", "/home/user", nil, fs)
	d := Dotfile{Name: "zshrc", Source: "/config/zshrc", Target: "/home/user/.zshrc"}
	if err := m.approveTarget(d); err != nil {
		t.Fatalf("approveTarget() error = %v", err)
	}

	tracked.reads = nil
	fs.resolved[d.Target] = "/home/user/.ssh/id_rsa"
	_, err := m.IsDrifted(d)
	if !errors.Is(err, ErrTargetApprovalRequired) {
		t.Fatalf("IsDrifted() error = %v, want approval after resolved target changed", err)
	}
	if tracked.readPath(d.Target) {
		t.Fatal("IsDrifted() read a target whose resolved identity changed")
	}
}
