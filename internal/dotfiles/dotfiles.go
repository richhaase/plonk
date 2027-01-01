// Copyright (c) 2025 Rich Haase
// Licensed under the MIT License. See LICENSE file in the project root for license information.

package dotfiles

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/richhaase/plonk/internal/ignore"
	"github.com/richhaase/plonk/internal/template"
)

// errSkipDir is returned by walkDir callbacks to skip a directory
var errSkipDir = errors.New("skip directory")

const (
	templateExtension   = ".tmpl"
	privateRenderedMode = os.FileMode(0o600)
)

func isTemplate(name string) bool {
	return strings.HasSuffix(name, templateExtension)
}

// DotfileManager manages dotfiles in a single config directory
type DotfileManager struct {
	configDir   string     // $PLONK_DIR
	homeDir     string     // $HOME
	fs          FileSystem // file operations
	matcher     *ignore.Matcher
	renderer    *template.Renderer     // template directive resolver
	deployModes map[string]os.FileMode // name -> explicit deploy mode
}

// NewDotfileManager creates a manager using the real filesystem
func NewDotfileManager(configDir, homeDir string, ignorePatterns []string) *DotfileManager {
	return NewDotfileManagerWithFS(configDir, homeDir, ignorePatterns, NewRootedOSFileSystem(configDir, homeDir))
}

// NewDotfileManagerWithFS creates a manager with a custom filesystem (for testing)
func NewDotfileManagerWithFS(configDir, homeDir string, ignorePatterns []string, fs FileSystem) *DotfileManager {
	return &DotfileManager{
		configDir: configDir,
		homeDir:   homeDir,
		fs:        fs,
		matcher:   ignore.NewMatcher(ignorePatterns),
		renderer:  template.NewRenderer(defaultResolvers()...),
	}
}

func defaultResolvers() []template.SecretResolver {
	return []template.SecretResolver{
		template.NewEnvResolver(),
		template.NewMacOSKeychainResolver(),
	}
}

// randomSuffix returns a short random string used to make temporary file
// names unique, falling back to the PID if randomness is unavailable.
func randomSuffix() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	return strconv.Itoa(os.Getpid())
}

// List returns all dotfiles in the config directory
func (m *DotfileManager) List() ([]Dotfile, error) {
	var dotfiles []Dotfile

	err := m.walkDir(m.configDir, func(sourcePath string, isDir bool) error {
		relPath, err := filepath.Rel(m.configDir, sourcePath)
		if err != nil {
			return err
		}

		// Check ignore patterns for both files and directories
		if m.shouldIgnoreWithDir(relPath, isDir) {
			if isDir {
				return errSkipDir // Skip entire ignored directory
			}
			return nil // Skip ignored file
		}

		// Apply the same policy to the translated HOME path. Repository names
		// omit the leading dot, so source-only matching would let ssh/id_rsa
		// bypass a .ssh exclusion before mapping to ~/.ssh/id_rsa.
		targetPath := m.toTarget(relPath)
		if m.isApprovalStatePath(targetPath) || m.shouldIgnoreTarget(targetPath, isDir) {
			if isDir {
				return errSkipDir
			}
			return nil
		}

		if isDir {
			return nil // Continue into non-ignored directory
		}

		dotfiles = append(dotfiles, Dotfile{
			Name:   relPath,
			Source: sourcePath,
			Target: targetPath,
		})
		return nil
	})

	// Treat missing config directory as empty dotfile set (first-run scenario)
	if err != nil && os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	// Check for template/plain file conflicts (same target path)
	targets := make(map[string]string) // target -> source name
	for _, d := range dotfiles {
		if existing, ok := targets[d.Target]; ok {
			return nil, fmt.Errorf("conflict: %s and %s both target %s", existing, d.Name, d.Target)
		}
		targets[d.Target] = d.Name
	}

	return dotfiles, nil
}

