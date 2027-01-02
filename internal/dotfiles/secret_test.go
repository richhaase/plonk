// Copyright (c) 2025 Rich Haase
// Licensed under the MIT License. See LICENSE file in the project root for license information.

package dotfiles

import (
	"strings"
	"testing"

	"github.com/richhaase/plonk/internal/template"
)

func TestDotfileManager_Deploy_Keychain(t *testing.T) {
	fs := NewMemoryFS()
	fs.Dirs["/config"] = true
	fs.Dirs["/home/user"] = true
	fs.Files["/config/gitconfig.tmpl"] = []byte("password = {{keychain:svc/acct}}")

	keychain := template.NewMockSecretResolver(template.ProviderKeychain, map[string]string{"svc/acct": "supersecret"})
	m := NewDotfileManagerWithFS("/config", "/home/user", nil, fs)
	m.SetResolvers(template.NewEnvResolverFromLookup(func(string) (string, bool) { return "", false }), keychain)

	if err := m.Deploy("gitconfig.tmpl"); err != nil {
		t.Fatalf("Deploy() error = %v", err)
	}

	content, ok := fs.Files["/home/user/.gitconfig"]
	if !ok {
		t.Fatal("Deploy() did not create /home/user/.gitconfig")
	}
	if want := "password = supersecret"; string(content) != want {
		t.Errorf("Deploy() content = %q, want %q", string(content), want)
	}

	if _, ok := fs.Files["/home/user/.gitconfig.plonk.tmp"]; ok {
		t.Error("Deploy() left a temp file behind")
	}
}

func TestDotfileManager_Deploy_KeychainMissing(t *testing.T) {
	fs := NewMemoryFS()
	fs.Dirs["/config"] = true
	fs.Dirs["/home/user"] = true
	fs.Files["/config/gitconfig.tmpl"] = []byte("password = {{keychain:svc/missing}}")

	keychain := template.NewMockSecretResolver(template.ProviderKeychain, nil)
	m := NewDotfileManagerWithFS("/config", "/home/user", nil, fs)
	m.SetResolvers(template.NewEnvResolverFromLookup(func(string) (string, bool) { return "", false }), keychain)

	err := m.Deploy("gitconfig.tmpl")
	if err == nil {
		t.Fatal("Deploy() expected error for missing keychain secret")
	}
	if !strings.Contains(err.Error(), "svc/missing") {
		t.Errorf("Deploy() error should name the locator only: %v", err)
	}
	if strings.Contains(err.Error(), "supersecret") {
		t.Fatal("Deploy() error leaked a secret value")
	}
}

