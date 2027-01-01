// Copyright (c) 2025 Rich Haase
// Licensed under the MIT License. See LICENSE file in the project root for license information.

package commands

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/richhaase/plonk/internal/dotfiles"
	"github.com/richhaase/plonk/internal/output"
)

func dotfileSourceType(source string) string {
	if strings.HasSuffix(source, ".tmpl") {
		return "template"
	}
	return "file"
}

// convertDotfileStatusToOutput converts []dotfiles.DotfileStatus to separate managed, missing, and error slices.
// Drifted items are included in managed with StateDegraded state.
func convertDotfileStatusToOutput(statuses []dotfiles.DotfileStatus) (managed, missing, errors []output.Item) {
	for _, s := range statuses {
		// Use the target filename for display (strips .tmpl and adds dot prefix)
		displayName := "." + strings.TrimSuffix(s.Name, ".tmpl")
		item := output.Item{
			Name: displayName,
			Path: s.Target,
			Metadata: map[string]interface{}{
				"source":      s.Source,
				"destination": s.Target,
				"source_type": dotfileSourceType(s.Source),
			},
		}

		switch s.State {
		case dotfiles.SyncStateManaged:
			item.State = output.StateManaged
			managed = append(managed, item)
		case dotfiles.SyncStateMissing:
			item.State = output.StateMissing
			missing = append(missing, item)
		case dotfiles.SyncStateDrifted:
			item.State = output.StateDegraded
			managed = append(managed, item)
		case dotfiles.SyncStatePending:
			item.State = output.StateError
			item.Error = "review the existing target before using plonk diff --approve with its absolute path"
			errors = append(errors, item)
		case dotfiles.SyncStateError:
			item.State = output.StateError
			if s.Error != nil {
				item.Error = s.Error.Error()
			}
			errors = append(errors, item)
		}
	}
	return managed, missing, errors
}

// resolveDotfilePath expands a path to an absolute path. No magic resolution —
// just tilde expansion and filepath.Abs. Callers validate the result.
func resolveDotfilePath(path, homeDir string) string {
	if filepath.IsAbs(path) {
		return path
	}

	// Tilde expansion
	if len(path) > 0 && path[0] == '~' {
		if len(path) == 1 {
			return homeDir
		}
		if path[1] == '/' {
			return filepath.Join(homeDir, path[2:])
		}
	}

	// Relative path: resolve via filepath.Abs (uses CWD).
	// If the result is not under $HOME, fall back to $HOME-relative —
	// `plonk add .zshrc` should work regardless of CWD.
	absPath, err := filepath.Abs(path)
	if err != nil {
		return filepath.Join(homeDir, path)
	}
	if path == "." || path == ".." || strings.HasPrefix(path, "./") || strings.HasPrefix(path, "../") || strings.HasPrefix(absPath, homeDir+string(os.PathSeparator)) || absPath == homeDir {
		return absPath
	}
	return filepath.Join(homeDir, path)
}

// resolveDotfileName resolves a path to the dotfile name (without leading dot)
func resolveDotfileName(path, homeDir string) string {
	absPath := resolveDotfilePath(path, homeDir)

	// Get relative to home
	rel, err := filepath.Rel(homeDir, absPath)
	if err != nil {
		return path
	}

	// Strip leading dot from first path component (e.g., ".zshrc" -> "zshrc")
	// but NOT path traversal sequences like ".." or the current dir "."
	if len(rel) > 1 && rel[0] == '.' && rel[1] != '.' && rel[1] != os.PathSeparator {
		rel = rel[1:]
	}

	return rel
}

// resolveDotfileNameForRemoval resolves a path to the dotfile name for removal.
// Unlike resolveDotfilePath, this doesn't check file existence because
// the target in $HOME may not exist (not deployed yet) while the source
// in $PLONK_DIR does exist.
func resolveDotfileNameForRemoval(path, homeDir string) string {
	var absPath string

	if filepath.IsAbs(path) {
		absPath = path
	} else if len(path) > 0 && path[0] == '~' {
		if len(path) == 1 {
			absPath = homeDir
		} else if path[1] == '/' {
			absPath = filepath.Join(homeDir, path[2:])
		} else {
			absPath = filepath.Join(homeDir, path)
		}
	} else if path == "." || path == ".." || strings.HasPrefix(path, "./") || strings.HasPrefix(path, "../") {
		// An explicit relative path is always relative to cwd, just as in add
		// and apply. Returning an invalid name on Getwd failure fails safely.
		var err error
		absPath, err = filepath.Abs(path)
		if err != nil {
			return ""
		}
	} else {
		// Bare managed names remain home-relative for existing shorthand.
		absPath = filepath.Join(homeDir, path)
	}

	// Get relative to home
	rel, err := filepath.Rel(homeDir, absPath)
	if err != nil {
		return path
	}

	// Explicit paths name deployed dotfiles, not bare configuration names.
	// Never turn ./vimrc or /home/user/vimrc into the unrelated ~/.vimrc.
	explicit := filepath.IsAbs(path) || strings.HasPrefix(path, "~/") || path == "~" || path == "." || path == ".." || strings.HasPrefix(path, "./") || strings.HasPrefix(path, "../")
	if explicit && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !strings.HasPrefix(rel, ".") {
		return ""
	}

	// Strip leading dot from first path component (e.g., ".zshrc" -> "zshrc")
	// but NOT path traversal sequences like ".." or the current dir "."
	if len(rel) > 1 && rel[0] == '.' && rel[1] != '.' && rel[1] != os.PathSeparator {
		rel = rel[1:]
	}

	return rel
}

// AddStatus represents the status of an add operation
type AddStatus string

