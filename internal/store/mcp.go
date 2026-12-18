package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/asta-nguyen/kamehadb/internal/logs"
)

// MCP managed-account lifecycle states, persisted in
// mcp_managed_accounts.state and baked into its CHECK constraint.
const (
	MCPStatePrepared            = "prepared"
	MCPStateProvisioning        = "provisioning"
	MCPStateRecoveryRequired    = "recovery_required"
	MCPStateReady               = "ready"
	MCPStateRevokeFailed        = "revoke_failed"
	MCPStateLocalCleanupPending = "keychain_cleanup_pending"
)

// MCPManagedAccountStates is the CHECK list in declaration order.
var MCPManagedAccountStates = []string{
	MCPStatePrepared, MCPStateProvisioning, MCPStateRecoveryRequired,
	MCPStateReady, MCPStateRevokeFailed, MCPStateLocalCleanupPending,
}

// MCPDefaultPort is the MCP listener port seeded into mcp_settings.
const MCPDefaultPort = 13979

// MCPSettings is the singleton mcp_settings row: listener port and the
// bearer token that survives restarts.
type MCPSettings struct {
	Port           int64  `json:"port"`
	Token          string `json:"token"`
	HistoryEnabled bool   `json:"historyEnabled"`
}

// MCPManagedAccount mirrors a mcp_managed_accounts row (credential blob is
// handled by the vault, not this record).
type MCPManagedAccount struct {
	ProfileID  string `json:"profileId"`
	AccountRef string `json:"accountRef"`
	State      string `json:"state"`
}

// Record and field bound into the authenticated data of the sealed token.
const (
	mcpSettingsRecord = "mcp_settings"
	mcpTokenField     = "token"
)

func (s *Store) GetMCPSettings() (*MCPSettings, error) {
	var settings MCPSettings
	var hist int
	var stored string
	err := s.db.QueryRow(`SELECT port, token, history_enabled FROM mcp_settings WHERE id = 1`).
		Scan(&settings.Port, &stored, &hist)
	if err == sql.ErrNoRows {
		token, err := newMcpToken()
		if err != nil {
			return nil, err
		}
		sealed, err := s.encryptSecret(mcpSettingsRecord, mcpTokenField, token)
		if err != nil {
			return nil, err
		}
		if _, err := s.db.Exec(`INSERT INTO mcp_settings (id, port, token, history_enabled) VALUES (1, ?, ?, 1)`,
			MCPDefaultPort, sealed); err != nil {
			return nil, err
		}
		return &MCPSettings{Port: MCPDefaultPort, Token: token, HistoryEnabled: true}, nil
	}
	if err != nil {
		return nil, err
	}
	if settings.Token, err = s.openMCPToken(stored); err != nil {
		return nil, err
	}
	settings.HistoryEnabled = (hist == 1)
	return &settings, nil
}

// openMCPToken returns the plaintext MCP bearer token, sealing it in place
// the first time a legacy plaintext token is read. (What)
//
// The token used to be stored in plaintext next to the vault-encrypted
// secrets. It is a random credential the app can always issue again, so a
// token that no longer decrypts (vault key lost or reset) is replaced rather
// than locking the MCP server out; clients then need the new token. (Why)
func (s *Store) openMCPToken(stored string) (string, error) {
	if !s.secretsEncrypted {
		return stored, nil
	}
	if !strings.HasPrefix(stored, secretFormatVersion+".") {
		if sealed, err := s.encryptSecret(mcpSettingsRecord, mcpTokenField, stored); err == nil {
			// Only replace the plaintext that was read: a rotation that ran
			// in between has already stored a newer token, which wins. (Why)
			res, err := s.db.Exec(`UPDATE mcp_settings SET token = ? WHERE id = 1 AND token = ?`, sealed, stored)
			if err != nil {
				return "", err
			}
			if n, err := res.RowsAffected(); err == nil && n == 0 {
				var current string
				if err := s.db.QueryRow(`SELECT token FROM mcp_settings WHERE id = 1`).Scan(&current); err != nil {
					return "", err
				}
				if current != stored {
					return s.openMCPToken(current)
				}
			}
		} else {
			logs.Warn("store", "MCP token left unencrypted: "+err.Error())
		}
		return stored, nil
	}
	token, err := s.decryptSecret(mcpSettingsRecord, mcpTokenField, stored)
	if err == nil {
		return token, nil
	}
	// A missing key that also protects saved passwords is more likely a
	// locked keychain than a lost one: report it, so a retry can succeed and
	// clients keep their token. Only a key nothing else depends on, or a
	// token the key cannot open, is replaced. (How)
	if errors.Is(err, errMCPKeyUnavailable) {
		if others, cerr := s.hasStoredCiphertext(); cerr != nil || others {
			return "", err
		}
	} else if !errors.Is(err, errSecretDecrypt) && !errors.Is(err, errMCPKeyInvalid) {
		return "", err
	}
	logs.Warn("store", "MCP token could not be decrypted; issuing a new one")
	return s.RotateMCPToken()
}