// Add copies a file from $HOME to $PLONK_DIR
func (m *DotfileManager) Add(targetPath string) error {
	// Resolve to absolute path
	absTarget := targetPath
	if !filepath.IsAbs(targetPath) {
		absTarget = filepath.Join(m.homeDir, targetPath)
	}

	// Security: validate path is under $HOME to prevent path traversal attacks
	if err := m.validatePathUnderHome(absTarget); err != nil {
		return err
	}

	// Require dot-prefixed path (dotfile manager only manages dotfiles)
	if err := m.requireDotPrefix(absTarget); err != nil {
		return err
	}

	// Security: reject paths under configDir to prevent self-referential adds
	if err := m.rejectPathUnderConfigDir(absTarget); err != nil {
		return err
	}

	// Verify source exists
	info, err := m.fs.Stat(absTarget)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("%s does not exist", absTarget)
		}
		return fmt.Errorf("cannot access %s: %w", absTarget, err)
	}

	if info.IsDir() {
		return m.addDirectory(absTarget, info)
	}

	return m.addFile(absTarget)
}

// addFile adds a single file
func (m *DotfileManager) addFile(absTarget string) error {
	rootInfo, err := m.fs.Stat(m.homeDir)
	if err != nil {
		return fmt.Errorf("failed to stat home directory: %w", err)
	}
	return m.addFileUnder(absTarget, m.homeDir, rootInfo)
}

func (m *DotfileManager) addFileUnder(absTarget, sourceRoot string, rootInfo os.FileInfo) error {
	fileInfo, err := m.validateAddFileUnder(absTarget, sourceRoot)
	if err != nil {
		return err
	}
	relPath := m.toSource(absTarget)
	destPath := filepath.Join(m.configDir, relPath)

	// Read from a descriptor confined to the selected source root. The returned
	// mode belongs to that same descriptor, so validation and copying cannot be
	// redirected to a different object by replacing the path.
	content, mode, err := m.fs.ReadFileUnder(sourceRoot, absTarget, rootInfo, fileInfo)
	if err != nil {
		return fmt.Errorf("failed to read %s: %w", absTarget, err)
	}

	// Create parent directories
	if err := m.fs.MkdirAll(filepath.Dir(destPath), 0755); err != nil {
		return fmt.Errorf("failed to create directory: %w", err)
	}

	// Write to config dir, preserving original permissions
	if err := m.fs.WriteFile(destPath, content, mode); err != nil {
		return fmt.Errorf("failed to write %s: %w", destPath, err)
	}
	if err := m.approveTarget(Dotfile{Name: relPath, Source: destPath, Target: m.toTarget(relPath)}); err != nil {
		return fmt.Errorf("failed to record local target approval: %w", err)
	}

	return nil
}

// addDirectory validates the complete file set before copying any of it. The
// dry-run validator uses the same plan, including template and self-copy guards.
func (m *DotfileManager) addDirectory(absTarget string, rootInfo os.FileInfo) error {
	paths, err := m.planDirectoryAdd(absTarget)
	if err != nil {
		return err
	}
	for _, path := range paths {
		if err := m.addFileUnder(path, absTarget, rootInfo); err != nil {
			return err
		}
	}
	return nil
}

func (m *DotfileManager) planDirectoryAdd(absTarget string) ([]string, error) {
	var paths []string
	err := m.walkDir(absTarget, func(path string, isDir bool) error {
		// A directory can contain PLONK_DIR (typically ~/.config/plonk).
		// Never copy that subtree, even through a parent directory alias.
		if m.isConfigPath(path) {
			if isDir {
				return errSkipDir
			}
			return nil
		}
		relToTarget, err := filepath.Rel(absTarget, path)
		if err != nil {
			return err
		}
		if m.shouldIgnoreWithDot(relToTarget, isDir) {
			if isDir {
				return errSkipDir
			}
			return nil
		}
		if isDir {
			return nil
		}
		if _, err := m.validateAddFileUnder(path, absTarget); err != nil {
			return err
		}
		paths = append(paths, path)
		return nil
	})
	return paths, err
}

