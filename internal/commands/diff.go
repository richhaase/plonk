// Copyright (c) 2025 Rich Haase
// Licensed under the MIT License. See LICENSE file in the project root for license information.

package commands

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/hexops/gotextdiff"
	"github.com/hexops/gotextdiff/myers"
	"github.com/hexops/gotextdiff/span"
	"github.com/richhaase/plonk/internal/config"
	"github.com/richhaase/plonk/internal/dotfiles"
	"github.com/richhaase/plonk/internal/output"
	"github.com/spf13/cobra"
)

var diffCmd = &cobra.Command{
	GroupID: "inspect",
	Use:     "diff [file]",
	Short:   "Show differences for drifted dotfiles",
	Long: `Show differences between source and deployed dotfiles that have drifted.

With no arguments, shows content and enforced permission differences.
Environment and Keychain values are masked by default. Use --public-env only for
environment variables whose values are safe to include in terminal output.
With a file argument, shows diff for that specific file only.

Examples:
  plonk diff                # Show all drifted files
  plonk diff ~/.vimrc       # Show diff for specific file
  plonk diff vimrc          # Use config name directly`,
	Args:         cobra.MaximumNArgs(1),
	RunE:         runDiff,
	SilenceUsage: true,
}

func init() {
	diffCmd.Flags().StringSlice(
		"public-env",
		nil,
		"allow these non-secret environment variables to appear in diff output",
	)
	rootCmd.AddCommand(diffCmd)
	diffCmd.Flags().Bool("approve", false, "approve one existing target for inspection without deploying it")
}

func runDiff(cmd *cobra.Command, args []string) error {
	homeDir, err := config.GetHomeDir()
	if err != nil {
		return fmt.Errorf("cannot determine home directory: %w", err)
	}
	configDir := config.GetDefaultConfigDirectory()
	cfg, err := config.Load(configDir)
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}

	var approve bool
	if cmd.Flags().Changed("approve") {
		approve, err = cmd.Flags().GetBool("approve")
		if err != nil {
			return err
		}
	}
	if approve && (len(args) != 1 || !filepath.IsAbs(args[0])) {
		return fmt.Errorf("--approve requires one absolute target path")
	}

	// Inspect the same permission policy used by apply and status.
	dm, err := dotfiles.NewConfiguredManager(configDir, homeDir, cfg)
	if err == nil && approve {
		err = dm.ApproveExistingTarget(args[0])
	}
	if err != nil {
		return err
	}
	if cmd.Flags().Changed("public-env") {
		names, err := cmd.Flags().GetStringSlice("public-env")
		if err != nil {
			return err
		}
		dm.SetPublicDiffEnvironment(names)
	}
	driftedFiles, err := driftedStatuses(dm.Reconcile())
	if err != nil {
		return fmt.Errorf("failed to get drifted files: %w", err)
	}

	if len(driftedFiles) == 0 {
		output.Println("No drifted dotfiles found")
		return nil
	}

	// Filter by argument if provided
	if len(args) > 0 {
		filtered := filterDriftedStatus(args[0], driftedFiles)
		if filtered == nil {
			return fmt.Errorf("dotfile not found or not drifted: %s", diffLabel(args[0]))
		}
		driftedFiles = []dotfiles.DotfileStatus{*filtered}
	}

	// Execute diff for each drifted file
	var diffErrors []string
	for _, status := range driftedFiles {
		actual, desired, modeDrift, err := dm.PermissionDrift(status.Dotfile)
		if err != nil {
			diffErrors = append(diffErrors, diffLabel(status.Name))
			output.PrintAction("error", diffLabel(status.Target), diffLabel(err.Error()))
			continue
		}
		if modeDrift {
			output.PrintAction("drifted", diffLabel(status.Target), fmt.Sprintf("permissions %04o -> %04o; run plonk apply to reconcile", actual, desired))
		}
		contentDrift, err := dm.IsDrifted(status.Dotfile)
		if err != nil {
			diffErrors = append(diffErrors, diffLabel(status.Name))
			output.PrintAction("error", diffLabel(status.Target), diffLabel(err.Error()))
			continue
		}
		if !contentDrift {
			continue
		}
		if err := executeBuiltInDiff(cmd.Context(), dm, status.Dotfile); err != nil {
			fmt.Fprintf(os.Stderr, "Error showing diff for %s: %s\n", diffLabel(status.Name), diffLabel(err.Error()))
			diffErrors = append(diffErrors, diffLabel(status.Name))
		}
	}

	if len(diffErrors) > 0 {
		return fmt.Errorf("failed to show diff for %d file(s): %v", len(diffErrors), diffErrors)
	}
	return nil
}

