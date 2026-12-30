package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jenken827/pfm/globals"
)

func TestOIDCDefaultsSurvivePartialYAML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("auth:\n  oidc:\n    enabled: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := globals.ConfigPath
	globals.ConfigPath = path
	t.Cleanup(func() { globals.ConfigPath = old })
	Init()
	cfg := GetConfig()
	if cfg.Auth.OIDC.AutoCreateUsers == nil || !*cfg.Auth.OIDC.AutoCreateUsers {
		t.Fatal("auto_create_users should default to true")
	}
	if cfg.Auth.OIDC.LinkExistingByUsername == nil || !*cfg.Auth.OIDC.LinkExistingByUsername {
		t.Fatal("link_existing_by_username should default to true")
	}
	if len(cfg.Auth.OIDC.Scopes) != 3 {
		t.Fatalf("scopes = %v, want default openid/profile/email", cfg.Auth.OIDC.Scopes)
	}
}
