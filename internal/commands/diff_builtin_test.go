// Copyright (c) 2025 Rich Haase
// Licensed under the MIT License. See LICENSE file in the project root for license information.

package commands

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestExecuteBuiltInDiff(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "managed")
	dest := filepath.Join(dir, "deployed")
	require.NoError(t, os.WriteFile(source, []byte("managed value\n"), 0600))
	require.NoError(t, os.WriteFile(dest, []byte("deployed value\n"), 0600))

	out, err := captureAuditOutput(t, func() error {
		return executeBuiltInDiff(context.Background(), source, dest)
	})
	require.NoError(t, err)
	require.Contains(t, out, "--- "+dest)
	require.Contains(t, out, "+++ "+source)
	require.Contains(t, out, "-deployed value")
	require.Contains(t, out, "+managed value")
}

func TestExecuteBuiltInDiffCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := executeBuiltInDiff(ctx, "unused-source", "unused-destination")
	require.ErrorIs(t, err, context.Canceled)
}
