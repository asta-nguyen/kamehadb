package store

import (
	"path/filepath"
	"strings"
	"testing"
)

// The MCP bearer token is stored sealed like other secrets; a token saved in
// plaintext by an older build keeps working and is sealed on first read. (Why)
func TestMCPTokenIsSealedAtRest(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "kamehadb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	rawToken := func() string {
		var raw string
		if err := s.db.QueryRow(`SELECT token FROM mcp_settings WHERE id = 1`).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		return raw
	}

	// Simulate a token written by an older build.
	if _, err := s.db.Exec(`UPDATE mcp_settings SET token = 'legacy-token' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetMCPSettings()
	if err != nil {
		t.Fatal(err)
	}
	if got.Token != "legacy-token" {
		t.Fatalf("legacy token must keep working, got %q", got.Token)
	}
	if raw := rawToken(); !strings.HasPrefix(raw, secretFormatVersion+".") || strings.Contains(raw, "legacy-token") {
		t.Fatalf("legacy token should be sealed in place, stored %q", raw)
	}
	again, err := s.GetMCPSettings()
	if err != nil || again.Token != "legacy-token" {
		t.Fatalf("sealed token should read back, got %q, %v", again.Token, err)
	}

	rotated, err := s.RotateMCPToken()
	if err != nil {
		t.Fatal(err)
	}
	if raw := rawToken(); strings.Contains(raw, rotated) {
		t.Fatal("rotated token stored in plaintext")
	}
	if cur, _ := s.GetMCPSettings(); cur.Token != rotated {
		t.Fatalf("want rotated token, got %q", cur.Token)
	}

	// A token the vault cannot open is replaced instead of locking MCP out.
	if _, err := s.db.Exec(`UPDATE mcp_settings SET token = ? WHERE id = 1`, secretFormatVersion+".AAAA.AAAA.AAAA"); err != nil {
		t.Fatal(err)
	}
	fresh, err := s.GetMCPSettings()
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Token == "" || fresh.Token == rotated {
		t.Fatalf("want a new token, got %q", fresh.Token)
	}
}

// Sealing a legacy token read before a rotation must not put the old token
// back over the rotated one. (Why)
func TestLegacyTokenSealDoesNotOverwriteRotation(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "kamehadb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.GetMCPSettings(); err != nil {
		t.Fatal(err)
	}
	rotated, err := s.RotateMCPToken()
	if err != nil {
		t.Fatal(err)
	}
	// "legacy-token" was read before the rotation stored its replacement.
	got, err := s.openMCPToken("legacy-token")
	if err != nil {
		t.Fatal(err)
	}
	if got != rotated {
		t.Fatalf("openMCPToken returned %q, want the rotated token", got)
	}
	settings, err := s.GetMCPSettings()
	if err != nil {
		t.Fatal(err)
	}
	if settings.Token != rotated {
		t.Fatalf("stored token = %q, want the rotated token kept", settings.Token)
	}
}
