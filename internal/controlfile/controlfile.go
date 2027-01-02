// Copyright (c) 2026 Rich Haase
// Licensed under the MIT License. See LICENSE file in the project root for license information.

// Package controlfile provides rooted, type-checked access to repository
// control files.
package controlfile

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	// MaxConfigBytes bounds plonk.yaml reads while leaving ample room for
	// ordinary configuration.
	MaxConfigBytes int64 = 1 << 20
	// MaxLockBytes bounds plonk.lock reads while accommodating large package
	// inventories.
	MaxLockBytes int64 = 16 << 20
)

// Exists reports whether name is a regular file directly inside dir. Symlinks
// and other file types are rejected rather than followed.
func Exists(dir, name string) (bool, error) {
	root, err := openRoot(dir, name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer root.Close()

	info, err := root.Lstat(name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("inspect control file %s: %w", name, err)
	}
	if err := requireRegular(name, info); err != nil {
		return false, err
	}
	return true, nil
}

// ReadFile reads a regular control file directly inside dir without following
// a final symlink. Reads are limited to maxBytes even if the file changes.
func ReadFile(dir, name string, maxBytes int64) ([]byte, error) {
	if maxBytes < 0 {
		return nil, fmt.Errorf("invalid maximum size %d", maxBytes)
	}

	root, err := openRoot(dir, name)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	entryInfo, err := root.Lstat(name)
	if err != nil {
		return nil, fmt.Errorf("inspect control file %s: %w", name, err)
	}
	if err := requireRegular(name, entryInfo); err != nil {
		return nil, err
	}
	if entryInfo.Size() > maxBytes {
		return nil, sizeError(name, maxBytes)
	}

	file, err := root.Open(name)
	if err != nil {
		return nil, fmt.Errorf("open control file %s: %w", name, err)
	}
	defer file.Close()

	openedInfo, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("inspect opened control file %s: %w", name, err)
	}
	if err := requireRegular(name, openedInfo); err != nil {
		return nil, err
	}
	if !os.SameFile(entryInfo, openedInfo) {
		return nil, fmt.Errorf("control file %s changed while opening", name)
	}

	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read control file %s: %w", name, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, sizeError(name, maxBytes)
	}
	return data, nil
}

// WriteFile atomically replaces a regular control file directly inside dir.
// An existing symlink or non-regular destination is rejected.
func WriteFile(dir, name string, data []byte, perm os.FileMode) error {
	root, err := openRoot(dir, name)
	if err != nil {
		return err
	}
	defer root.Close()

	perm = perm.Perm()
	if info, err := root.Lstat(name); err == nil {
		if err := requireRegular(name, info); err != nil {
			return err
		}
		perm = info.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect control file %s: %w", name, err)
	}

	tempName, err := randomTempName(name)
	if err != nil {
		return fmt.Errorf("name temporary control file: %w", err)
	}
	temp, err := root.OpenFile(tempName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("create temporary control file: %w", err)
	}
	removeTemp := true
	defer func() {
		_ = temp.Close()
		if removeTemp {
			_ = root.Remove(tempName)
		}
	}()

	info, err := temp.Stat()
	if err != nil {
		return fmt.Errorf("inspect temporary control file: %w", err)
	}
	if err := requireRegular(tempName, info); err != nil {
		return err
	}
	if _, err := temp.Write(data); err != nil {
		return fmt.Errorf("write temporary control file: %w", err)
	}
	if err := temp.Chmod(perm); err != nil {
		return fmt.Errorf("set temporary control file permissions: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close temporary control file: %w", err)
	}
	if err := root.Rename(tempName, name); err != nil {
		return fmt.Errorf("replace control file %s: %w", name, err)
	}
	removeTemp = false
	return nil
}

// OpenLock opens or creates a regular advisory lock file directly inside dir.
// Existing symlinks and non-regular files are rejected.
func OpenLock(dir, name string, perm os.FileMode) (*os.File, error) {
	root, err := openRoot(dir, name)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	entryInfo, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		file, createErr := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, perm)
		if errors.Is(createErr, os.ErrExist) {
			// Another process created the lock first. Inspect that entry before
			// opening it just as we would for an existing lock.
			entryInfo, err = root.Lstat(name)
		} else if createErr != nil {
			return nil, fmt.Errorf("create control file %s: %w", name, createErr)
		} else {
			if err := verifyOpenedRegular(name, file, nil); err != nil {
				_ = file.Close()
				return nil, err
			}
			return file, nil
		}
	}
	if err != nil {
		return nil, fmt.Errorf("inspect control file %s: %w", name, err)
	}
	if err := requireRegular(name, entryInfo); err != nil {
		return nil, err
	}

	file, err := root.OpenFile(name, os.O_RDWR, perm)
	if err != nil {
		return nil, fmt.Errorf("open control file %s: %w", name, err)
	}
	if err := verifyOpenedRegular(name, file, entryInfo); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

func openRoot(dir, name string) (*os.Root, error) {
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name {
		return nil, fmt.Errorf("invalid control file name %q", name)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open control file root: %w", err)
	}
	return root, nil
}

func requireRegular(name string, info os.FileInfo) error {
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("control file %s must not be a symlink", name)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("control file %s must be a regular file", name)
	}
	return nil
}

func verifyOpenedRegular(name string, file *os.File, entryInfo os.FileInfo) error {
	openedInfo, err := file.Stat()
	if err != nil {
		return fmt.Errorf("inspect opened control file %s: %w", name, err)
	}
	if err := requireRegular(name, openedInfo); err != nil {
		return err
	}
	if entryInfo != nil && !os.SameFile(entryInfo, openedInfo) {
		return fmt.Errorf("control file %s changed while opening", name)
	}
	return nil
}

func randomTempName(name string) (string, error) {
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	return "." + name + "-" + hex.EncodeToString(random[:]) + ".tmp", nil
}

func sizeError(name string, maxBytes int64) error {
	return fmt.Errorf("control file %s exceeds maximum size of %d bytes", name, maxBytes)
}
