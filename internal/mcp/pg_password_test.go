package mcp

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestPostgresPasswordVerifierNeverHoldsThePassword(t *testing.T) {
	const password = "generated-Password_123"
	scram, err := postgresPasswordVerifier(160000, "kdbmcp_x", password)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(scram, "$")
	if len(parts) != 3 || parts[0] != "SCRAM-SHA-256" || !strings.HasPrefix(parts[1], "4096:") || strings.Count(parts[2], ":") != 1 {
		t.Fatalf("malformed SCRAM verifier %q", scram)
	}
	again, _ := postgresPasswordVerifier(160000, "kdbmcp_x", password)
	if again == scram {
		t.Fatal("verifier reused its salt")
	}
	// PostgreSQL 9.x has no SCRAM: md5(password || username).
	md5v, _ := postgresPasswordVerifier(90600, "user", "pencil")
	if !strings.HasPrefix(md5v, "md5") || len(md5v) != 35 {
		t.Fatalf("malformed md5 verifier %q", md5v)
	}
	for _, v := range []string{scram, md5v} {
		if strings.Contains(v, password) || strings.Contains(v, "pencil") {
			t.Fatalf("verifier %q contains the password", v)
		}
	}
}

// RFC 7677 section 3 example: user "user", password "pencil", salt
// W22ZaJ0SNY7soEsUEjb6gQ==, 4096 iterations. The example's server signature
// is HMAC(ServerKey, AuthMessage), so matching it pins the salted password
// and ServerKey.
func TestSCRAMVerifierMatchesRFC7677(t *testing.T) {
	salt := []byte{0x5b, 0x6d, 0x99, 0x68, 0x9d, 0x12, 0x35, 0x8e, 0xec, 0xa0, 0x4b, 0x14, 0x12, 0x36, 0xfa, 0x81}
	v, err := scramSHA256Verifier("pencil", salt, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(v, "SCRAM-SHA-256$4096:W22ZaJ0SNY7soEsUEjb6gQ==$") {
		t.Fatalf("verifier %q", v)
	}
	serverKey := strings.Split(strings.Split(v, "$")[2], ":")[1]
	authMessage := "n=user,r=rOprNGfwEbeRWgbNEkqO,r=rOprNGfwEbeRWgbNEkqO%hvYDpWUa2RaTCAfuxFIlj)hNlF$k0,s=W22ZaJ0SNY7soEsUEjb6gQ==,i=4096,c=biws,r=rOprNGfwEbeRWgbNEkqO%hvYDpWUa2RaTCAfuxFIlj)hNlF$k0"
	key := mustB64(t, serverKey)
	if got := b64(hmacSHA256(key, authMessage)); got != "6rriTRBi23WpRR/wtup+mMhUZUn/dB5nLTJRsjl95G4=" {
		t.Fatalf("server signature = %s", got)
	}
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func mustB64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
