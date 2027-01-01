// Copyright (c) 2026 Rich Haase
// Licensed under the MIT License. See LICENSE file in the project root for license information.

package clone

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseGitURLAcceptsAuthenticatedTransports(t *testing.T) {
	tests := map[string]struct {
		input string
		want  string
	}{
		"GitHub shorthand": {
			input: "owner/repo",
			want:  "https://github.com/owner/repo.git",
		},
		"HTTPS URL": {
			input: "https://gitlab.com/owner/repo",
			want:  "https://gitlab.com/owner/repo.git",
		},
		"HTTPS URL with suffix": {
			input: "https://gitlab.com/owner/repo.git",
			want:  "https://gitlab.com/owner/repo.git",
		},
		"SSH URL": {
			input: "git@example.com:owner/repo.git",
			want:  "git@example.com:owner/repo.git",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := parseGitURL(tt.input)
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestParseGitURLRejectsUnauthenticatedTransports(t *testing.T) {
	tests := map[string]string{
		"Git protocol":      "git://github.com/owner/repo.git",
		"Git protocol trim": "  git://github.com/owner/repo.git  ",
		"HTTP":              "http://github.com/owner/repo.git",
		"local file":        "file:///tmp/repo.git",
		"remote helper":     "ext::sh -c command",
	}

	for name, input := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := parseGitURL(input)
			require.Error(t, err)
			require.Empty(t, got)
		})
	}
}