func TestDotfileManager_HasSecrets(t *testing.T) {
	tests := []struct {
		name     string
		template string
		want     bool
	}{
		{"keychain", "key={{keychain:svc/acct}}", true},
		{"env only", "key={{env:SOMETHING}}", true},
		{"legacy env", "key={{SOMETHING}}", true},
		{"mixed", "a={{A}} b={{keychain:s/acct}}", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fs := NewMemoryFS()
			fs.Dirs["/config"] = true
			fs.Files["/config/x.tmpl"] = []byte(tt.template)
			m := NewDotfileManagerWithFS("/config", "/home/user", nil, fs)
			got, err := m.HasSecrets("x.tmpl")
			if err != nil {
				t.Fatalf("HasSecrets() error = %v", err)
			}
			if got != tt.want {
				t.Errorf("HasSecrets() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestDotfileManager_RenderForDiff_MasksEnvironmentByDefault(t *testing.T) {
	for _, source := range []string{"token={{env:API_TOKEN}}", "token={{API_TOKEN}}"} {
		fs := NewMemoryFS()
		fs.Dirs["/config"] = true
		fs.Files["/config/creds.tmpl"] = []byte(source)
		m := NewDotfileManagerWithFS("/config", "/home/user", nil, fs)
		m.SetResolvers(template.NewEnvResolverFromLookup(func(string) (string, bool) {
			t.Fatal("masked diff called environment resolver")
			return "", false
		}))

		managed, deployed, err := m.RenderForDiff("creds.tmpl", []byte("token=deployed-secret"))
		if err != nil {
			t.Fatalf("RenderForDiff() error = %v", err)
		}
		if string(managed) != "token="+template.RedactedMarker {
			t.Fatalf("managed diff content was not redacted: %q", managed)
		}
		if string(deployed) != template.RedactedMarker+"\n" {
			t.Fatalf("deployed diff content was not redacted: %q", deployed)
		}
	}
}

func TestDotfileManager_RenderForDiff_AllowsPublicEnvironment(t *testing.T) {
	for _, tc := range []struct {
		name         string
		source       string
		wantManaged  string
		wantDeployed string
	}{
		{
			name:         "only public environment",
			source:       "name={{env:DISPLAY_NAME}}",
			wantManaged:  "name=Ada",
			wantDeployed: template.RedactedMarker + "\n",
		},
		{
			name:         "public and secret environment",
			source:       "name={{env:DISPLAY_NAME}} token={{API_TOKEN}}",
			wantManaged:  "name=Ada token=" + template.RedactedMarker,
			wantDeployed: template.RedactedMarker + "\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := NewMemoryFS()
			fs.Dirs["/config"] = true
			fs.Files["/config/profile.tmpl"] = []byte(tc.source)
			m := NewDotfileManagerWithFS("/config", "/home/user", nil, fs)
			m.SetResolvers(template.NewEnvResolverFromLookup(func(key string) (string, bool) {
				if key != "DISPLAY_NAME" {
					t.Fatalf("diff resolved non-allowlisted environment variable %q", key)
				}
				return "Ada", true
			}))
			m.SetPublicDiffEnvironment([]string{"DISPLAY_NAME"})

			managed, deployed, err := m.RenderForDiff("profile.tmpl", []byte("name=Grace token=deployed-secret"))
			if err != nil {
				t.Fatalf("RenderForDiff() error = %v", err)
			}
			if string(managed) != tc.wantManaged || string(deployed) != tc.wantDeployed {
				t.Fatalf("public environment diff = %q, %q", managed, deployed)
			}
		})
	}
}

func TestDotfileManager_RenderForDiff_MasksSecrets(t *testing.T) {
	fs := NewMemoryFS()
	fs.Dirs["/config"] = true
	fs.Files["/config/creds.tmpl"] = []byte("password = {{keychain:svc/acct}}\nhost = example.com")

	// The keychain now returns a NEW value; the deployed target still holds an older
	// secret plonk can no longer resolve. Both must be masked in the diff output.
	keychain := template.NewMockSecretResolver(template.ProviderKeychain, map[string]string{"svc/acct": "new-secret-88"})
	m := NewDotfileManagerWithFS("/config", "/home/user", nil, fs)
	m.SetResolvers(template.NewEnvResolverFromLookup(func(string) (string, bool) { return "", false }), keychain)

	target := []byte("password = stale-old-secret-7\nhost = example.com")
	src, dst, err := m.RenderForDiff("creds.tmpl", target)
	if err != nil {
		t.Fatalf("RenderForDiff() error = %v", err)
	}

	if !strings.Contains(string(src), template.RedactedMarker) {
		t.Errorf("masked source missing %q: %q", template.RedactedMarker, string(src))
	}
	if !strings.Contains(string(dst), template.RedactedMarker) {
		t.Errorf("masked target missing %q: %q", template.RedactedMarker, string(dst))
	}
	for _, leaked := range []string{"new-secret-88", "stale-old-secret-7"} {
		if strings.Contains(string(src), leaked) || strings.Contains(string(dst), leaked) {
			t.Errorf("RenderForDiff() leaked %q", leaked)
		}
	}
	if !strings.Contains(string(src), "example.com") {
		t.Errorf("non-secret content should be preserved: %q", string(src))
	}
}

func TestDotfileManager_IsDrifted_KeychainInMemory(t *testing.T) {
	fs := NewMemoryFS()
	fs.Dirs["/config"] = true
	fs.Dirs["/home/user"] = true
	fs.Files["/config/creds.tmpl"] = []byte("password = {{keychain:svc/acct}}")
	fs.Files["/home/user/.creds"] = []byte("password = tok-1")

	keychain := template.NewMockSecretResolver(template.ProviderKeychain, map[string]string{"svc/acct": "tok-1"})
	m := NewDotfileManagerWithFS("/config", "/home/user", nil, fs)
	m.SetResolvers(template.NewEnvResolverFromLookup(func(string) (string, bool) { return "", false }), keychain)

	d := Dotfile{Name: "creds.tmpl", Source: "/config/creds.tmpl", Target: "/home/user/.creds"}
	drifted, err := m.IsDrifted(d)
	if err != nil {
		t.Fatalf("IsDrifted() error = %v", err)
	}
	if drifted {
		t.Error("IsDrifted() = true, want false when rendered value matches target")
	}

	fs.Files["/home/user/.creds"] = []byte("password = tok-2")
	changed, err := m.IsDrifted(d)
	if err != nil {
		t.Fatalf("IsDrifted() error = %v", err)
	}
	if !changed {
		t.Error("IsDrifted() = false, want true when target differs")
	}
}

func TestRenderForDiffRedactsEntireSecretTarget(t *testing.T) {
	for _, tc := range []struct{ name, source, target string }{
		{"trailing newline and rotation", `{"key":"{{keychain:svc/acct}}"}`, "{\"key\":\"OLD_DUMMY_VALUE\"}\n"},
		{"shorter environment expansion", `{{env:PREFIX}}={{keychain:svc/acct}}`, "x=NEW_DUMMY_VALUE"},
		{"inserted line", "key={{keychain:svc/acct}}\nhost=example", "extra\nkey=OLD_DUMMY_VALUE\nhost=example"},
		{"reordered lines", "key={{keychain:svc/acct}}\nhost=example", "host=example\nkey=OLD_DUMMY_VALUE"},
		{"multiline value", "key={{keychain:svc/acct}}", "key=OLD_DUMMY_VALUE\nSECOND_DUMMY_LINE"},
		{"short target", "password={{keychain:svc/acct}}", "DUMMY"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := NewMemoryFS()
			fs.Dirs["/config"] = true
			fs.Files["/config/auth.tmpl"] = []byte(tc.source)
			m := NewDotfileManagerWithFS("/config", "/home", nil, fs)
			// No Keychain lookup is needed to render a safe diff.
			m.SetResolvers(template.NewEnvResolverFromLookup(func(string) (string, bool) { return "x", true }))
			source, target, err := m.RenderForDiff("auth.tmpl", []byte(tc.target))
			if err != nil {
				t.Fatal(err)
			}
			if string(target) != template.RedactedMarker+"\n" {
				t.Fatalf("deployed side was not completely redacted: %q", target)
			}
			if strings.Contains(string(source), "DUMMY") {
				t.Fatalf("source contains dummy value: %q", source)
			}
			if !strings.Contains(string(source), template.RedactedMarker) {
				t.Fatalf("source lacks redaction marker: %q", source)
			}
		})
	}
}