// getDriftedDotfileStatuses reconciles dotfiles and returns only drifted ones.
// Files that failed reconciliation are reported to stderr so users know
// why certain files are absent from the diff output.
func getDriftedDotfileStatuses(cfg *config.Config, configDir, homeDir string) ([]dotfiles.DotfileStatus, error) {
	// Reverse sync concerns content only; permission policy belongs to apply.
	dm := dotfiles.NewDotfileManager(configDir, homeDir, cfg.IgnorePatterns)
	return driftedStatuses(dm.ReconcileContent())
}

func driftedStatuses(statuses []dotfiles.DotfileStatus, err error) ([]dotfiles.DotfileStatus, error) {
	if err != nil {
		return nil, err
	}

	var drifted []dotfiles.DotfileStatus
	var errorCount int
	for _, s := range statuses {
		switch s.State {
		case dotfiles.SyncStateDrifted:
			drifted = append(drifted, s)
		case dotfiles.SyncStatePending:
			fmt.Fprintf(os.Stderr, "Skipping %s: review the mapping before using plonk diff --approve with the absolute target path\n", diffLabel(s.Target))
			errorCount++
		case dotfiles.SyncStateError:
			fmt.Fprintf(os.Stderr, "Warning: could not check %s: %s\n", diffLabel(s.Name), diffLabel(s.Error.Error()))
			errorCount++
		}
	}

	if errorCount > 0 && len(drifted) == 0 {
		return nil, fmt.Errorf("%d file(s) could not be checked for drift", errorCount)
	}

	return drifted, nil
}

// filterDriftedStatus finds a specific drifted file from the list
func filterDriftedStatus(arg string, driftedFiles []dotfiles.DotfileStatus) *dotfiles.DotfileStatus {
	// Normalize the argument path
	argPath, err := normalizePath(arg)
	if err != nil {
		// If we can't normalize, we won't find a match
		return nil
	}

	for i := range driftedFiles {
		status := &driftedFiles[i]
		// Compare against the target path
		if status.Target != "" {
			targetPath, err := normalizePath(status.Target)
			if err != nil {
				continue
			}
			if targetPath == argPath {
				return status
			}
		}
		// Also check against the Name for shorthand matching (e.g., "vimrc" for ~/.vimrc)
		// For template files, also match without the .tmpl suffix (e.g., "gitconfig" matches "gitconfig.tmpl")
		if status.Name == arg || strings.TrimSuffix(status.Name, ".tmpl") == arg {
			return status
		}
	}
	return nil
}

// Keep ordinary paths readable, but quote untrusted names and diagnostics that
// could insert new lines or terminal commands.
func diffLabel(s string) string {
	if !utf8.ValidString(s) || strings.IndexFunc(s, func(r rune) bool { return !strconv.IsPrint(r) }) >= 0 {
		return strconv.Quote(s)
	}
	return s
}

// Permit tabs and Unix or Windows line endings. Treat binary data and terminal
// controls on either side as non-displayable, including UTF-8 encoded C1 codes.
func displayableDiff(data []byte) bool {
	if !utf8.Valid(data) {
		return false
	}
	for i, r := range string(data) {
		if r == '\n' || r == '\t' || (r == '\r' && i+1 < len(data) && data[i+1] == '\n') {
			continue
		}
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// The deployed file is on the left, the managed source on the right.
func executeBuiltInDiff(ctx context.Context, dm *dotfiles.DotfileManager, d dotfiles.Dotfile) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("diff canceled: %w", err)
	}
	managed, deployed, err := dm.DiffContents(d)
	if err != nil {
		return err
	}
	dest, source := diffLabel(d.Target), diffLabel(d.Source)
	if !displayableDiff(deployed) || !displayableDiff(managed) {
		_, err := fmt.Fprintf(os.Stdout, "Binary files %s and %s differ\n", dest, source)
		return err
	}

	before := string(deployed)
	edits := myers.ComputeEdits(span.URIFromPath(dest), before, string(managed))
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("diff canceled: %w", err)
	}
	unified := gotextdiff.ToUnified(dest, source, before, edits)
	if _, err := fmt.Fprint(os.Stdout, unified); err != nil {
		return fmt.Errorf("failed to write diff: %w", err)
	}
	return nil
}

// expandHome expands ~ to home directory
func expandHome(path string) string {
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

// normalizePath resolves a path to its absolute form, handling ~, $HOME, and relative paths
func normalizePath(path string) (string, error) {
	// First expand any environment variables (e.g., $HOME, $ZSHPATH)
	path = os.ExpandEnv(path)

	// Then expand tilde
	path = expandHome(path)

	// Finally, convert to absolute path (handles relative paths)
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("failed to resolve path %s: %w", path, err)
	}

	// Clean the path to remove any redundant elements
	return filepath.Clean(absPath), nil
}
