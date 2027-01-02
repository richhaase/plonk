// Copyright (c) 2025 Rich Haase
// Licensed under the MIT License. See LICENSE file in the project root for license information.

package dotfiles

import (
	"fmt"
	"os"
)

// Reconcile returns the sync status of all managed dotfiles
func (m *DotfileManager) Reconcile() ([]DotfileStatus, error) {
	return m.reconcile(true)
}

// ReconcileContent ignores deployment modes when syncing edits back to the
// repository. Permission repairs belong to apply, never to reverse sync.
func (m *DotfileManager) ReconcileContent() ([]DotfileStatus, error) {
	return m.reconcile(false)
}

func (m *DotfileManager) reconcile(checkPermissions bool) ([]DotfileStatus, error) {
	dotfiles, err := m.List()
	if err != nil {
		return nil, err
	}

	var statuses []DotfileStatus
	for _, d := range dotfiles {
		state, err := m.getState(d, checkPermissions)
		if err != nil {
			// Collect per-file errors instead of aborting; one broken file
			// should not prevent status/diff/apply from reporting on others.
			statuses = append(statuses, DotfileStatus{
				Dotfile: d,
				State:   SyncStateError,
				Error:   err,
			})
			continue
		}
		statuses = append(statuses, DotfileStatus{
			Dotfile: d,
			State:   state,
		})
	}

	return statuses, nil
}

// getState determines the sync state of a single dotfile
func (m *DotfileManager) getState(d Dotfile, checkPermissions bool) (SyncState, error) {
	if m.isConfigPath(d.Target) {
		return SyncStateError, fmt.Errorf("cannot deploy into config directory: %s", d.Target)
	}
	// Check if target exists
	info, err := m.fs.Stat(d.Target)
	if err != nil {
		if os.IsNotExist(err) {
			return SyncStateMissing, nil
		}
		return "", err
	}

	// Merely introducing a repository path must not authorize reading the
	// corresponding existing HOME file. Local add/apply operations create the
	// approval record used here.
	approved, err := m.targetApproved(d)
	if err != nil {
		return "", err
	}
	if !approved {
		return SyncStatePending, nil
	}

	// Target exists, check if drifted
	drifted, err := m.IsDrifted(d)
	if err != nil {
		return "", err
	}

	if drifted {
		return SyncStateDrifted, nil
	}

	if !checkPermissions {
		return SyncStateManaged, nil
	}

	// Explicit modes and the confidentiality cap for rendered values participate
	// in permission drift detection so apply repairs existing permissive targets.
	mode, enforced, err := m.desiredDeployModeFor(d)
	if err != nil {
		return "", err
	}
	if enforced && info.Mode().Perm() != mode {
		return SyncStateDrifted, nil
	}

	return SyncStateManaged, nil
}