func (m *DotfileManager) validateAddFile(path string) error {
	_, err := m.validateAddFileUnder(path, m.homeDir)
	return err
}

func (m *DotfileManager) validateAddFileUnder(path, sourceRoot string) (os.FileInfo, error) {
	info, err := m.fs.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("cannot safely add non-regular file: %s", path)
	}
	if hasMultipleLinks(info) {
		return nil, fmt.Errorf("cannot safely add hard-linked file: %s; use an independent copy", path)
	}
	if err := m.rejectPathUnderConfigDir(path); err != nil {
		return nil, err
	}
	name := m.toSource(path)
	if name == "plonk.yaml" || name == "plonk.lock" || strings.HasPrefix(name, ".") {
		return nil, fmt.Errorf("cannot add internal configuration file: %s", name)
	}
	if err := m.validateManagedTarget(name, m.toTarget(name)); err != nil {
		return nil, err
	}
	if err := m.rejectTemplateTarget(name); err != nil {
		return nil, err
	}
	// A relative file symlink can point at a rendered template target under a
	// different name. Validate its resolved identity as well as its input name.
	resolved, err := m.fs.ResolvePath(path)
	if err != nil {
		return nil, err
	}
	root, err := m.fs.ResolvePath(sourceRoot)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil || relEscapes(rel) {
		return nil, fmt.Errorf("path %s resolves outside selected source directory %s", path, sourceRoot)
	}
	home, err := m.fs.ResolvePath(m.homeDir)
	if err != nil {
		return nil, err
	}
	homeRel, err := filepath.Rel(home, resolved)
	if err != nil || relEscapes(homeRel) {
		return nil, fmt.Errorf("path %s resolves outside home directory", path)
	}
	if err := m.rejectTemplateTarget(m.toSource(filepath.Join(m.homeDir, homeRel))); err != nil {
		return nil, err
	}
	return info, nil
}

func (m *DotfileManager) rejectTemplateTarget(name string) error {
	// Check even if an erroneous plain counterpart already exists: adding it
	// again must never refresh plaintext that is owned by a template.
	if !isTemplate(name) {
		_, err := m.fs.Stat(filepath.Join(m.configDir, name+templateExtension))
		if err == nil {
			return fmt.Errorf("%s is managed as a template (%s.tmpl); edit the template instead", name, name)
		}
		if !os.IsNotExist(err) {
			return fmt.Errorf("cannot inspect template counterpart for %s: %w", name, err)
		}
	}
	return nil
}

// Remove deletes a file or directory from $PLONK_DIR
func (m *DotfileManager) Remove(name string) error {
	if err := m.ValidateRemove(name); err != nil {
		return err
	}

	sourcePath := filepath.Join(m.configDir, name)

	// Verify it exists
	info, err := m.fs.Stat(sourcePath)
	if err != nil {
		return fmt.Errorf("dotfile not found: %s", name)
	}

	// Use RemoveAll for directories to handle non-empty directories
	if info.IsDir() {
		if err := m.fs.RemoveAll(sourcePath); err != nil {
			return fmt.Errorf("failed to remove %s: %w", name, err)
		}
	} else {
		if err := m.fs.Remove(sourcePath); err != nil {
			return fmt.Errorf("failed to remove %s: %w", name, err)
		}
	}

	return nil
}

// ValidateRemove checks if a name can be removed without actually removing it
func (m *DotfileManager) ValidateRemove(name string) error {
	// Reject empty names (would resolve to configDir itself)
	if name == "" || name == "." {
		return fmt.Errorf("invalid dotfile name: %q", name)
	}

	sourcePath := filepath.Join(m.configDir, name)

	// Security: validate path is under configDir to prevent path traversal attacks
	if err := m.validatePathUnderConfigDir(sourcePath); err != nil {
		return err
	}

	// Reject internal config files
	if name == "plonk.lock" || name == "plonk.yaml" {
		return fmt.Errorf("cannot remove internal file: %s", name)
	}

	// Verify it exists
	if _, err := m.fs.Stat(sourcePath); err != nil {
		return fmt.Errorf("dotfile not found: %s", name)
	}

	return nil
}