const (
	AddStatusAdded       AddStatus = "added"
	AddStatusUpdated     AddStatus = "updated"
	AddStatusWouldAdd    AddStatus = "would-add"
	AddStatusWouldUpdate AddStatus = "would-update"
	AddStatusFailed      AddStatus = "failed"
)

// String returns the string representation
func (s AddStatus) String() string {
	return string(s)
}

// AddResult represents the result of an add operation
type AddResult struct {
	Path           string
	Source         string
	Destination    string
	Status         AddStatus
	AlreadyManaged bool
	Error          error
}

// AddOptions configures dotfile addition
type AddOptions struct {
	DryRun bool
}

// addDotfiles adds files from $HOME to $PLONK_DIR using DotfileManager
func addDotfiles(dm *dotfiles.DotfileManager, configDir, homeDir string, paths []string, opts AddOptions) []AddResult {
	var results []AddResult

	for _, path := range paths {
		result := AddResult{
			Path: path,
		}

		// Resolve path to absolute
		absPath := resolveDotfilePath(path, homeDir)

		// Calculate the relative source path (without dot)
		relPath := resolveDotfileName(absPath, homeDir)
		sourcePath := filepath.Join(configDir, relPath)

		// Check if already managed (plain or template counterpart)
		_, existsErr := os.Stat(sourcePath)
		alreadyManaged := existsErr == nil
		if !alreadyManaged {
			// Check for template counterpart (e.g., "gitconfig.tmpl" for "gitconfig")
			tmplPath := sourcePath + ".tmpl"
			if _, tmplErr := os.Stat(tmplPath); tmplErr == nil {
				// Template source exists — don't create a conflicting plain source.
				// Report as already managed so callers know no action is needed.
				result.Source = relPath + ".tmpl"
				result.Destination = absPath
				result.AlreadyManaged = true
				result.Status = AddStatusFailed
				result.Error = fmt.Errorf("%s is managed as a template (%s.tmpl); edit the template instead", relPath, relPath)
				results = append(results, result)
				continue
			}
		}

		// Validate the path (security checks + existence)
		if err := dm.ValidateAdd(absPath); err != nil {
			result.Status = AddStatusFailed
			result.Error = err
			results = append(results, result)
			continue
		}

		result.Source = relPath
		result.Destination = absPath
		result.AlreadyManaged = alreadyManaged

		if opts.DryRun {
			if alreadyManaged {
				result.Status = AddStatusWouldUpdate
			} else {
				result.Status = AddStatusWouldAdd
			}
		} else {
			err := dm.Add(absPath)
			if err != nil {
				result.Status = AddStatusFailed
				result.Error = err
			} else if alreadyManaged {
				result.Status = AddStatusUpdated
			} else {
				result.Status = AddStatusAdded
			}
		}

		results = append(results, result)
	}

	return results
}

// RemoveStatus represents the status of a remove operation
type RemoveStatus string

const (
	RemoveStatusRemoved     RemoveStatus = "removed"
	RemoveStatusWouldRemove RemoveStatus = "would-remove"
	RemoveStatusSkipped     RemoveStatus = "skipped"
	RemoveStatusFailed      RemoveStatus = "failed"
)

// String returns the string representation
func (s RemoveStatus) String() string {
	return string(s)
}

// RemoveResult represents the result of a remove operation
type RemoveResult struct {
	Force       bool
	Path        string
	Source      string
	Destination string
	Status      RemoveStatus
	Error       error
}

// RemoveOptions configures dotfile removal
type RemoveOptions struct {
	Force  bool
	DryRun bool
}

// removeDotfiles removes files from $PLONK_DIR using DotfileManager
func removeDotfiles(dm *dotfiles.DotfileManager, configDir, homeDir string, paths []string, opts RemoveOptions) []RemoveResult {
	var results []RemoveResult

	for _, path := range paths {
		result := RemoveResult{
			Force: opts.Force,
			Path:  path,
		}

		// Resolve path to get the name in config dir
		name := resolveDotfileNameForRemoval(path, homeDir)

		// Validate the removal target (security checks + existence)
		// If plain name not found, try template counterpart (e.g., "zshrc" -> "zshrc.tmpl")
		if err := dm.ValidateRemove(name); err != nil {
			if os.IsNotExist(err) || strings.Contains(err.Error(), "not found") {
				tmplName := name + ".tmpl"
				if tmplErr := dm.ValidateRemove(tmplName); tmplErr == nil {
					name = tmplName
				} else {
					result.Status = RemoveStatusSkipped
					result.Source = name
					result.Destination = toTargetPath(name, homeDir)
					results = append(results, result)
					continue
				}
			} else {
				result.Status = RemoveStatusFailed
				result.Error = err
				results = append(results, result)
				continue
			}
		}

		if opts.Force {
			if err := dm.RemoveDeployed(name, opts.DryRun); err != nil {
				result.Status = RemoveStatusFailed
				result.Error = err
				results = append(results, result)
				continue
			}
		}

		if opts.DryRun {
			result.Status = RemoveStatusWouldRemove
			result.Source = name
			result.Destination = toTargetPath(name, homeDir)
		} else {
			err := dm.Remove(name)
			if err != nil {
				result.Status = RemoveStatusFailed
				result.Error = err
			} else {
				result.Status = RemoveStatusRemoved
				result.Source = name
				result.Destination = toTargetPath(name, homeDir)
			}
		}

		results = append(results, result)
	}

	return results
}

// toTargetPath converts a source name to its target path in home
// e.g., "zshrc" -> "/home/user/.zshrc"
// e.g., "zshrc.tmpl" -> "/home/user/.zshrc"
func toTargetPath(name, homeDir string) string {
	return filepath.Join(homeDir, "."+strings.TrimSuffix(name, ".tmpl"))
}
