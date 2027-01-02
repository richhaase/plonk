// Copyright (c) 2025 Rich Haase
// Licensed under the MIT License. See LICENSE file in the project root for license information.

package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/richhaase/plonk/internal/testutil"
)

func TestLoad_MissingFile(t *testing.T) {
	// Test zero-config behavior - missing file should return defaults
	tempDir := testutil.NewTestConfig(t, "")

	cfg, err := Load(tempDir)
	if err != nil {
		t.Fatalf("Load with missing file should not error, got: %v", err)
	}

	// Check all defaults are applied
	if cfg.DefaultManager != "brew" {
		t.Errorf("Expected default manager 'brew', got %s", cfg.DefaultManager)
	}
	if cfg.OperationTimeout != 300 {
		t.Errorf("Expected operation timeout 300, got %d", cfg.OperationTimeout)
	}
	if cfg.DotfileTimeout != 60 {
		t.Errorf("Expected dotfile timeout 60, got %d", cfg.DotfileTimeout)
	}
	if len(cfg.ExpandDirectories) != 1 {
		t.Errorf("Expected 1 expand directory, got %d", len(cfg.ExpandDirectories))
	}
	if len(cfg.IgnorePatterns) != 29 {
		t.Errorf("Expected 29 ignore patterns, got %d", len(cfg.IgnorePatterns))
	}
	// Check default dotfiles unmanaged filters
	if len(cfg.Dotfiles.UnmanagedFilters) == 0 {
		t.Error("Expected default unmanaged filters to be set")
	}

}

func TestLoad_ValidConfig(t *testing.T) {
	configContent := `
default_manager: brew
operation_timeout: 600
dotfile_timeout: 120
expand_directories:
  - .vim
  - .emacs.d
ignore_patterns:
  - "*.log"
  - "*.cache"
`
	tempDir := testutil.NewTestConfig(t, configContent)

	cfg, err := Load(tempDir)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	// Verify loaded values
	if cfg.DefaultManager != "brew" {
		t.Errorf("Expected default manager 'brew', got %s", cfg.DefaultManager)
	}
	if cfg.OperationTimeout != 600 {
		t.Errorf("Expected operation timeout 600, got %d", cfg.OperationTimeout)
	}
	if cfg.DotfileTimeout != 120 {
		t.Errorf("Expected dotfile timeout 120, got %d", cfg.DotfileTimeout)
	}

	expectedDirs := []string{".vim", ".emacs.d"}
	if !reflect.DeepEqual(cfg.ExpandDirectories, expectedDirs) {
		t.Errorf("Expected expand directories %v, got %v", expectedDirs, cfg.ExpandDirectories)
	}

	expectedPatterns := []string{"*.log", "*.cache"}
	if !reflect.DeepEqual(cfg.IgnorePatterns, expectedPatterns) {
		t.Errorf("Expected ignore patterns %v, got %v", expectedPatterns, cfg.IgnorePatterns)
	}
}

func TestLegacyDiffToolIgnored(t *testing.T) {
	for _, legacy := range []string{
		"diff_tool: delta\n",
		"defaults: &defaults\n  diff_tool: delta\n<<: *defaults\n",
	} {
		content := legacy + "operation_timeout: 600\n"
		dir := testutil.NewTestConfig(t, content)
		loaded, err := Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := Parse([]byte(content))
		if err != nil {
			t.Fatal(err)
		}
		if loaded.OperationTimeout != 600 || parsed.OperationTimeout != 600 {
			t.Fatal("legacy diff_tool interfered with other settings")
		}
	}
}

func TestLoad_PartialConfig(t *testing.T) {
	// Test that unspecified fields get defaults
	configContent := `
default_manager: cargo
operation_timeout: 400
`
	tempDir := testutil.NewTestConfig(t, configContent)

	cfg, err := Load(tempDir)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	// Check specified values
	if cfg.DefaultManager != "cargo" {
		t.Errorf("Expected default manager 'cargo', got %s", cfg.DefaultManager)
	}
	if cfg.OperationTimeout != 400 {
		t.Errorf("Expected operation timeout 400, got %d", cfg.OperationTimeout)
	}

	// Check defaults for unspecified values
	if cfg.DotfileTimeout != 60 {
		t.Errorf("Expected default dotfile timeout 60, got %d", cfg.DotfileTimeout)
	}
	if len(cfg.ExpandDirectories) != 1 {
		t.Errorf("Expected default expand directories, got %d items", len(cfg.ExpandDirectories))
	}
	if len(cfg.IgnorePatterns) != 29 {
		t.Errorf("Expected default ignore patterns, got %d items", len(cfg.IgnorePatterns))
	}
	// Check default dotfiles unmanaged filters
	if len(cfg.Dotfiles.UnmanagedFilters) == 0 {
		t.Error("Expected default unmanaged filters to be set")
	}
}