// Deploy copies a file from $PLONK_DIR to $HOME (atomic write)
func (m *DotfileManager) Deploy(name string) error {
	sourcePath := filepath.Join(m.configDir, name)
	targetPath := m.toTarget(name)
	if err := m.validateManagedTarget(name, targetPath); err != nil {
		return err
	}
	if m.isConfigPath(targetPath) {
		return fmt.Errorf("cannot deploy into config directory: %s", targetPath)
	}

	// Get source file info to preserve permissions
	info, err := m.fs.Stat(sourcePath)
	if err != nil {
		return fmt.Errorf("failed to stat source: %w", err)
	}
	mode := info.Mode().Perm()

	// Read source
	content, err := m.fs.ReadFile(sourcePath)
	if err != nil {
		return fmt.Errorf("failed to read source: %w", err)
	}
	mode, _, err = m.desiredDeployMode(name, mode, content)
	if err != nil {
		return fmt.Errorf("failed to inspect template %s: %w", name, err)
	}

	// Render template if needed
	if isTemplate(name) {
		content, err = m.render(content)
		if err != nil {
			return fmt.Errorf("failed to render template %s: %w", name, err)
		}
	}

	// Create parent directories
	if err := m.fs.MkdirAll(filepath.Dir(targetPath), 0755); err != nil {
		return fmt.Errorf("failed to create directory: %w", err)
	}

	// Atomic write: write to a uniquely named temp file, then rename.
	// The unique suffix prevents collisions between concurrent plonk processes
	// deploying to the same target.
	// Use restrictive permissions for temp file, final permissions set after rename
	tmpPath := fmt.Sprintf("%s.plonk.tmp.%s", targetPath, randomSuffix())
	if err := m.fs.WriteFile(tmpPath, content, 0600); err != nil {
		return fmt.Errorf("failed to write temp file: %w", err)
	}

	if err := m.fs.Rename(tmpPath, targetPath); err != nil {
		// Clean up temp file on failure
		if cleanupErr := m.fs.Remove(tmpPath); cleanupErr != nil {
			log.Printf("Warning: failed to clean up temp file %s: %v", tmpPath, cleanupErr)
		}
		return fmt.Errorf("failed to rename: %w", err)
	}

	// Set final permissions after rename (rename preserves temp file permissions)
	if err := m.fs.Chmod(targetPath, mode); err != nil {
		return fmt.Errorf("failed to set permissions: %w", err)
	}

	return nil
}

// IsDrifted returns true if the target differs from source
func (m *DotfileManager) IsDrifted(d Dotfile) (bool, error) {
	sourceContent, err := m.fs.ReadFile(d.Source)
	if err != nil {
		return false, fmt.Errorf("failed to read source: %w", err)
	}

	// Render template if needed
	if isTemplate(d.Name) {
		sourceContent, err = m.render(sourceContent)
		if err != nil {
			return false, fmt.Errorf("failed to render template %s: %w", d.Name, err)
		}
	}
	if err := m.requireApprovedExistingTarget(d); err != nil {
		return false, err
	}

	targetContent, err := m.fs.ReadFile(d.Target)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil // missing, not drifted
		}
		return false, fmt.Errorf("failed to read target: %w", err)
	}

	return !bytes.Equal(sourceContent, targetContent), nil
}