func (s *Store) UpdateMCPPort(port int64) (*MCPSettings, error) {
	if _, err := s.GetMCPSettings(); err != nil {
		return nil, err
	}
	if _, err := s.db.Exec(`UPDATE mcp_settings SET port = ? WHERE id = 1`, port); err != nil {
		return nil, err
	}
	return s.GetMCPSettings()
}

func (s *Store) RotateMCPToken() (string, error) {
	token, err := newMcpToken()
	if err != nil {
		return "", err
	}
	sealed, err := s.encryptSecret(mcpSettingsRecord, mcpTokenField, token)
	if err != nil {
		return "", err
	}
	if _, err := s.db.Exec(`UPDATE mcp_settings SET token = ? WHERE id = 1`, sealed); err != nil {
		return "", err
	}
	return token, nil
}

// SetMCPHistoryEnabled updates the persisted recording toggle.
// Enforced at runtime so tool executions cannot bypass settings changes. (What / Why)
func (s *Store) SetMCPHistoryEnabled(enabled bool) (*MCPSettings, error) {
	if _, err := s.GetMCPSettings(); err != nil {
		return nil, err
	}
	val := 0
	if enabled {
		val = 1
	}
	if _, err := s.db.Exec(`UPDATE mcp_settings SET history_enabled = ? WHERE id = 1`, val); err != nil {
		return nil, err
	}
	return s.GetMCPSettings()
}

// MCPHistoryRetentionDays is the retention window matching sidecar policy.
const MCPHistoryRetentionDays = 30

// MCPHistoryListLimit is the maximum number of recent calls to list.
const MCPHistoryListLimit = 50

// MCPCallHistoryEntry mirrors McpCallHistoryEntry in @kamehadb/shared.
type MCPCallHistoryEntry struct {
	ID         string         `json:"id"`
	ProfileID  string         `json:"profileId"`
	ToolName   string         `json:"toolName"`
	Input      map[string]any `json:"input"`
	ExecutedAt string         `json:"executedAt"`
	Status     string         `json:"status"`
	DurationMs int64          `json:"durationMs"`
	ItemCount  *int64         `json:"itemCount"`
	Truncated  bool           `json:"truncated"`
	ErrorCode  *string        `json:"errorCode,omitempty"`
}

// PruneMCPCallHistory removes expired inputs past retention days.
// Keeps metadata store bounded and avoids lingering sensitive queries. (What / Why)
func (s *Store) PruneMCPCallHistory() error {
	cutoff := time.Now().UTC().AddDate(0, 0, -MCPHistoryRetentionDays).Format(time.RFC3339)
	_, err := s.db.Exec(`DELETE FROM mcp_call_history WHERE executed_at < ?`, cutoff)
	return err
}

