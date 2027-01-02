// Copyright (c) 2025 Rich Haase
// Licensed under the MIT License. See LICENSE file in the project root for license information.

package dotfiles

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

const targetApprovalVersion = 1

// ErrTargetApprovalRequired means an existing HOME target has not been
// authorized by a local approval, add or apply operation. Callers must not read it.
var ErrTargetApprovalRequired = errors.New("existing target requires local approval")

type targetApprovalRecord struct {
	Version int              `json:"version"`
	Targets []targetApproval `json:"targets"`
}

type targetApproval struct {
	Source   string `json:"source"`
	Path     string `json:"path"`
	Resolved string `json:"resolved"`
}

// approvalStateRoot is outside the normal repository location and is always
// excluded as a deployment target. This keeps repository contents from
// authorizing their own access to existing HOME files.
func (m *DotfileManager) approvalStateRoot() string {
	return filepath.Join(m.homeDir, ".local", "state", "plonk")
}

func (m *DotfileManager) approvalPath() (string, error) {
	stateRoot := m.approvalStateRoot()
	if !m.isConfigPath(stateRoot) {
		configPath, err := filepath.Abs(m.configDir)
		if err != nil {
			return "", fmt.Errorf("resolve configuration directory for approvals: %w", err)
		}
		digest := sha256.Sum256([]byte(filepath.Clean(configPath)))
		return filepath.Join(stateRoot, "approvals", fmt.Sprintf("%x.json", digest)), nil
	}

	// An unusual PLONK_DIR can contain the normal state directory. In that
	// case, use Git's local metadata, which a fetched repository cannot supply
	// or modify. Fail closed when neither location is local-only.
	gitDir := filepath.Join(m.configDir, ".git")
	info, err := m.fs.Stat(gitDir)
	if err == nil && info.IsDir() {
		return filepath.Join(gitDir, "plonk", "approved-targets.json"), nil
	}
	if err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("inspect local Git metadata for approvals: %w", err)
	}
	return "", fmt.Errorf("cannot store target approvals outside configuration repository")
}

func pathIsWithin(root, candidate string) bool {
	root, rootErr := filepath.Abs(root)
	candidate, candidateErr := filepath.Abs(candidate)
	if rootErr != nil || candidateErr != nil {
		return false
	}
	rel, err := filepath.Rel(root, candidate)
	return err == nil && !relEscapes(rel)
}

// isApprovalStatePath checks both lexical and resolved containment so a HOME
// symlink cannot alias a repository-selected target onto the approval ledger.
func (m *DotfileManager) isApprovalStatePath(path string) bool {
	root := m.approvalStateRoot()
	if pathIsWithin(root, path) {
		return true
	}
	resolvedRoot, rootErr := m.fs.ResolvePath(root)
	resolvedPath, pathErr := m.fs.ResolvePath(path)
	return rootErr == nil && pathErr == nil && pathIsWithin(resolvedRoot, resolvedPath)
}

func (m *DotfileManager) targetApprovalKey(d Dotfile) (targetApproval, error) {
	expected := filepath.Clean(m.toTarget(d.Name))
	if err := m.validateManagedTarget(d.Name, d.Target); err != nil {
		return targetApproval{}, err
	}
	rel, err := filepath.Rel(m.homeDir, expected)
	if err != nil || rel == "." || relEscapes(rel) {
		return targetApproval{}, fmt.Errorf("target %s is outside home directory", d.Target)
	}
	resolved, err := m.fs.ResolvePath(expected)
	if err != nil {
		return targetApproval{}, fmt.Errorf("resolve target %s for approval: %w", d.Target, err)
	}
	home, err := m.fs.ResolvePath(m.homeDir)
	if err != nil {
		return targetApproval{}, err
	}
	resolvedRel, err := filepath.Rel(home, resolved)
	if err != nil || resolvedRel == "." || relEscapes(resolvedRel) {
		return targetApproval{}, fmt.Errorf("target %s resolves outside home directory", d.Target)
	}
	return targetApproval{
		Source:   filepath.ToSlash(d.Name),
		Path:     filepath.ToSlash(rel),
		Resolved: filepath.ToSlash(resolvedRel),
	}, nil
}