func TestLoad_InvalidManager(t *testing.T) {
	// Write config with invalid manager
	configContent := `
default_manager: invalid_manager
`
	tempDir := testutil.NewTestConfig(t, configContent)

	_, err := Load(tempDir)
	if err == nil {
		t.Error("Expected validation error for invalid manager")
	}
}

func TestLoad_CustomManagerNotValid(t *testing.T) {
	// Custom managers are no longer supported - only hardcoded managers are valid
	configContent := `
default_manager: custom-manager
`
	tempDir := testutil.NewTestConfig(t, configContent)

	_, err := Load(tempDir)
	if err == nil {
		t.Error("Expected validation error for custom default_manager (not a supported manager)")
	}
}

func TestLoad_UnknownFieldsIgnored(t *testing.T) {
	// Unknown fields in YAML (like legacy 'managers:') are silently ignored
	configContent := `
default_manager: brew
managers:
  npm:
    install:
      command: ["npm", "install", "-g"]
`
	tempDir := testutil.NewTestConfig(t, configContent)

	cfg, err := Load(tempDir)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	// default_manager should be brew (what we specified in the config)
	if cfg.DefaultManager != "brew" {
		t.Errorf("Expected default_manager 'brew', got %s", cfg.DefaultManager)
	}
}

func TestLoad_InvalidTimeout(t *testing.T) {
	tests := []struct {
		name    string
		content string
	}{
		{
			name: "negative operation timeout",
			content: `
operation_timeout: -1
`,
		},
		{
			name: "operation timeout too large",
			content: `
operation_timeout: 3601
`,
		},
		{
			name: "dotfile timeout too large",
			content: `
dotfile_timeout: 601
`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tempDir := testutil.NewTestConfig(t, tc.content)

			_, err := Load(tempDir)
			if err == nil {
				t.Error("Expected validation error for invalid timeout")
			}
		})
	}
}

func TestLoad_InvalidYAML(t *testing.T) {
	// Write invalid YAML
	configContent := `
default_manager: [this is not valid yaml
`
	tempDir := testutil.NewTestConfig(t, configContent)

	_, err := Load(tempDir)
	if err == nil {
		t.Error("Expected error for invalid YAML")
	}
}

func TestLoadWithDefaults(t *testing.T) {
	// Test that LoadWithDefaults always returns a config
	tempDir := t.TempDir()

	// Case 1: Missing file
	cfg := LoadWithDefaults(tempDir)
	if cfg == nil {
		t.Fatal("LoadWithDefaults should never return nil")
	}
	if cfg.DefaultManager != "brew" {
		t.Error("Should return defaults for missing file")
	}

	// Case 2: Invalid file - create new temp directory with invalid config
	invalidTempDir := testutil.NewTestConfig(t, "invalid: [yaml")

	cfg = LoadWithDefaults(invalidTempDir)

	if cfg == nil {
		t.Fatal("LoadWithDefaults should never return nil")
	}
	if cfg.DefaultManager != "brew" {
		t.Error("Should return defaults for invalid file")
	}
}

func TestConfig_DirectFieldAccess(t *testing.T) {
	cfg := &Config{
		DefaultManager:    "npm",
		OperationTimeout:  500,
		DotfileTimeout:    100,
		ExpandDirectories: []string{".config", ".vim"},
		IgnorePatterns:    []string{"*.tmp", "*.log"},
	}

	// Test all getter methods
	if cfg.DefaultManager != "npm" {
		t.Error("DefaultManager returned wrong value")
	}
	if cfg.OperationTimeout != 500 {
		t.Error("OperationTimeout returned wrong value")
	}
	if cfg.DotfileTimeout != 100 {
		t.Error("DotfileTimeout returned wrong value")
	}

	dirs := cfg.ExpandDirectories
	if len(dirs) != 2 || dirs[0] != ".config" {
		t.Error("ExpandDirectories returned wrong value")
	}

	patterns := cfg.IgnorePatterns
	if len(patterns) != 2 || patterns[0] != "*.tmp" {
		t.Error("IgnorePatterns returned wrong value")
	}
}

func TestConfig_Resolve(t *testing.T) {
	cfg := &Config{
		DefaultManager: "uv",
	}

	// Config should work directly without resolution
	if cfg.DefaultManager != "uv" {
		t.Error("Config should work directly")
	}
}

