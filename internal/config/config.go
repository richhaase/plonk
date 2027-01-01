// Copyright (c) 2025 Rich Haase
// Licensed under the MIT License. See LICENSE file in the project root for license information.

package config

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/go-playground/validator/v10"
	"github.com/richhaase/plonk/internal/controlfile"
	"gopkg.in/yaml.v3"
)

const configFileName = "plonk.yaml"

var (
	validatorOnce    sync.Once
	cachedValidator  *validator.Validate
	validatorInitErr error
)

// GitConfig contains git-related configuration
type GitConfig struct {
	AutoCommit *bool `yaml:"auto_commit,omitempty"`
}

// Config represents the plonk configuration
type Config struct {
	DefaultManager    string    `yaml:"default_manager,omitempty" validate:"omitempty,validmanager"`
	OperationTimeout  int       `yaml:"operation_timeout,omitempty" validate:"omitempty,min=0,max=3600"`
	DotfileTimeout    int       `yaml:"dotfile_timeout,omitempty" validate:"omitempty,min=0,max=600"`
	ExpandDirectories []string  `yaml:"expand_directories,omitempty"`
	IgnorePatterns    []string  `yaml:"ignore_patterns,omitempty"`
	Dotfiles          Dotfiles  `yaml:"dotfiles,omitempty"`
	Git               GitConfig `yaml:"git,omitempty"`
}

// AutoCommitEnabled returns whether auto-commit is enabled.
// Defaults to true if not explicitly set.
func (c *Config) AutoCommitEnabled() bool {
	if c.Git.AutoCommit == nil {
		return true
	}
	return *c.Git.AutoCommit
}

// DotfileRule configures per-dotfile deployment overrides.
type DotfileRule struct {
	Name string `yaml:"name,omitempty" validate:"required"`
	Mode string `yaml:"mode,omitempty" validate:"omitempty,filemode"`
}

// Dotfiles contains dotfile-specific configuration
type Dotfiles struct {
	UnmanagedFilters []string      `yaml:"unmanaged_filters,omitempty"`
	Rules            []DotfileRule `yaml:"rules,omitempty" validate:"omitempty,dive"`
}

// DeployModes returns a map of dotfile name to its configured deploy mode.
// Rules without an explicit mode are omitted. Modes have already been
// validated as octal file permissions during config loading, so parsing here
// cannot fail for a config that passed validation.
func (d Dotfiles) DeployModes() (map[string]os.FileMode, error) {
	modes := make(map[string]os.FileMode, len(d.Rules))
	for _, r := range d.Rules {
		if r.Mode == "" {
			continue
		}
		v, err := strconv.ParseUint(r.Mode, 8, 16)
		if err != nil {
			return nil, fmt.Errorf("invalid deploy mode %q for dotfile %q: %w", r.Mode, r.Name, err)
		}
		modes[r.Name] = os.FileMode(v)
	}
	return modes, nil
}

// defaultConfig holds the default configuration values
var defaultConfig = Config{
	DefaultManager:   "brew",
	OperationTimeout: 300, // 5 minutes
	DotfileTimeout:   60,  // 1 minute
	ExpandDirectories: []string{
		".config",
	},
	IgnorePatterns: []string{
		// System files
		".DS_Store",
		".Trash",
		".CFUserTextEncoding",
		".cups",

		// Version control
		".git",

		// Backup/temp files
		"*.backup",
		"*.tmp",
		"*.swp",

		// Plonk files
		"plonk.lock",

		// Tool caches/data (usually not meant to be tracked)
		".cache",
		".npm",
		".gem",
		".cargo",
		".rustup",
		".bundle",
		".local",
		".ollama",

		// History files
		"*_history",
		"*.lesshst",

		// Application data
		".cursor",
		".lima",
		".colima",
		".cdk",
		".magefile",

		// Security sensitive (should be managed separately)
		".ssh",
		".gnupg",

		// Tokens and auth
		"*_token",
		"*.pem",
		"*.key",
	},
	Dotfiles: Dotfiles{
		UnmanagedFilters: []string{
			// File patterns for unmanaged filtering only
			"*.log",
			"*.lock",
			"*.db",
			"*.cache",
			"*.map",
			"*.pid",
			"*.sock",
			"*.socket",
			"*.sqlite",
			"*.sqlite3",
			"*.wasm",
			"*.idx",
			"*.pack",

			// Directory patterns
			"**/node_modules/**",
			"**/plugins/**",
			"**/extensions/**",
			"**/__pycache__/**",
			"**/logs/**",
			"**/tmp/**",
			"**/temp/**",
			"**/dist/**",
			"**/build/**",
			"**/out/**",
			"**/.git/**",

			// Cache patterns
			"**/*cache*/**",
			"**/Cache/**",
			"**/Caches/**",

			// UUID-like directory patterns (generic for extensions, etc.)
			"**/*-*-*-*-*/**",

			// State/session patterns
			"**/*state*",
			"**/*session*",
			"**/*State*",

			// Git internals
			"**/.git*",
			"**/hooks/**",
			"**/objects/**",
			"**/refs/**",

			// Tool-specific patterns
			"**/spec/**",
			"**/test/**",
			"**/tests/**",
			"**/assets/**",
			"**/tools/**",
		},
	},
}