// toTarget converts a relative source path to an absolute target path
// e.g., "zshrc" -> "/home/user/.zshrc"
// e.g., "config/nvim/init.lua" -> "/home/user/.config/nvim/init.lua"
func (m *DotfileManager) toTarget(relPath string) string {
	// Strip .tmpl extension for template files
	if isTemplate(relPath) {
		relPath = strings.TrimSuffix(relPath, templateExtension)
	}

	// Add dot prefix to the first path component
	parts := strings.SplitN(relPath, string(os.PathSeparator), 2)
	parts[0] = "." + parts[0]
	dotPath := strings.Join(parts, string(os.PathSeparator))
	return filepath.Join(m.homeDir, dotPath)
}

// validateManagedTarget enforces target-only policy for direct operations as
// well as discovery, so callers cannot bypass translated ignore patterns or
// reach plonk's local approval state by invoking a lower-level method.
func (m *DotfileManager) validateManagedTarget(name, target string) error {
	expected := filepath.Clean(m.toTarget(name))
	if filepath.Clean(target) != expected {
		return fmt.Errorf("target %s does not match managed name %s", target, name)
	}
	if m.isApprovalStatePath(expected) {
		return fmt.Errorf("target %s is reserved for local plonk state", target)
	}
	if m.shouldIgnoreTarget(expected, false) {
		return fmt.Errorf("target %s is excluded by ignore patterns", target)
	}
	return nil
}

// toSource converts an absolute target path to a relative source path
// e.g., "/home/user/.zshrc" -> "zshrc"
// e.g., "/home/user/.config/nvim/init.lua" -> "config/nvim/init.lua"
func (m *DotfileManager) toSource(absTarget string) string {
	// Remove home prefix
	relPath, err := filepath.Rel(m.homeDir, absTarget)
	if err != nil {
		// This error is unreachable in normal operation since absTarget comes from
		// walking m.homeDir. Log for debugging but continue with fallback.
		log.Printf("Warning: failed to compute relative path from %s to %s: %v", m.homeDir, absTarget, err)
		return absTarget
	}

	// Remove dot prefix from the first component
	parts := strings.SplitN(relPath, string(os.PathSeparator), 2)
	if len(parts[0]) > 0 && parts[0][0] == '.' {
		parts[0] = parts[0][1:]
	}
	return strings.Join(parts, string(os.PathSeparator))
}

// validatePathUnderHome ensures the path is under $HOME to prevent path traversal attacks
func (m *DotfileManager) validatePathUnderHome(absPath string) error {
	// Clean the path to resolve any .. components
	cleanPath := filepath.Clean(absPath)
	cleanHome := filepath.Clean(m.homeDir)

	// Check if the path is under home directory
	rel, err := filepath.Rel(cleanHome, cleanPath)
	if err != nil {
		return fmt.Errorf("path %s is not accessible from home directory: %w", absPath, err)
	}

	// If the relative path escapes via "..", the path is outside the home directory
	if relEscapes(rel) {
		return fmt.Errorf("path %s is outside home directory %s", absPath, m.homeDir)
	}

	return nil
}

// validatePathUnderConfigDir ensures the path is under $PLONK_DIR to prevent path traversal
func (m *DotfileManager) validatePathUnderConfigDir(absPath string) error {
	cleanPath := filepath.Clean(absPath)
	cleanConfig := filepath.Clean(m.configDir)

	rel, err := filepath.Rel(cleanConfig, cleanPath)
	if err != nil {
		return fmt.Errorf("path %s is not accessible from config directory: %w", absPath, err)
	}

	if relEscapes(rel) {
		return fmt.Errorf("path %s is outside config directory %s", absPath, m.configDir)
	}

	return nil
}

// rejectPathUnderConfigDir returns an error if the path is under $PLONK_DIR
func (m *DotfileManager) rejectPathUnderConfigDir(absPath string) error {
	if m.isConfigPath(absPath) {
		return fmt.Errorf("cannot add files from config directory %s", m.configDir)
	}
	return nil
}

