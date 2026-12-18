package mcp

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
)

// PostgreSQL password hashing for the managed MCP account.
//
// What: CREATE ROLE gets a pre-hashed password instead of the plain one.
// Why: the server can write every statement to its log (log_statement, or a
// failed statement's error line), and the plain password would sit there in
// clear text. A SCRAM verifier can't be used to log in.
// How: the SCRAM-SHA-256 verifier format from RFC 7677 and PostgreSQL's
// src/common/scram-common.c; servers before PostgreSQL 10 only know MD5.

const (
	// scramIterations matches PostgreSQL's default scram_iterations.
	scramIterations = 4096
	scramSaltBytes  = 16
	scramKeyBytes   = sha256.Size
	// pgSCRAMMinVersion is the first server_version_num with SCRAM (10.0).
	pgSCRAMMinVersion = 100000
)

// postgresPasswordVerifier returns the value to put after PASSWORD in CREATE
// ROLE. The generated password is ASCII, so SASLprep leaves it unchanged.
func postgresPasswordVerifier(serverVersionNum int, username, password string) (string, error) {
	if serverVersionNum < pgSCRAMMinVersion {
		sum := md5.Sum([]byte(password + username))
		return "md5" + hex.EncodeToString(sum[:]), nil
	}
	salt := make([]byte, scramSaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	return scramSHA256Verifier(password, salt, scramIterations)
}

func scramSHA256Verifier(password string, salt []byte, iterations int) (string, error) {
	salted, err := pbkdf2.Key(sha256.New, password, salt, iterations, scramKeyBytes)
	if err != nil {
		return "", err
	}
	clientKey := hmacSHA256(salted, "Client Key")
	storedKey := sha256.Sum256(clientKey)
	serverKey := hmacSHA256(salted, "Server Key")
	enc := base64.StdEncoding.EncodeToString
	return fmt.Sprintf("SCRAM-SHA-256$%d:%s$%s:%s", iterations, enc(salt), enc(storedKey[:]), enc(serverKey)), nil
}

func hmacSHA256(key []byte, msg string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(msg))
	return mac.Sum(nil)
}