// getValidator returns the cached validator instance, initializing it on first use.
func getValidator() (*validator.Validate, error) {
	validatorOnce.Do(func() {
		cachedValidator = validator.New()
		validatorInitErr = RegisterValidators(cachedValidator)
	})
	return cachedValidator, validatorInitErr
}

// Load reads and validates configuration from the standard location
func Load(configDir string) (*Config, error) {
	configPath := filepath.Join(configDir, configFileName)
	return LoadFromPath(configPath)
}

// LoadFromPath reads and validates configuration from a specific path
func LoadFromPath(configPath string) (*Config, error) {
	// Start with a copy of defaults
	cfg := defaultConfig

	// Read file if it exists
	data, err := ReadRawFromPath(configPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// Zero-config: return defaults if file doesn't exist
			return &cfg, nil
		}
		return nil, err
	}

	// Unmarshal YAML over defaults
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}

	return validateConfig(&cfg)
}

// ReadRawFromPath reads a bounded, regular configuration file without
// following a final symlink.
func ReadRawFromPath(configPath string) ([]byte, error) {
	return controlfile.ReadFile(filepath.Dir(configPath), filepath.Base(configPath), controlfile.MaxConfigBytes)
}

// Exists reports whether plonk.yaml exists as a regular file in configDir.
func Exists(configDir string) (bool, error) {
	return controlfile.Exists(configDir, configFileName)
}

// Write atomically writes plonk.yaml without following an existing symlink.
func Write(configDir string, data []byte) error {
	if int64(len(data)) > controlfile.MaxConfigBytes {
		return fmt.Errorf("configuration exceeds maximum size of %d bytes", controlfile.MaxConfigBytes)
	}
	return controlfile.WriteFile(configDir, configFileName, data, 0644)
}

// Parse validates edited YAML and returns it with defaults for unset fields.
// Unlike LoadFromPath, it starts from an empty config so deleting a nested
// setting in the editor retains the existing edit/save behavior.
func Parse(data []byte) (*Config, error) {
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("invalid YAML: %w", err)
	}
	return validateConfig(&cfg)
}

func validateConfig(cfg *Config) (*Config, error) {
	ApplyDefaults(cfg)
	validate, err := getValidator()
	if err != nil {
		return nil, err
	}
	if err := validate.Struct(cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// LoadWithDefaults provides zero-config behavior matching current LoadConfigWithDefaults
func LoadWithDefaults(configDir string) *Config {
	cfg, err := Load(configDir)
	if err != nil {
		// Log warning so users know their config was ignored
		log.Printf("Warning: failed to load config from %s, using defaults: %v", configDir, err)
		// Return copy of defaults on any error
		defaultCopy := defaultConfig
		return &defaultCopy
	}
	return cfg
}

// ApplyDefaults applies default values to a config for any unset fields.
// This is the single source of truth for default application.
func ApplyDefaults(cfg *Config) {
	if cfg.DefaultManager == "" {
		cfg.DefaultManager = defaultConfig.DefaultManager
	}
	if cfg.OperationTimeout == 0 {
		cfg.OperationTimeout = defaultConfig.OperationTimeout
	}
	if cfg.DotfileTimeout == 0 {
		cfg.DotfileTimeout = defaultConfig.DotfileTimeout
	}
	if len(cfg.ExpandDirectories) == 0 {
		cfg.ExpandDirectories = defaultConfig.ExpandDirectories
	}
	if len(cfg.IgnorePatterns) == 0 {
		cfg.IgnorePatterns = defaultConfig.IgnorePatterns
	}
}

// Utility functions for directory management

// GetHomeDir returns the user's home directory or an error if it cannot be determined.
// This is a critical function - most plonk operations depend on knowing the home directory.
func GetHomeDir() (string, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot determine home directory: %w", err)
	}
	if homeDir == "" {
		return "", fmt.Errorf("home directory is empty")
	}
	return homeDir, nil
}

// GetDefaultConfigDirectory returns the default config directory, checking PLONK_DIR environment variable first
func GetDefaultConfigDirectory() string {
	// Check for PLONK_DIR environment variable
	if envDir := os.Getenv("PLONK_DIR"); envDir != "" {
		// Expand ~ if present
		if strings.HasPrefix(envDir, "~/") {
			return filepath.Join(os.Getenv("HOME"), envDir[2:])
		}
		return envDir
	}

	// Default location
	return filepath.Join(os.Getenv("HOME"), ".config", "plonk")
}

// GetDefaults returns the default configuration
func GetDefaults() *Config {
	return &defaultConfig
}