func (m *DotfileManager) loadTargetApprovals() (targetApprovalRecord, error) {
	record := targetApprovalRecord{Version: targetApprovalVersion}
	path, err := m.approvalPath()
	if err != nil {
		return record, err
	}
	data, err := m.fs.ReadFile(path)
	if os.IsNotExist(err) {
		return record, nil
	}
	if err != nil {
		return record, fmt.Errorf("read target approvals: %w", err)
	}
	if err := json.Unmarshal(data, &record); err != nil {
		return record, fmt.Errorf("parse target approvals: %w", err)
	}
	if record.Version != targetApprovalVersion {
		return record, fmt.Errorf("unsupported target approval version %d", record.Version)
	}
	return record, nil
}

func (m *DotfileManager) saveTargetApprovals(record targetApprovalRecord) error {
	path, err := m.approvalPath()
	if err != nil {
		return err
	}
	record.Version = targetApprovalVersion
	sort.Slice(record.Targets, func(i, j int) bool {
		if record.Targets[i].Path == record.Targets[j].Path {
			return record.Targets[i].Resolved < record.Targets[j].Resolved
		}
		return record.Targets[i].Path < record.Targets[j].Path
	})
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal target approvals: %w", err)
	}
	data = append(data, '\n')

	if err := m.fs.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("create target approval directory: %w", err)
	}
	tmpPath := path + ".tmp." + randomSuffix()
	if err := m.fs.WriteFile(tmpPath, data, 0600); err != nil {
		return fmt.Errorf("write target approvals: %w", err)
	}
	if err := m.fs.Rename(tmpPath, path); err != nil {
		_ = m.fs.Remove(tmpPath)
		return fmt.Errorf("replace target approvals: %w", err)
	}
	return nil
}

func (m *DotfileManager) repositoryBacked() (bool, error) {
	_, err := m.fs.Stat(filepath.Join(m.configDir, ".git"))
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, fmt.Errorf("inspect repository metadata: %w", err)
}

func (m *DotfileManager) targetApproved(d Dotfile) (bool, error) {
	key, err := m.targetApprovalKey(d)
	if err != nil {
		return false, err
	}
	repositoryBacked, err := m.repositoryBacked()
	if err != nil {
		return false, err
	}
	if !repositoryBacked {
		// A directory without local Git metadata has no repository controller;
		// its mappings remain locally authored and preserve legacy behavior.
		return true, nil
	}
	record, err := m.loadTargetApprovals()
	if err != nil {
		return false, err
	}
	for _, approved := range record.Targets {
		if approved == key {
			return true, nil
		}
	}
	return false, nil
}

func (m *DotfileManager) approveTarget(d Dotfile) error {
	backed, err := m.repositoryBacked()
	if err != nil || !backed {
		return err
	}
	key, err := m.targetApprovalKey(d)
	if err != nil {
		return err
	}
	record, err := m.loadTargetApprovals()
	if err != nil {
		return err
	}
	for i, approved := range record.Targets {
		if approved == key {
			return nil
		}
		if approved.Path == key.Path {
			record.Targets[i] = key
			return m.saveTargetApprovals(record)
		}
	}
	record.Targets = append(record.Targets, key)
	return m.saveTargetApprovals(record)
}

func (m *DotfileManager) requireApprovedExistingTarget(d Dotfile) error {
	approved, err := m.targetApproved(d)
	if err != nil {
		return err
	}
	if !approved {
		return fmt.Errorf("%w: %q", ErrTargetApprovalRequired, d.Target)
	}
	return nil
}

// ApproveExistingTarget records a single local decision without first reading
// the contents of that file or modifying the managed repository.
func (m *DotfileManager) ApproveExistingTarget(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("target path must be absolute")
	}
	files, err := m.List()
	if err != nil {
		return err
	}
	for _, d := range files {
		if d.Target != filepath.Clean(path) {
			continue
		}
		info, err := m.fs.Stat(d.Target)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || m.isConfigPath(d.Target) {
			return fmt.Errorf("target must be a regular file outside the configuration directory")
		}
		return m.approveTarget(d)
	}
	return fmt.Errorf("no managed target matches %q", path)
}