func TestLoad_DotfilesConfig(t *testing.T) {
	// Write config with dotfiles section
	configContent := `
default_manager: brew
dotfiles:
  unmanaged_filters:
    - "*.log"
    - "**/node_modules/**"
    - "**/*-*-*-*-*/**"
`
	tempDir := testutil.NewTestConfig(t, configContent)

	cfg, err := Load(tempDir)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	// Verify dotfiles configuration is loaded
	expectedFilters := []string{"*.log", "**/node_modules/**", "**/*-*-*-*-*/**"}
	if !reflect.DeepEqual(cfg.Dotfiles.UnmanagedFilters, expectedFilters) {
		t.Errorf("Expected unmanaged filters %v, got %v", expectedFilters, cfg.Dotfiles.UnmanagedFilters)
	}
}

func TestLoad_EmptyDotfilesConfig(t *testing.T) {
	// Write config with empty dotfiles section
	configContent := `
default_manager: brew
dotfiles:
  unmanaged_filters: []
`
	tempDir := testutil.NewTestConfig(t, configContent)

	cfg, err := Load(tempDir)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	// Verify empty unmanaged filters
	if len(cfg.Dotfiles.UnmanagedFilters) != 0 {
		t.Errorf("Expected empty unmanaged filters, got %d items", len(cfg.Dotfiles.UnmanagedFilters))
	}
}

func TestLoad_BackwardCompatibility(t *testing.T) {
	// Test that configs without dotfiles section still work
	// Write old-style config without dotfiles section
	configContent := `
default_manager: brew
ignore_patterns:
  - "*.tmp"
  - ".DS_Store"
`
	tempDir := testutil.NewTestConfig(t, configContent)

	cfg, err := Load(tempDir)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	// Verify defaults are applied for dotfiles section
	if len(cfg.Dotfiles.UnmanagedFilters) == 0 {
		t.Error("Expected default unmanaged filters to be applied")
	}

	// Verify ignore patterns still work
	expectedPatterns := []string{"*.tmp", ".DS_Store"}
	if !reflect.DeepEqual(cfg.IgnorePatterns, expectedPatterns) {
		t.Errorf("Expected ignore patterns %v, got %v", expectedPatterns, cfg.IgnorePatterns)
	}
}

func TestLoadFromPath_PermissionError(t *testing.T) {
	// Skip on Windows where file permissions work differently
	if os.Getenv("GOOS") == "windows" {
		t.Skip("Skipping permission test on Windows")
	}

	tempDir := testutil.NewTestConfig(t, "test: data")

	// Create file with no read permission
	configPath := filepath.Join(tempDir, "plonk.yaml")
	if err := os.Chmod(configPath, 0000); err != nil {
		t.Fatal(err)
	}

	_, err := LoadFromPath(configPath)
	if err == nil {
		t.Error("Expected error for unreadable file")
	}
}

func TestAutoCommitEnabledDefault(t *testing.T) {
	cfg := &Config{}
	if !cfg.AutoCommitEnabled() {
		t.Error("expected auto-commit to be enabled by default (nil)")
	}
}

func TestAutoCommitEnabledExplicitTrue(t *testing.T) {
	val := true
	cfg := &Config{Git: GitConfig{AutoCommit: &val}}
	if !cfg.AutoCommitEnabled() {
		t.Error("expected auto-commit to be enabled when explicitly true")
	}
}

func TestAutoCommitEnabledExplicitFalse(t *testing.T) {
	val := false
	cfg := &Config{Git: GitConfig{AutoCommit: &val}}
	if cfg.AutoCommitEnabled() {
		t.Error("expected auto-commit to be disabled when explicitly false")
	}
}

func TestGitConfigYAMLRoundTrip(t *testing.T) {
	yaml := `git:
  auto_commit: false
`
	tempDir := testutil.NewTestConfig(t, yaml)
	cfg, err := Load(tempDir)
	if err != nil {
		t.Fatalf("failed to load config: %v", err)
	}
	if cfg.AutoCommitEnabled() {
		t.Error("expected auto-commit to be disabled after loading YAML with auto_commit: false")
	}
}

func TestLoadRejectsConfigSymlink(t *testing.T) {
	parent := t.TempDir()
	configDir := filepath.Join(parent, "repo")
	if err := os.Mkdir(configDir, 0755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(parent, "outside.yaml")
	if err := os.WriteFile(target, []byte("operation_timeout: 600\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../outside.yaml", filepath.Join(configDir, "plonk.yaml")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	if _, err := Load(configDir); err == nil {
		t.Fatal("Load followed plonk.yaml symlink")
	}
}
