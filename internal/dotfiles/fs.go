// Copyright (c) 2025 Rich Haase
// Licensed under the MIT License. See LICENSE file in the project root for license information.

package dotfiles

import (
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// FileSystem abstracts file operations for testing
type FileSystem interface {
	ResolvePath(path string) (string, error)
	ReadFile(path string) ([]byte, error)
	ReadFileUnder(rootPath, path string, expectedRoot, expectedFile os.FileInfo) ([]byte, os.FileMode, error)
	WriteFile(path string, data []byte, perm os.FileMode) error
	Stat(path string) (os.FileInfo, error)
	ReadDir(path string) ([]os.DirEntry, error)
	MkdirAll(path string, perm os.FileMode) error
	Remove(path string) error
	RemoveAll(path string) error
	Rename(old, new string) error
	Chmod(path string, mode os.FileMode) error
	DeployFile(path string, data []byte, mode os.FileMode) error
	RemoveDeployedFile(path string, dryRun bool) error
}

// RootedOSFileSystem performs filesystem operations relative to either the
// configured home or config directory. os.Root prevents symlinks in an
// operation's path from escaping that directory, including when a path is
// replaced between validation and use.
//
// Paths passed to this filesystem must be lexically under one of its roots.
// When roots overlap, operations use the most-specific matching root so an
// ancestor root cannot weaken the boundary of its descendant.
type RootedOSFileSystem struct {
	configDir string
	homeDir   string
}

// NewRootedOSFileSystem returns a filesystem confined to configDir and homeDir.
func NewRootedOSFileSystem(configDir, homeDir string) RootedOSFileSystem {
	return RootedOSFileSystem{
		configDir: filepath.Clean(configDir),
		homeDir:   filepath.Clean(homeDir),
	}
}

// ResolvePath identifies aliases for policy checks. All content operations still
// use os.Root; resolving a path never grants access outside the managed roots.
func (f RootedOSFileSystem) ResolvePath(path string) (string, error) {
	if _, _, err := f.rootPath(path); err != nil {
		return "", err
	}
	var missing []string
	for current := filepath.Clean(path); ; current = filepath.Dir(current) {
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			for i := len(missing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, missing[i])
			}
			return resolved, nil
		}
		if !os.IsNotExist(err) || filepath.Dir(current) == current {
			return "", err
		}
		missing = append(missing, filepath.Base(current))
	}
}

func (f RootedOSFileSystem) ReadFile(path string) ([]byte, error) {
	root, relPath, err := f.open(path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.ReadFile(relPath)
}

// ReadFileUnder opens path through a root pinned to the selected source
// directory. The root identity check prevents a validated directory from being
// replaced before use, while os.Root prevents any descendant symlink from
// escaping that selected directory. The opened descriptor is checked and read
// directly so later path replacement cannot change the copied object.
func (f RootedOSFileSystem) ReadFileUnder(rootPath, path string, expectedRoot, expectedFile os.FileInfo) ([]byte, os.FileMode, error) {
	if _, _, err := f.rootPath(rootPath); err != nil {
		return nil, 0, err
	}
	relPath, err := filepath.Rel(rootPath, path)
	if err != nil || relEscapes(relPath) {
		return nil, 0, fmt.Errorf("path %s is outside selected source directory %s", path, rootPath)
	}

	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, 0, err
	}
	defer root.Close()
	rootInfo, err := root.Stat(".")
	if err != nil {
		return nil, 0, err
	}
	if expectedRoot != nil && !os.SameFile(expectedRoot, rootInfo) {
		return nil, 0, fmt.Errorf("selected source directory changed before read: %s", rootPath)
	}

	file, err := root.Open(relPath)
	if err != nil {
		return nil, 0, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, 0, err
	}
	if expectedFile != nil && !os.SameFile(expectedFile, info) {
		return nil, 0, fmt.Errorf("source file changed before read: %s", path)
	}
	if !info.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("cannot safely add non-regular file: %s", path)
	}
	if hasMultipleLinks(info) {
		return nil, 0, fmt.Errorf("cannot safely add hard-linked file: %s; use an independent copy", path)
	}
	content, err := io.ReadAll(file)
	if err != nil {
		return nil, 0, err
	}
	return content, info.Mode().Perm(), nil
}

func (f RootedOSFileSystem) WriteFile(path string, data []byte, perm os.FileMode) error {
	root, relPath, err := f.open(path)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.WriteFile(relPath, data, perm)
}

