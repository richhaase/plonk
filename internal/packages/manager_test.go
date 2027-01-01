// Copyright (c) 2025 Rich Haase
// Licensed under the MIT License. See LICENSE file in the project root for license information.

package packages

import (
	"slices"
	"strings"
	"testing"
)

func TestParsePackageSpec(t *testing.T) {
	tests := []struct {
		name    string
		spec    string
		wantMgr string
		wantPkg string
		wantErr bool
	}{
		{name: "valid", spec: "brew:ripgrep", wantMgr: "brew", wantPkg: "ripgrep"},
		{name: "valid go import path", spec: "go:golang.org/x/tools/gopls", wantMgr: "go", wantPkg: "golang.org/x/tools/gopls"},
		{name: "valid versioned go import path", spec: "go:golang.org/x/tools/gopls@v1.2.3", wantMgr: "go", wantPkg: "golang.org/x/tools/gopls@v1.2.3"},
		{name: "invalid format", spec: "ripgrep", wantErr: true},
		{name: "unsupported manager", spec: "npm:typescript", wantErr: true},
		{name: "empty package", spec: "brew:", wantErr: true},
		{name: "leading option", spec: "go:-toolexec=/tmp/wrapper@", wantErr: true},
		{name: "control character", spec: "go:golang.org/x/tools/gopls\n-toolexec=/tmp/wrapper@", wantErr: true},
		{name: "malformed go import path", spec: "go:golang.org//x/tools/gopls@latest", wantErr: true},
		{name: "invalid go shorthand", spec: "go:gopls", wantErr: true},
	}

	for _, tt := range tests {
		manager, pkg, err := ParsePackageSpec(tt.spec)
		if tt.wantErr {
			if err == nil {
				t.Errorf("%s: expected error, got nil", tt.name)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: unexpected error: %v", tt.name, err)
			continue
		}
		if manager != tt.wantMgr || pkg != tt.wantPkg {
			t.Errorf("%s: ParsePackageSpec(%q) = (%q, %q), want (%q, %q)", tt.name, tt.spec, manager, pkg, tt.wantMgr, tt.wantPkg)
		}
	}
}

func TestParsePackageSpec_RejectsGoPatterns(t *testing.T) {
	for _, spec := range []string{"go:example.com/tools/cmd/...", "go:example.com/tools/cmd/...@v1.2.3"} {
		_, _, err := ParsePackageSpec(spec)
		if err == nil || !strings.Contains(err.Error(), "specify each command separately") {
			t.Errorf("ParsePackageSpec(%q) should explain how to replace a Go pattern, got %v", spec, err)
		}
	}
}

func TestGoInstallArgs(t *testing.T) {
	tests := []struct {
		name string
		pkg  string
		want []string
	}{
		{
			name: "adds latest version after terminator",
			pkg:  "golang.org/x/tools/gopls",
			want: []string{"install", "--", "golang.org/x/tools/gopls@latest"},
		},
		{
			name: "preserves explicit version after terminator",
			pkg:  "example.com/tools/gopls@v1.2.3",
			want: []string{"install", "--", "example.com/tools/gopls@v1.2.3"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := goInstallArgs(tt.pkg)
			if err != nil {
				t.Fatalf("goInstallArgs(%q) returned an error: %v", tt.pkg, err)
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("goInstallArgs(%q) = %q, want %q", tt.pkg, got, tt.want)
			}
		})
	}

	if args, err := goInstallArgs("-toolexec=/bin/sh -c 'id;#@'"); err == nil {
		t.Fatalf("goInstallArgs accepted a Go option as package arguments: %q", args)
	}
}