// isConfigPath checks lexical and resolved containment, including file aliases.
// Content reads and writes remain confined by the rooted filesystem.
func (m *DotfileManager) isConfigPath(path string) bool {
	within := func(root, candidate string) bool {
		root, rootErr := filepath.Abs(root)
		candidate, candidateErr := filepath.Abs(candidate)
		if rootErr != nil || candidateErr != nil {
			return false
		}
		rel, err := filepath.Rel(root, candidate)
		return err == nil && !relEscapes(rel)
	}
	if within(filepath.Clean(m.configDir), filepath.Clean(path)) {
		return true
	}
	root, rootErr := m.fs.ResolvePath(m.configDir)
	resolved, err := m.fs.ResolvePath(path)
	return rootErr == nil && err == nil && within(root, resolved)
}

// requireDotPrefix ensures the first path component under $HOME starts with a dot.
// Plonk manages dotfiles; non-dot paths would be deployed to the wrong location
// because toTarget always adds a dot prefix.
func (m *DotfileManager) requireDotPrefix(absPath string) error {
	rel, err := filepath.Rel(m.homeDir, absPath)
	if err != nil {
		return fmt.Errorf("cannot compute relative path: %w", err)
	}

	// Reject home directory itself ("." means the path equals homeDir)
	if rel == "." {
		return fmt.Errorf("path %s is the home directory, not a dotfile", absPath)
	}

	parts := strings.SplitN(rel, string(os.PathSeparator), 2)
	if len(parts[0]) == 0 || parts[0][0] != '.' {
		return fmt.Errorf("path %s is not a dotfile (first component must start with '.')", absPath)
	}

	return nil
}