func (f RootedOSFileSystem) Stat(path string) (os.FileInfo, error) {
	root, relPath, err := f.open(path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.Stat(relPath)
}

func (f RootedOSFileSystem) ReadDir(path string) ([]os.DirEntry, error) {
	root, relPath, err := f.open(path)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	dir, err := root.Open(relPath)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return dir.ReadDir(-1)
}

func (f RootedOSFileSystem) MkdirAll(path string, perm os.FileMode) error {
	rootPath, relPath, err := f.rootPath(path)
	if err != nil {
		return err
	}

	// Adding the first dotfile creates $PLONK_DIR on demand. Creating the
	// configured root is safe: that root is an explicit user configuration;
	// every operation below it remains rooted afterwards.
	if rootPath == f.configDir {
		if err := os.MkdirAll(rootPath, perm); err != nil {
			return err
		}
	}

	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.MkdirAll(relPath, perm)
}

func (f RootedOSFileSystem) Remove(path string) error {
	root, relPath, err := f.open(path)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.Remove(relPath)
}

func (f RootedOSFileSystem) RemoveAll(path string) error {
	root, relPath, err := f.open(path)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.RemoveAll(relPath)
}

func (f RootedOSFileSystem) Rename(oldPath, newPath string) error {
	rootPath, oldRelPath, err := f.rootPath(oldPath)
	if err != nil {
		return err
	}
	newRootPath, newRelPath, err := f.rootPath(newPath)
	if err != nil {
		return err
	}
	if rootPath != newRootPath {
		return fmt.Errorf("cannot rename across managed roots")
	}

	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.Rename(oldRelPath, newRelPath)
}

func (f RootedOSFileSystem) Chmod(path string, mode os.FileMode) error {
	root, relPath, err := f.open(path)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.Chmod(relPath, mode)
}

// DeployFile atomically replaces path while retaining a descriptor for its
// verified, symlink-free parent. Applying the mode through the temporary file
// descriptor also avoids a post-rename path lookup.
func (f RootedOSFileSystem) DeployFile(path string, data []byte, mode os.FileMode) error {
	parent, name, err := f.openParent(path, true, 0755)
	if err != nil {
		return fmt.Errorf("failed to create directory: %w", err)
	}
	defer parent.Close()

	tmpName := fmt.Sprintf("%s.plonk.tmp.%s", name, randomSuffix())
	tmp, err := parent.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("failed to write temp file: %w", err)
	}
	closed := false
	cleanup := true
	defer func() {
		if !closed {
			_ = tmp.Close()
		}
		if cleanup {
			if cleanupErr := parent.Remove(tmpName); cleanupErr != nil && !os.IsNotExist(cleanupErr) {
				log.Printf("Warning: failed to clean up temp file %s: %v", filepath.Join(filepath.Dir(path), tmpName), cleanupErr)
			}
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("failed to write temp file: %w", err)
	}
	if err := tmp.Chmod(mode.Perm()); err != nil {
		return fmt.Errorf("failed to set permissions: %w", err)
	}
	if err := tmp.Close(); err != nil {
		closed = true
		return fmt.Errorf("failed to write temp file: %w", err)
	}
	closed = true

	if err := parent.Rename(tmpName, name); err != nil {
		return fmt.Errorf("failed to rename: %w", err)
	}
	cleanup = false
	return nil
}

// RemoveDeployedFile inspects and removes only the final path component from a
// retained, symlink-free parent. A final symlink is unlinked, not followed.
func (f RootedOSFileSystem) RemoveDeployedFile(path string, dryRun bool) error {
	parent, name, err := f.openParent(path, false, 0)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("cannot inspect deployed file: %w", err)
	}
	defer parent.Close()

	info, err := parent.Lstat(name)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("cannot inspect deployed file: %w", err)
	}
	if info.IsDir() {
		return fmt.Errorf("deployed target is a directory: %s", path)
	}
	if dryRun {
		return nil
	}
	if err := parent.Remove(name); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("cannot remove deployed file: %w", err)
	}
	return nil
}

func (f RootedOSFileSystem) open(path string) (*os.Root, string, error) {
	rootPath, relPath, err := f.rootPath(path)
	if err != nil {
		return nil, "", err
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, "", err
	}
	return root, relPath, nil
}

func (f RootedOSFileSystem) rootPath(path string) (string, string, error) {
	cleanPath := filepath.Clean(path)
	var bestRootPath string
	var bestRelPath string
	for _, rootPath := range []string{f.configDir, f.homeDir} {
		relPath, err := filepath.Rel(rootPath, cleanPath)
		if err != nil || relPath == ".." || strings.HasPrefix(relPath, ".."+string(os.PathSeparator)) {
			continue
		}
		if bestRootPath == "" || len(rootPath) > len(bestRootPath) {
			bestRootPath = rootPath
			bestRelPath = relPath
		}
	}
	if bestRootPath != "" {
		return bestRootPath, bestRelPath, nil
	}
	return "", "", fmt.Errorf("path %s is outside managed roots", path)
}

