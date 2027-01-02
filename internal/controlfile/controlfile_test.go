// Copyright (c) 2026 Rich Haase
// Licensed under the MIT License. See LICENSE file in the project root for license information.

package controlfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRegularFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	want := []byte("ordinary control data")

	if err := WriteFile(dir, "plonk.yaml", want, 0600); err != nil {
		t.Fatal(err)
	}
	updated := []byte("updated control data")
	if err := WriteFile(dir, "plonk.yaml", updated, 0644); err != nil {
		t.Fatal(err)
	}
	got, err := ReadFile(dir, "plonk.yaml", int64(len(updated)))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(updated) {
		t.Fatalf("ReadFile() = %q, want %q", got, updated)
	}
	info, err := os.Stat(filepath.Join(dir, "plonk.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("WriteFile changed mode to %o", info.Mode().Perm())
	}
}

func TestReadFileRejectsSymlink(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "repo")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(parent, "outside")
	if err := os.WriteFile(target, []byte("external secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../outside", filepath.Join(dir, "plonk.yaml")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	if _, err := ReadFile(dir, "plonk.yaml", MaxConfigBytes); err == nil {
		t.Fatal("ReadFile followed a control-file symlink")
	}
}

func TestReadFileRejectsNonRegularAndOversizedFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "directory"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFile(dir, "directory", 8); err == nil {
		t.Fatal("ReadFile accepted a directory")
	}

	if err := os.WriteFile(filepath.Join(dir, "large"), []byte("123456789"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFile(dir, "large", 8); err == nil {
		t.Fatal("ReadFile accepted data over the configured limit")
	}
}

func TestWriteFileRejectsSymlinkWithoutChangingTarget(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "repo")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(parent, "outside")
	if err := os.WriteFile(target, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../outside", filepath.Join(dir, "plonk.yaml")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	if err := WriteFile(dir, "plonk.yaml", []byte("replace"), 0600); err == nil {
		t.Fatal("WriteFile followed a control-file symlink")
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "keep" {
		t.Fatalf("external target changed to %q", got)
	}
}

func TestOpenLockRejectsDanglingSymlink(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "repo")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(parent, "created-outside")
	if err := os.Symlink("../created-outside", filepath.Join(dir, ".plonk.mutlock")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	if _, err := OpenLock(dir, ".plonk.mutlock", 0600); err == nil {
		t.Fatal("OpenLock followed a dangling control-file symlink")
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("dangling symlink referent was created: %v", err)
	}
}