// relEscapes returns true if a filepath.Rel result represents path traversal
// (i.e., ".." or "../something"), but NOT files that merely start with ".."
// (e.g., "..env" is a valid filename, not traversal).
func relEscapes(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

// shouldIgnoreWithDir returns true if the path should be ignored, with explicit isDir flag
func (m *DotfileManager) shouldIgnoreWithDir(relPath string, isDir bool) bool {
	// Ignore files/dirs that start with a dot in the config directory
	// These are internal files like .git, .gitignore, .beads, etc.
	// In $PLONK_DIR, only files WITHOUT a dot prefix are managed dotfiles
	// e.g., $PLONK_DIR/zshrc -> ~/.zshrc (dot added on deploy)
	if len(relPath) > 0 && relPath[0] == '.' {
		return true
	}

	// Ignore root-level plonk.yaml and plonk.lock (plonk's own config files)
	// Don't ignore nested files like config/plonk.yaml that users may want to manage
	if relPath == "plonk.yaml" || relPath == "plonk.lock" {
		return true
	}

	// Check custom ignore patterns
	if m.matcher == nil {
		return false
	}
	return m.matcher.ShouldIgnore(relPath, isDir)
}

// shouldIgnoreTarget applies configured ignore patterns to the final HOME
// representation, including the leading dot added by toTarget.
func (m *DotfileManager) shouldIgnoreTarget(targetPath string, isDir bool) bool {
	if m.matcher == nil {
		return false
	}
	relPath, err := filepath.Rel(m.homeDir, targetPath)
	if err != nil || relEscapes(relPath) {
		return true
	}
	return m.matcher.ShouldIgnore(relPath, isDir)
}

// shouldIgnoreWithDot checks if a path should be ignored when adding from $HOME.
// Unlike shouldIgnoreWithDir (for configDir paths), this preserves dots and only ignores
// specific VCS/system files, not all dotfiles.
func (m *DotfileManager) shouldIgnoreWithDot(relPath string, isDir bool) bool {
	// List of always-ignored file/directory names (VCS and system files)
	alwaysIgnore := map[string]bool{
		".git":           true,
		".gitignore":     true,
		".gitattributes": true,
		".gitmodules":    true,
		".svn":           true,
		".hg":            true,
		".DS_Store":      true,
		".Trash":         true,
		".cache":         true,
		".localized":     true,
	}

	// Check each path component against the always-ignore list
	parts := strings.Split(relPath, string(os.PathSeparator))
	for _, part := range parts {
		if alwaysIgnore[part] {
			return true
		}
	}

	// Check custom ignore patterns from matcher
	if m.matcher != nil && m.matcher.ShouldIgnore(relPath, isDir) {
		return true
	}

	return false
}

// walkDir recursively walks a directory
func (m *DotfileManager) walkDir(root string, fn func(path string, isDir bool) error) error {
	entries, err := m.fs.ReadDir(root)
	if err != nil {
		return err
	}

	for _, entry := range entries {
		path := filepath.Join(root, entry.Name())

		if err := fn(path, entry.IsDir()); err != nil {
			if errors.Is(err, errSkipDir) {
				continue // Skip this directory, don't recurse
			}
			return err
		}

		if entry.IsDir() {
			if err := m.walkDir(path, fn); err != nil {
				return err
			}
		}
	}

	return nil
}

// SetDeployModes sets explicit deploy modes keyed by dotfile name. A dotfile
// with a configured mode is deployed with that mode instead of inheriting the
// source file's permissions, subject to the rendered-value confidentiality cap.
func (m *DotfileManager) SetDeployModes(modes map[string]os.FileMode) {
	m.deployModes = modes
}

// desiredDeployMode returns the effective mode and whether reconciliation must
// enforce it. Every recognized template directive can resolve confidential
// data, including environment values, so repository-controlled permissions
// cannot grant access beyond the owning user's read/write bits.
func (m *DotfileManager) desiredDeployMode(name string, sourceMode os.FileMode, sourceContent []byte) (os.FileMode, bool, error) {
	mode := sourceMode.Perm()
	enforced := false
	if configured, ok := m.deployModes[name]; ok {
		mode = configured.Perm()
		enforced = true
	}

	if !isTemplate(name) {
		return mode, enforced, nil
	}
	directives, err := template.Directives(sourceContent)
	if err != nil {
		return 0, false, err
	}
	if len(directives) > 0 {
		mode &= privateRenderedMode
		enforced = true
	}
	return mode, enforced, nil
}

func (m *DotfileManager) desiredDeployModeFor(d Dotfile) (os.FileMode, bool, error) {
	if !isTemplate(d.Name) {
		// Plain files only participate in permission checks with an explicit rule.
		return m.desiredDeployMode(d.Name, 0, nil)
	}
	info, err := m.fs.Stat(d.Source)
	if err != nil {
		return 0, false, fmt.Errorf("failed to stat source: %w", err)
	}
	content, err := m.fs.ReadFile(d.Source)
	if err != nil {
		return 0, false, fmt.Errorf("failed to read source: %w", err)
	}
	mode, enforced, err := m.desiredDeployMode(d.Name, info.Mode(), content)
	if err != nil {
		return 0, false, fmt.Errorf("failed to inspect template %s: %w", d.Name, err)
	}
	return mode, enforced, nil
}

// PermissionDrift reports a difference from the effective enforced mode.
func (m *DotfileManager) PermissionDrift(d Dotfile) (actual, desired os.FileMode, drifted bool, err error) {
	desired, enforced, err := m.desiredDeployModeFor(d)
	if err != nil {
		return 0, 0, false, err
	}
	if !enforced {
		return 0, 0, false, nil
	}
	info, err := m.fs.Stat(d.Target)
	if err != nil {
		return 0, desired, false, err
	}
	actual = info.Mode().Perm()
	return actual, desired, actual != desired, nil
}

// RenderSource reads a source file and renders it if it's a template.
// Returns the rendered content suitable for diffing against the deployed target.
func (m *DotfileManager) RenderSource(name string) ([]byte, error) {
	sourcePath := filepath.Join(m.configDir, name)
	content, err := m.fs.ReadFile(sourcePath)
	if err != nil {
		return nil, fmt.Errorf("failed to read source: %w", err)
	}

	if isTemplate(name) {
		content, err = m.render(content)
		if err != nil {
			return nil, fmt.Errorf("failed to render template %s: %w", name, err)
		}
	}

	return content, nil
}

// SetResolvers replaces the template secret resolvers used by the manager.
func (m *DotfileManager) SetResolvers(resolvers ...template.SecretResolver) {
	m.renderer = template.NewRenderer(resolvers...)
}

func (m *DotfileManager) render(content []byte) ([]byte, error) {
	res, err := m.renderer.Render(context.Background(), content, template.RenderOptions{})
	return res, err
}

// HasSecrets reports whether the source template contains secret-bearing directives.
func (m *DotfileManager) HasSecrets(name string) (bool, error) {
	sourcePath := filepath.Join(m.configDir, name)
	content, err := m.fs.ReadFile(sourcePath)
	if err != nil {
		return false, fmt.Errorf("failed to read source: %w", err)
	}
	ds, err := template.Directives(content)
	if err != nil {
		return false, err
	}
	for _, d := range ds {
		if template.IsSecretDirective(d) {
			return true, nil
		}
	}
	return false, nil
}

// DiffContents reads both sides through the managed filesystem. Only templates
// are interpreted, and their secret masking happens before returning any bytes.
func (m *DotfileManager) DiffContents(d Dotfile) (managed, deployed []byte, err error) {
	if filepath.Clean(d.Source) != filepath.Join(m.configDir, d.Name) {
		return nil, nil, fmt.Errorf("source does not match managed name %q", d.Name)
	}
	if err := m.requireApprovedExistingTarget(d); err != nil {
		return nil, nil, err
	}
	deployed, err = m.fs.ReadFile(d.Target)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read target: %w", err)
	}
	if isTemplate(d.Name) {
		return m.RenderForDiff(d.Name, deployed)
	}
	managed, err = m.fs.ReadFile(d.Source)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read source: %w", err)
	}
	return managed, deployed, nil
}