// openParent walks to path's parent one component at a time. Each component is
// checked with Lstat, opened as a Root, and matched by file identity before the
// previous descriptor is released. This rejects stable parent symlinks and
// detects replacements between inspection and open; the returned Root remains
// bound to the verified directory if an ancestor is renamed afterwards.
func (f RootedOSFileSystem) openParent(path string, create bool, perm os.FileMode) (*os.Root, string, error) {
	rootPath, relPath, err := f.rootPath(path)
	if err != nil {
		return nil, "", err
	}
	if relPath == "." {
		return nil, "", fmt.Errorf("path identifies a managed root")
	}

	current, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, "", err
	}
	parentPath, name := filepath.Split(relPath)
	parentPath = filepath.Clean(parentPath)
	if parentPath == "." {
		return current, name, nil
	}

	for _, component := range strings.Split(parentPath, string(os.PathSeparator)) {
		if component == "" || component == "." {
			continue
		}

		info, statErr := current.Lstat(component)
		if os.IsNotExist(statErr) && create {
			if mkdirErr := current.Mkdir(component, perm); mkdirErr != nil && !os.IsExist(mkdirErr) {
				current.Close()
				return nil, "", mkdirErr
			}
			info, statErr = current.Lstat(component)
		}
		if statErr != nil {
			current.Close()
			return nil, "", statErr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			current.Close()
			return nil, "", fmt.Errorf("parent path component %q is a symbolic link", component)
		}
		if !info.IsDir() {
			current.Close()
			return nil, "", fmt.Errorf("parent path component %q is not a directory", component)
		}

		next, openErr := current.OpenRoot(component)
		if openErr != nil {
			current.Close()
			return nil, "", openErr
		}
		openedInfo, statOpenedErr := next.Stat(".")
		if statOpenedErr != nil {
			next.Close()
			current.Close()
			return nil, "", statOpenedErr
		}
		if !os.SameFile(info, openedInfo) {
			next.Close()
			current.Close()
			return nil, "", fmt.Errorf("parent path component %q changed while opening", component)
		}
		current.Close()
		current = next
	}

	return current, name, nil
}

// MemoryFS implements FileSystem for testing
type MemoryFS struct {
	Files      map[string][]byte
	Dirs       map[string]bool
	ChmodCalls map[string]os.FileMode // path -> mode passed to Chmod
}

// NewMemoryFS creates a new in-memory filesystem
func NewMemoryFS() *MemoryFS {
	return &MemoryFS{
		Files:      make(map[string][]byte),
		Dirs:       make(map[string]bool),
		ChmodCalls: make(map[string]os.FileMode),
	}
}

func (m *MemoryFS) ResolvePath(path string) (string, error) {
	return filepath.Clean(path), nil
}

func (m *MemoryFS) ReadFile(path string) ([]byte, error) {
	if data, ok := m.Files[path]; ok {
		return data, nil
	}
	return nil, os.ErrNotExist
}

func (m *MemoryFS) ReadFileUnder(rootPath, path string, expectedRoot, expectedFile os.FileInfo) ([]byte, os.FileMode, error) {
	relPath, err := filepath.Rel(rootPath, path)
	if err != nil || relEscapes(relPath) {
		return nil, 0, fmt.Errorf("path %s is outside selected source directory %s", path, rootPath)
	}
	rootInfo, err := m.Stat(rootPath)
	if err != nil {
		return nil, 0, err
	}
	if expectedRoot != nil && rootInfo.IsDir() != expectedRoot.IsDir() {
		return nil, 0, fmt.Errorf("selected source directory changed before read: %s", rootPath)
	}
	info, err := m.Stat(path)
	if err != nil {
		return nil, 0, err
	}
	if expectedFile != nil && (info.Name() != expectedFile.Name() || info.IsDir() != expectedFile.IsDir()) {
		return nil, 0, fmt.Errorf("source file changed before read: %s", path)
	}
	if !info.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("cannot safely add non-regular file: %s", path)
	}
	content, err := m.ReadFile(path)
	if err != nil {
		return nil, 0, err
	}
	return content, info.Mode().Perm(), nil
}

func (m *MemoryFS) WriteFile(path string, data []byte, _ os.FileMode) error {
	m.Files[path] = data
	return nil
}

func (m *MemoryFS) Stat(path string) (os.FileInfo, error) {
	if _, ok := m.Files[path]; ok {
		return &memFileInfo{name: path, isDir: false}, nil
	}
	if m.Dirs[path] {
		return &memFileInfo{name: path, isDir: true}, nil
	}
	return nil, os.ErrNotExist
}

