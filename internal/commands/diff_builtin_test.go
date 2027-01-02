// Copyright (c) 2025 Rich Haase
// Licensed under the MIT License. See LICENSE file in the project root for license information.

package commands

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/richhaase/plonk/internal/dotfiles"
	"github.com/richhaase/plonk/internal/template"
	"github.com/stretchr/testify/require"
)

func TestExecuteBuiltInDiff(t *testing.T) {
	fs := dotfiles.NewMemoryFS()
	dm := dotfiles.NewDotfileManagerWithFS("/repo", "/home", nil, fs)
	d := dotfiles.Dotfile{Name: "rc", Source: "/repo/rc", Target: "/home/.rc"}
	for _, tc := range []struct{ managed, deployed string }{
		{"managed value\n", "deployed value\n"},
		{"managed\tvalue\r\n", "deployed\tvalue\r\n"},
		{"{{literal}}", "no final newline"},
	} {
		fs.Files[d.Source], fs.Files[d.Target] = []byte(tc.managed), []byte(tc.deployed)
		out, err := captureAuditOutput(t, func() error {
			return executeBuiltInDiff(context.Background(), dm, d)
		})
		require.NoError(t, err)
		require.Contains(t, out, "--- "+d.Target)
		require.Contains(t, out, "+++ "+d.Source)
		require.Contains(t, out, "-"+tc.deployed)
		require.Contains(t, out, "+"+tc.managed)
	}
}

func TestDiffDoesNotPrintBinaryOrControlBytes(t *testing.T) {
	fs := dotfiles.NewMemoryFS()
	dm := dotfiles.NewDotfileManagerWithFS("/repo", "/home", nil, fs)
	d := dotfiles.Dotfile{Name: "rc", Source: "/repo/rc", Target: "/home/.rc"}
	for _, path := range []string{d.Source, d.Target} {
		for _, unsafe := range []string{"\x00", "\xff", "\x1b[31m", "\u009b", "\r", "\b"} {
			fs.Files[d.Source], fs.Files[d.Target] = []byte("managed"), []byte("deployed")
			fs.Files[path] = []byte("text\n" + unsafe + "hidden")
			out, err := captureAuditOutput(t, func() error {
				return executeBuiltInDiff(context.Background(), dm, d)
			})
			require.NoError(t, err)
			require.Equal(t, "Binary files /home/.rc and /repo/rc differ\n", out)
		}
	}
}

func TestDiffIgnoresLegacyToolAndQuotesNames(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PLONK_DIR", dir)
	name := "rc\x1b[31m"
	marker := filepath.Join(home, "ran")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plonk.yaml"), []byte("diff_tool: touch "+marker+"\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("managed\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(home, "."+name), []byte("deployed\n"), 0600))
	out, err := captureAuditOutput(t, func() error { return runDiff(auditCommand(), nil) })
	require.NoError(t, err)
	require.NoFileExists(t, marker)
	require.NotContains(t, out, "\x1b")
	require.Contains(t, out, "-deployed\n+managed")
}

func TestDiffConfinesBothReads(t *testing.T) {
	home, dir, outside := t.TempDir(), t.TempDir(), t.TempDir()
	dm := dotfiles.NewDotfileManager(dir, home, nil)
	other := filepath.Join(outside, "other")
	require.NoError(t, os.WriteFile(other, []byte("outside"), 0600))
	for _, name := range []string{"rc", "rc.tmpl"} {
		d := dotfiles.Dotfile{Name: name, Source: filepath.Join(dir, name), Target: filepath.Join(home, "."+name)}
		for _, path := range []string{d.Source, d.Target} {
			for _, p := range []string{d.Source, d.Target} {
				if p == path {
					require.NoError(t, os.Symlink(other, p))
				} else {
					require.NoError(t, os.WriteFile(p, []byte("inside"), 0600))
				}
			}
			out, err := captureAuditOutput(t, func() error {
				return executeBuiltInDiff(context.Background(), dm, d)
			})
			require.Error(t, err)
			require.Empty(t, out)
			require.NoError(t, os.Remove(d.Source))
			require.NoError(t, os.Remove(d.Target))
		}
	}
}

func TestDiffMasksTemplateInMemory(t *testing.T) {
	for _, tc := range []struct {
		name     string
		source   string
		resolver template.SecretResolver
	}{
		{
			name:     "Keychain",
			source:   "key={{keychain:svc/account}}\n",
			resolver: template.NewMockSecretResolver(template.ProviderKeychain, map[string]string{"svc/account": "new-secret"}),
		},
		{
			name:     "explicit environment",
			source:   "key={{env:API_KEY}}\n",
			resolver: template.NewMockSecretResolver(template.ProviderEnv, map[string]string{"API_KEY": "new-secret"}),
		},
		{
			name:     "legacy environment",
			source:   "key={{API_KEY}}\n",
			resolver: template.NewMockSecretResolver(template.ProviderEnv, map[string]string{"API_KEY": "new-secret"}),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := dotfiles.NewMemoryFS()
			dm := dotfiles.NewDotfileManagerWithFS("/repo", "/home", nil, fs)
			d := dotfiles.Dotfile{Name: "rc.tmpl", Source: "/repo/rc.tmpl", Target: "/home/.rc"}
			fs.Files[d.Source] = []byte(tc.source)
			fs.Files[d.Target] = []byte("key=old-secret\n")
			dm.SetResolvers(tc.resolver)
			out, err := captureAuditOutput(t, func() error {
				return executeBuiltInDiff(context.Background(), dm, d)
			})
			require.NoError(t, err)
			require.Contains(t, out, "+++ "+d.Source)
			require.Contains(t, out, template.RedactedMarker)
			require.NotContains(t, out, "old-secret")
			require.NotContains(t, out, "new-secret")
		})
	}
}

func TestExecuteBuiltInDiffCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := executeBuiltInDiff(ctx, nil, dotfiles.Dotfile{})
	require.ErrorIs(t, err, context.Canceled)
}