// RenderForDiff never passes deployed secret-bearing content to the diff renderer.
// Arbitrary edits and rotated secrets cannot be mapped safely back to template
// columns. Keep the source's non-secret structure, but redact the entire target.
func (m *DotfileManager) RenderForDiff(name string, target []byte) ([]byte, []byte, error) {
	content, err := m.fs.ReadFile(filepath.Join(m.configDir, name))
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read source: %w", err)
	}
	directives, err := template.Directives(content)
	if err != nil {
		return nil, nil, err
	}
	source, err := m.renderer.Render(context.Background(), content, template.RenderOptions{MaskSecrets: true})
	if err != nil {
		return nil, nil, err
	}
	for _, directive := range directives {
		if template.IsSecretDirective(directive) {
			return source, []byte(template.RedactedMarker + "\n"), nil
		}
	}
	return source, target, nil
}

// ValidateAdd checks if a path can be added without actually adding it
func (m *DotfileManager) ValidateAdd(targetPath string) error {
	// Resolve to absolute path
	absTarget := targetPath
	if !filepath.IsAbs(targetPath) {
		absTarget = filepath.Join(m.homeDir, targetPath)
	}

	// Security: validate path is under $HOME
	if err := m.validatePathUnderHome(absTarget); err != nil {
		return err
	}

	// Require dot-prefixed path (dotfile manager only manages dotfiles)
	if err := m.requireDotPrefix(absTarget); err != nil {
		return err
	}

	// Security: reject paths under configDir
	if err := m.rejectPathUnderConfigDir(absTarget); err != nil {
		return err
	}

	// Verify target exists
	info, err := m.fs.Stat(absTarget)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("%s does not exist", absTarget)
		}
		return fmt.Errorf("cannot access %s: %w", absTarget, err)
	}
	if info.IsDir() {
		_, err := m.planDirectoryAdd(absTarget)
		return err
	}
	return m.validateAddFile(absTarget)
}