// RecordMCPCallHistory persists an executed tool call if history is enabled.
// Bounded to input metadata without persisting sensitive result rows. (What / Why)
func (s *Store) RecordMCPCallHistory(entry MCPCallHistoryEntry) error {
	_ = s.PruneMCPCallHistory()
	settings, err := s.GetMCPSettings()
	if err != nil || !settings.HistoryEnabled {
		return err
	}
	if entry.ID == "" {
		entry.ID = uuid.NewString()
	}
	inputBytes, err := json.Marshal(entry.Input)
	if err != nil {
		inputBytes = []byte("{}")
	}
	truncInt := 0
	if entry.Truncated {
		truncInt = 1
	}
	_, err = s.db.Exec(`INSERT INTO mcp_call_history
		(id, profile_id, tool_name, input_json, executed_at, status, duration_ms, item_count, truncated, error_code)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		entry.ID, entry.ProfileID, entry.ToolName, string(inputBytes), entry.ExecutedAt,
		entry.Status, entry.DurationMs, entry.ItemCount, truncInt, entry.ErrorCode)
	return err
}

// ListMCPCallHistory returns newest-first MCP calls up to the given limit.
func (s *Store) ListMCPCallHistory(limit int) ([]MCPCallHistoryEntry, error) {
	_ = s.PruneMCPCallHistory()
	if limit <= 0 {
		limit = MCPHistoryListLimit
	}
	rows, err := s.db.Query(`SELECT id, profile_id, tool_name, input_json, executed_at, status, duration_ms, item_count, truncated, error_code
		FROM mcp_call_history ORDER BY executed_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []MCPCallHistoryEntry
	for rows.Next() {
		var e MCPCallHistoryEntry
		var inputJSON string
		var truncInt int
		if err := rows.Scan(&e.ID, &e.ProfileID, &e.ToolName, &inputJSON, &e.ExecutedAt, &e.Status, &e.DurationMs, &e.ItemCount, &truncInt, &e.ErrorCode); err != nil {
			return nil, err
		}
		e.Truncated = (truncInt == 1)
		_ = json.Unmarshal([]byte(inputJSON), &e.Input)
		if e.Input == nil {
			e.Input = map[string]any{}
		}
		entries = append(entries, e)
	}
	if entries == nil {
		entries = []MCPCallHistoryEntry{}
	}
	return entries, nil
}

// ClearMCPCallHistory deletes all recorded MCP call records.
func (s *Store) ClearMCPCallHistory() error {
	_, err := s.db.Exec(`DELETE FROM mcp_call_history`)
	return err
}

func (s *Store) GetMCPManagedAccount(profileID string) (*MCPManagedAccount, error) {
	var a MCPManagedAccount
	err := s.db.QueryRow(
		`SELECT profile_id, keychain_ref, state FROM mcp_managed_accounts WHERE profile_id = ?`,
		profileID).Scan(&a.ProfileID, &a.AccountRef, &a.State)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func (s *Store) ListMCPManagedAccounts() ([]MCPManagedAccount, error) {
	rows, err := s.db.Query(
		`SELECT profile_id, keychain_ref, state FROM mcp_managed_accounts ORDER BY profile_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MCPManagedAccount
	for rows.Next() {
		var a MCPManagedAccount
		if err := rows.Scan(&a.ProfileID, &a.AccountRef, &a.State); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// CreateMCPManagedAccount records the reference before credentials exist so
// interrupted setup can be safely discarded.
func (s *Store) CreateMCPManagedAccount(profileID, accountRef string) (*MCPManagedAccount, error) {
	if _, err := s.db.Exec(
		`INSERT INTO mcp_managed_accounts (profile_id, keychain_ref, state) VALUES (?, ?, ?)`,
		profileID, accountRef, MCPStatePrepared); err != nil {
		return nil, err
	}
	return s.GetMCPManagedAccount(profileID)
}

func (s *Store) SetMCPManagedAccountState(profileID, state string) (bool, error) {
	res, err := s.db.Exec(`UPDATE mcp_managed_accounts SET state = ? WHERE profile_id = ?`,
		state, profileID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *Store) ClearMCPManagedAccount(profileID string) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM mcp_managed_accounts WHERE profile_id = ?`, profileID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// HasMCPManagedCredential reports whether a ciphertext is persisted — the
// durable form of the MCP manager's in-memory hasCredential check.
func (s *Store) HasMCPManagedCredential(profileID string) (bool, error) {
	var n int64
	err := s.db.QueryRow(
		`SELECT COUNT(*) FROM mcp_managed_accounts WHERE profile_id = ? AND credential_ciphertext IS NOT NULL`,
		profileID).Scan(&n)
	return n > 0, err
}

func (s *Store) SetProfileMCPEnabled(id string, enabled bool) (*Profile, error) {
	v := int64(0)
	if enabled {
		v = 1
	}
	res, err := s.db.Exec(`UPDATE connection_profiles SET mcp_enabled = ? WHERE id = ?`, v, id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, nil
	}
	return s.GetProfile(id)
}