func (m *MemoryFS) ReadDir(path string) ([]os.DirEntry, error) {
	if !m.Dirs[path] {
		return nil, os.ErrNotExist
	}

	var entries []os.DirEntry
	seen := make(map[string]bool)

	// Find files and subdirs in this directory
	prefix := path + "/"
	for filePath := range m.Files {
		if len(filePath) > len(prefix) && filePath[:len(prefix)] == prefix {
			// Extract the next path component
			rest := filePath[len(prefix):]
			var name string
			for i, c := range rest {
				if c == '/' {
					name = rest[:i]
					break
				}
			}
			if name == "" {
				name = rest
			}
			if !seen[name] {
				seen[name] = true
				// Check if it's a directory or file
				fullPath := prefix + name
				_, isFile := m.Files[fullPath]
				entries = append(entries, &memDirEntry{name: name, isDir: !isFile})
			}
		}
	}

	// Also check for explicit subdirectories
	for dirPath := range m.Dirs {
		if len(dirPath) > len(prefix) && dirPath[:len(prefix)] == prefix {
			rest := dirPath[len(prefix):]
			var name string
			for i, c := range rest {
				if c == '/' {
					name = rest[:i]
					break
				}
			}
			if name == "" {
				name = rest
			}
			if !seen[name] {
				seen[name] = true
				entries = append(entries, &memDirEntry{name: name, isDir: true})
			}
		}
	}

	return entries, nil
}

func (m *MemoryFS) MkdirAll(path string, _ os.FileMode) error {
	m.Dirs[path] = true
	return nil
}

func (m *MemoryFS) Remove(path string) error {
	delete(m.Files, path)
	delete(m.Dirs, path)
	return nil
}

func (m *MemoryFS) RemoveAll(path string) error {
	// Remove all files and directories under path (including path itself)
	prefix := path + "/"
	for filePath := range m.Files {
		if filePath == path || (len(filePath) > len(prefix) && filePath[:len(prefix)] == prefix) {
			delete(m.Files, filePath)
		}
	}
	for dirPath := range m.Dirs {
		if dirPath == path || (len(dirPath) > len(prefix) && dirPath[:len(prefix)] == prefix) {
			delete(m.Dirs, dirPath)
		}
	}
	return nil
}

func (m *MemoryFS) Rename(old, new string) error {
	if data, ok := m.Files[old]; ok {
		m.Files[new] = data
		delete(m.Files, old)
		return nil
	}
	return os.ErrNotExist
}

func (m *MemoryFS) Chmod(path string, mode os.FileMode) error {
	// MemoryFS doesn't track permissions, so this records the call for tests.
	m.ChmodCalls[path] = mode
	return nil
}

func (m *MemoryFS) DeployFile(path string, data []byte, mode os.FileMode) error {
	if err := m.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return fmt.Errorf("failed to create directory: %w", err)
	}
	tmpPath := fmt.Sprintf("%s.plonk.tmp.%s", path, randomSuffix())
	if err := m.WriteFile(tmpPath, data, 0600); err != nil {
		return fmt.Errorf("failed to write temp file: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = m.Remove(tmpPath)
		}
	}()
	if err := m.Chmod(tmpPath, mode.Perm()); err != nil {
		return fmt.Errorf("failed to set permissions: %w", err)
	}
	if err := m.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("failed to rename: %w", err)
	}
	if appliedMode, ok := m.ChmodCalls[tmpPath]; ok {
		delete(m.ChmodCalls, tmpPath)
		m.ChmodCalls[path] = appliedMode
	}
	cleanup = false
	return nil
}

func (m *MemoryFS) RemoveDeployedFile(path string, dryRun bool) error {
	if m.Dirs[path] {
		return fmt.Errorf("deployed target is a directory: %s", path)
	}
	if _, ok := m.Files[path]; !ok {
		return nil
	}
	if !dryRun {
		delete(m.Files, path)
	}
	return nil
}

// memFileInfo implements os.FileInfo for MemoryFS
type memFileInfo struct {
	name  string
	isDir bool
}

func (m *memFileInfo) Name() string       { return m.name }
func (m *memFileInfo) Size() int64        { return 0 }
func (m *memFileInfo) Mode() fs.FileMode  { return 0644 }
func (m *memFileInfo) ModTime() time.Time { return time.Time{} }
func (m *memFileInfo) IsDir() bool        { return m.isDir }
func (m *memFileInfo) Sys() any           { return nil }

// memDirEntry implements os.DirEntry for MemoryFS
type memDirEntry struct {
	name  string
	isDir bool
}

func (m *memDirEntry) Name() string      { return m.name }
func (m *memDirEntry) IsDir() bool       { return m.isDir }
func (m *memDirEntry) Type() fs.FileMode { return 0 }
func (m *memDirEntry) Info() (fs.FileInfo, error) {
	return &memFileInfo{name: m.name, isDir: m.isDir}, nil
}
