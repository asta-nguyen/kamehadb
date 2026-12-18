package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/asta-nguyen/kamehadb/dbcore/engines"
	dbmongo "github.com/asta-nguyen/kamehadb/dbcore/mongo"
	"github.com/asta-nguyen/kamehadb/dbcore/providers/postgres"
	"github.com/asta-nguyen/kamehadb/internal/ai"
	appengines "github.com/asta-nguyen/kamehadb/internal/engines"
	"github.com/asta-nguyen/kamehadb/internal/store"
	"github.com/asta-nguyen/kamehadb/internal/terminal"
)

// AiService replaces routes/ai.ts. Chat streams over `chat:<requestId>`
// events instead of an SSE response; each payload is {type, delta|message}.
type AiService struct {
	st     *store.Store
	lookup appengines.SQLLookup
	mongo  *MongoService
	cache  *ttlCache
	emit   terminal.EmitFunc
	index  *schemaIndexer

	chatsMu sync.Mutex
	chats   map[string]context.CancelFunc
}

func NewAiService(st *store.Store, lookup appengines.SQLLookup, mongoSvc *MongoService, _ *SqlService, cache *ttlCache, emit terminal.EmitFunc) *AiService {
	return &AiService{
		st: st, lookup: lookup, mongo: mongoSvc, cache: cache, emit: emit,
		index: newSchemaIndexer(st, lookup),
		chats: map[string]context.CancelFunc{},
	}
}

// --- settings -------------------------------------------------------------

// AIProviderView is one provider's settings as the webview sees them.
// What: the saved API key never leaves Go; HasAPIKey says whether one is saved.
// Why: a key decrypted into the webview can be read by any script or devtools
// session there, and the UI only needs to know that a key exists.
// How: on save, an empty APIKey keeps the saved key for the same base URL,
// ClearAPIKey removes it, and a non-empty APIKey replaces it.
type AIProviderView struct {
	Enabled     bool   `json:"enabled"`
	Model       string `json:"model"`
	BaseURL     string `json:"baseUrl"`
	APIKey      string `json:"apiKey"`
	HasAPIKey   bool   `json:"hasApiKey"`
	ClearAPIKey bool   `json:"clearApiKey,omitempty"`
}

// AISettingsView is the AI settings shape exchanged with the webview.
type AISettingsView struct {
	ActiveProvider string                    `json:"activeProvider"`
	Providers      map[string]AIProviderView `json:"providers"`
}

// GetAISettings returns the settings with every API key blanked out.
func (s *AiService) GetAISettings() (*AISettingsView, error) {
	settings, err := s.st.GetAISettings()
	if err != nil {
		return nil, err
	}
	view := &AISettingsView{ActiveProvider: settings.ActiveProvider, Providers: make(map[string]AIProviderView, len(settings.Providers))}
	for name, cfg := range settings.Providers {
		view.Providers[name] = AIProviderView{
			Enabled:   cfg.Enabled,
			Model:     cfg.Model,
			BaseURL:   cfg.BaseURL,
			HasAPIKey: cfg.APIKey != "",
		}
	}
	return view, nil
}

// sameBaseURL compares two provider base URLs the way the store normalizes
// them (trimmed, no trailing slash).
func sameBaseURL(a, b string) bool {
	norm := func(v string) string { return strings.TrimRight(strings.TrimSpace(v), "/") }
	return norm(a) == norm(b)
}

// mergeAISettings resolves the webview's view against the saved settings.
// What: blank keys keep the saved key only while the base URL is unchanged.
// Why: a saved key must not follow the user to another endpoint, where it
// would be sent to a server it was never meant for. Providers the input omits
// keep their saved config.
func mergeAISettings(saved *store.AISettings, input AISettingsView) store.AISettings {
	merged := store.AISettings{ActiveProvider: input.ActiveProvider, Providers: make(map[string]store.AIProviderConfig, len(saved.Providers))}
	for name, cfg := range saved.Providers {
		merged.Providers[name] = cfg
	}
	for name, in := range input.Providers {
		key := strings.TrimSpace(in.APIKey)
		if key == "" && !in.ClearAPIKey {
			if prev, ok := saved.Providers[name]; ok && sameBaseURL(prev.BaseURL, in.BaseURL) {
				key = prev.APIKey
			}
		}
		merged.Providers[name] = store.AIProviderConfig{Enabled: in.Enabled, Model: in.Model, BaseURL: in.BaseURL, APIKey: key}
	}
	return merged
}

// SaveAISettings mirrors POST /ai/settings including the active-provider
// validation, run on the merged settings so a kept key counts.
func (s *AiService) SaveAISettings(input AISettingsView) error {
	saved, err := s.st.GetAISettings()
	if err != nil {
		return err
	}
	merged := mergeAISettings(saved, input)
	active, ok := merged.Providers[merged.ActiveProvider]
	if !ok || !active.Enabled {
		return errors.New("Active provider must be enabled")
	}
	if msg := ai.ValidateConfig(merged.ActiveProvider, ai.ProviderConfig(active)); msg != "" {
		return errors.New(msg)
	}
	return s.st.SaveAISettings(merged)
}

// --- models proxy ---------------------------------------------------------

// ListModels proxies {baseUrl}/models with the same SSRF guard as the route.
// An empty apiKey falls back to the provider's saved key, but only when
// baseURL is the provider's saved base URL. (What / Why: the webview no
// longer holds the saved key, and that key must only go to its own endpoint.)
func (s *AiService) ListModels(provider, baseURL, apiKey string) ([]string, error) {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		return nil, errors.New("baseUrl is required")
	}
	apiKey, err := s.modelsAPIKey(provider, baseURL, apiKey)
	if err != nil {
		return nil, err
	}
	parsed, perr := url.Parse(baseURL)
	if perr != nil || parsed.Hostname() == "" {
		return nil, errors.New("The provided baseUrl is not a valid URL")
	}
	host := parsed.Hostname()
	if blockedModelHost(host) {
		return nil, errors.New("Requests to private or internal hosts are not allowed")
	}

	req, err := http.NewRequest(http.MethodGet, strings.TrimRight(baseURL, "/")+"/models", nil)
	if err != nil {
		return nil, err
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	client := &http.Client{Timeout: 15 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		snip := strings.TrimSpace(string(errBody))
		if len(snip) > 200 {
			snip = snip[:200]
		}
		return nil, fmt.Errorf("Remote returned %d: %s", res.StatusCode, snip)
	}
	var data struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(res.Body).Decode(&data); err != nil {
		return nil, err
	}
	models := make([]string, 0, len(data.Data))
	for _, m := range data.Data {
		if m.ID != "" {
			models = append(models, m.ID)
		}
	}
	return models, nil
}

// modelsAPIKey picks the key for a models request: the typed key if any,
// else the provider's saved key when baseURL is its saved base URL.
func (s *AiService) modelsAPIKey(provider, baseURL, apiKey string) (string, error) {
	if strings.TrimSpace(apiKey) != "" || provider == "" {
		return apiKey, nil
	}
	settings, err := s.st.GetAISettings()
	if err != nil {
		return "", err
	}
	if cfg, ok := settings.Providers[provider]; ok && sameBaseURL(cfg.BaseURL, baseURL) {
		return cfg.APIKey, nil
	}
	return "", nil
}

// blockedModelHost rejects localhost, private/link-local IPs, .local/.internal
// names, and the cloud metadata endpoints — the route's SSRF guard.
func blockedModelHost(host string) bool {
	h := strings.ToLower(host)
	if h == "localhost" || h == "0.0.0.0" || h == "metadata.google.internal" ||
		strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") {
		return true
	}
	ip := net.ParseIP(h)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified()
}

// --- embeddings -----------------------------------------------------------

func (s *AiService) CreateEmbedding(text, provider, model string) (map[string]any, error) {
	if text == "" {
		return nil, errors.New("text is required")
	}
	settings, err := s.st.GetAISettings()
	if err != nil {
		return nil, err
	}
	name := provider
	if name == "" {
		name = settings.ActiveProvider
	}
	cfg, ok := settings.Providers[name]
	if !ok {
		return nil, fmt.Errorf("Provider %q has no configuration", name)
	}
	if !cfg.Enabled {
		return nil, fmt.Errorf("Provider %q is not enabled", name)
	}
	if msg := ai.ValidateConfig(name, ai.ProviderConfig(cfg)); msg != "" {
		return nil, errors.New(msg)
	}
	vec := ai.CreateEmbedding(context.Background(), name, ai.ProviderConfig(cfg), text, model)
	return map[string]any{"vector": vec, "dimensions": len(vec)}, nil
}

// --- chat history ---------------------------------------------------------

func (s *AiService) GetChatHistory(connectionID string, limit int, mongoDatabase string) (map[string]any, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	var db *string
	if mongoDatabase != "" {
		db = &mongoDatabase
	}
	messages, err := s.st.GetChatMessages(connectionID, limit, db)
	if err != nil {
		return nil, err
	}
	return map[string]any{"messages": messages}, nil
}

func (s *AiService) ClearChatHistory(connectionID, mongoDatabase string) error {
	var db *string
	if mongoDatabase != "" {
		db = &mongoDatabase
	}
	return s.st.ClearChatMessages(connectionID, db)
}

func (s *AiService) ClearSchemaCache(connectionID, mongoDatabase string) error {
	if mongoDatabase != "" {
		s.cache.delete("ai-schema:" + connectionID + ":mongo:" + mongoDatabase)
	} else {
		s.cache.clearSchema(connectionID)
		s.index.invalidate(connectionID)
	}
	return nil
}

// invalidateConnection drops what the AI flow derived from a connection's
// schema when the connection changes.
func (s *AiService) invalidateConnection(connectionID string) {
	s.cache.clearSchema(connectionID)
	s.index.invalidate(connectionID)
}

// --- chat streaming -------------------------------------------------------

// ChatInput mirrors the POST /ai/chat body.
type ChatInput struct {
	ConnectionID  string           `json:"connectionId,omitempty"`
	MongoDatabase string           `json:"mongoDatabase,omitempty"`
	TableID       string           `json:"tableId,omitempty"`
	Messages      []ai.ChatMessage `json:"messages"`
	Provider      string           `json:"provider,omitempty"`
	Model         string           `json:"model,omitempty"`
}

type chatEvent struct {
	Type    string `json:"type"`
	Delta   string `json:"delta,omitempty"`
	Message string `json:"message,omitempty"`
}

func newRequestID() string {
	b := make([]byte, 10)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// schemaCacheKey derives the TTL-cache key for a chat's schema context:
// database-scoped for MongoDB, table-scoped when a table is selected, and
// connection-scoped otherwise. Reads and writes share this function so a
// cached entry is always read back under the key it was written with. (Why)
func schemaCacheKey(connectionID, tableID, mongoDatabase string) string {
	switch {
	case mongoDatabase != "":
		return "ai-schema:" + connectionID + ":mongo:" + mongoDatabase
	case tableID != "":
		return "ai-schema:" + connectionID + ":sql:" + tableID
	default:
		return "ai-schema:" + connectionID + ":sql"
	}
}

// StartChat validates synchronously (like the route's pre-stream phase), then
// streams the answer over `chat:<id>` events. Returns the request id.
func (s *AiService) StartChat(input ChatInput) (string, error) {
	var latestUserMsg string
	for i := len(input.Messages) - 1; i >= 0; i-- {
		if input.Messages[i].Role == "user" {
			latestUserMsg = input.Messages[i].Content
			break
		}
	}

	settings, err := s.st.GetAISettings()
	if err != nil {
		return "", err
	}
	providerName := input.Provider
	if providerName == "" {
		providerName = settings.ActiveProvider
	}
	providerCfg, ok := settings.Providers[providerName]
	if !ok {
		return "", fmt.Errorf("Provider %q has no configuration", providerName)
	}
	if !providerCfg.Enabled {
		return "", fmt.Errorf("Provider %q is not enabled", providerName)
	}
	if msg := ai.ValidateConfig(providerName, ai.ProviderConfig(providerCfg)); msg != "" {
		return "", errors.New(msg)
	}
	config := providerCfg
	if input.Model != "" {
		config.Model = input.Model
	}

	ctx := context.Background()
	var ddl, mongoSchema, vectorPrompt, connectionKind string
	var profile *store.Profile

	if input.ConnectionID != "" {
		p, err := s.st.GetProfile(input.ConnectionID)
		if err != nil {
			return "", err
		}
		profile = p
		if profile != nil {
			connectionKind = profile.Kind
		}

		// Reads and writes share schemaCacheKey so a cached entry is always read
		// back under the key it was written with; a table-scoped chat reads the
		// table key, so a connection-level entry cannot shadow the selected
		// table's context. A connection-level SQL chat is not read here: it
		// searches the schema index first, per question, below. (Why)
		cacheKey := schemaCacheKey(input.ConnectionID, input.TableID, input.MongoDatabase)
		sqlConnectionScope := profile != nil && input.MongoDatabase == "" && input.TableID == "" &&
			profile.Kind != engines.KindMongoDB && profile.Kind != engines.KindRedis
		if !sqlConnectionScope {
			if cached := s.cache.get(cacheKey, aiSchemaCacheTime); cached != nil {
				if input.MongoDatabase != "" {
					mongoSchema = cached.(string)
				} else {
					ddl = cached.(string)
				}
			}
		}

		if ddl == "" && mongoSchema == "" && profile != nil {
			switch profile.Kind {
			case engines.KindMongoDB:
				adapter, err := s.mongo.getAdapter(input.ConnectionID)
				if err != nil {
					return "", errors.New("Schema context is unavailable due to an error")
				}
				mongoSchema, err = s.buildMongoSchemaContext(ctx, adapter, input.MongoDatabase)
				if err != nil {
					return "", errors.New("Schema context is unavailable due to an error")
				}
				s.cache.set(cacheKey, mongoSchema)
			case engines.KindRedis:
				// No schema context for redis, same as the route.
			default:
				adapter, err := s.lookup.Get(ctx, input.ConnectionID)
				if err != nil {
					return "", errors.New("Schema context is unavailable due to an error")
				}
				// Build or refresh the schema index in the background; this chat
				// does not wait for it.
				s.index.ensure(input.ConnectionID, providerName, ai.ProviderConfig(config))
				if input.TableID != "" {
					ddl, err = ai.BuildTableSchemaContext(ctx, adapter, input.TableID)
					if err != nil {
						return "", errors.New("Schema context is unavailable due to an error")
					}
					if ddl != "" {
						s.cache.set(schemaCacheKey(input.ConnectionID, input.TableID, ""), ddl)
					}
				}
				if ddl == "" {
					// Search hits depend on the question, so they are never
					// cached; only the full schema is. The index is searched only
					// once a build in this run has caught up with the schema. (Why)
					if latestUserMsg != "" && s.index.ready(input.ConnectionID, providerName) {
						hits, err := ai.SearchRelevantSchema(ctx, s.st, input.ConnectionID, latestUserMsg, providerName, ai.ProviderConfig(config), 5)
						if errors.Is(err, ai.ErrIndexDimension) {
							// This chat uses the full schema; the next one starts
							// a build that embeds every table at the new size.
							s.index.rebuild(input.ConnectionID)
						}
						if err == nil && len(hits) > 0 {
							var parts []string
							for _, h := range hits {
								parts = append(parts, h.DDL)
							}
							ddl = strings.Join(parts, "\n\n")
						}
					}
					if ddl == "" {
						// Full-schema fallbacks always cache at connection scope, so a
						// table-scoped chat cannot pin a full-schema entry under its
						// table key. (Why)
						fullKey := schemaCacheKey(input.ConnectionID, "", "")
						if cached := s.cache.get(fullKey, aiSchemaCacheTime); cached != nil {
							ddl = cached.(string)
						} else {
							ddl, err = ai.BuildSchemaContext(ctx, adapter)
							if err != nil {
								return "", errors.New("Schema context is unavailable due to an error")
							}
							s.cache.set(fullKey, ddl)
						}
					}
				}
				if profile.Kind == engines.KindPostgres {
					vectorPrompt = s.resolvePostgresVectorPrompt(ctx, input.ConnectionID, profile)
				}
			}
		}
		if profile != nil && profile.Kind == engines.KindPostgres && vectorPrompt == "" {
			vectorPrompt = s.resolvePostgresVectorPrompt(ctx, input.ConnectionID, profile)
		}
	}

	if input.ConnectionID != "" && latestUserMsg != "" {
		var db *string
		if input.MongoDatabase != "" {
			db = &input.MongoDatabase
		}
		if _, err := s.st.SaveChatMessage(input.ConnectionID, "user", latestUserMsg, db); err != nil {
			return "", err
		}
	}

	systemPrompt := buildSystemPrompt(ddl, mongoSchema, connectionKind, vectorPrompt)
	llmMessages := append([]ai.ChatMessage{{Role: "system", Content: systemPrompt}}, input.Messages...)

	requestID := newRequestID()
	chatCtx, cancel := context.WithCancel(context.Background())
	s.chatsMu.Lock()
	s.chats[requestID] = cancel
	s.chatsMu.Unlock()

	go s.runChat(chatCtx, requestID, input, llmMessages, providerName, config)
	return requestID, nil
}

// CancelChat aborts a running stream — the AbortController.cancel port.
func (s *AiService) CancelChat(requestID string) {
	s.chatsMu.Lock()
	cancel := s.chats[requestID]
	s.chatsMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *AiService) emitChat(requestID string, ev chatEvent) {
	if s.emit != nil {
		s.emit("chat:"+requestID, ev)
	}
}

func (s *AiService) runChat(ctx context.Context, requestID string, input ChatInput, llmMessages []ai.ChatMessage, providerName string, config store.AIProviderConfig) {
	defer func() {
		s.chatsMu.Lock()
		delete(s.chats, requestID)
		s.chatsMu.Unlock()
	}()

	// Stream the provider response — including any fenced SQL — straight to the
	// chat. The AI flow never runs provider-generated SQL or sends database
	// result rows to the provider; the SQL editor is the explicit execution
	// path, so the user reviews and chooses when to run the query. (Why)
	var answer strings.Builder
	err := ai.ChatStream(ctx, providerName, ai.ProviderConfig(config), llmMessages, func(d string) {
		answer.WriteString(d)
		s.emitChat(requestID, chatEvent{Type: "content", Delta: d})
	})
	if err != nil {
		s.emitChat(requestID, chatEvent{Type: "error", Message: err.Error()})
		return
	}

	if finalAnswer := answer.String(); input.ConnectionID != "" && finalAnswer != "" {
		var db *string
		if input.MongoDatabase != "" {
			db = &input.MongoDatabase
		}
		_, _ = s.st.SaveChatMessage(input.ConnectionID, "assistant", finalAnswer, db)
	}
	s.emitChat(requestID, chatEvent{Type: "done"})
}

// buildMongoSchemaContext ports the route helper: db-scoped collections with
// sample-document fields, or all user databases as fallback.
func (s *AiService) buildMongoSchemaContext(ctx context.Context, adapter dbmongo.Operations, database string) (string, error) {
	var lines []string
	writeCollection := func(db, collName string) {
		stats, err := adapter.GetCollectionStats(ctx, db, collName)
		if err != nil {
			return
		}
		count := int64(0)
		if stats != nil {
			count = stats.DocumentCount
		}
		lines = append(lines, fmt.Sprintf("### %s (%d docs)", collName, count))
		if count > 0 {
			res, err := adapter.FindDocuments(ctx, dbmongo.FindDocumentsInput{Collection: collName, Database: db, Limit: 1})
			if err == nil && len(res.Documents) > 0 {
				sample := res.Documents[0]
				fields := make([]string, 0, 15)
				keys := make([]string, 0, len(sample))
				for k := range sample {
					keys = append(keys, k)
				}
				for i := 0; i < len(keys) && i < 15; i++ {
					k := keys[i]
					v := sample[k]
					typ := "object"
					switch v.(type) {
					case nil:
						typ = "null"
					case []any:
						typ = "array"
					case string:
						typ = "string"
					case bool:
						typ = "boolean"
					case float64, float32, int, int32, int64:
						typ = "number"
					}
					fields = append(fields, fmt.Sprintf("  %s: %s", k, typ))
				}
				lines = append(lines, "Fields:", strings.Join(fields, "\n"))
			}
		}
	}

	if database != "" {
		lines = append(lines, "## Database: "+database)
		collections, err := adapter.ListCollections(ctx, database)
		if err != nil {
			return "", err
		}
		for i, coll := range collections {
			if i >= 10 {
				break
			}
			writeCollection(database, coll.Name)
			lines = append(lines, "")
		}
		return strings.Join(lines, "\n"), nil
	}

	databases, err := adapter.ListDatabases(ctx)
	if err != nil {
		return "", err
	}
	if len(databases) == 0 {
		return "", nil
	}
	lines = append(lines, "MongoDB Databases:")
	system := map[string]bool{"admin": true, "local": true, "config": true}
	count := 0
	for _, db := range databases {
		if system[db.Name] || count >= 10 {
			continue
		}
		count++
		lines = append(lines, "## "+db.Name)
		collections, err := adapter.ListCollections(ctx, db.Name)
		if err != nil {
			continue
		}
		for i, coll := range collections {
			if i >= 10 {
				break
			}
			writeCollection(db.Name, coll.Name)
		}
		lines = append(lines, "")
	}
	return strings.Join(lines, "\n"), nil
}

// resolvePostgresVectorPrompt mirrors resolvePostgresVectorPrompt: cached per
// connection, capability probe failure → nil.
func (s *AiService) resolvePostgresVectorPrompt(ctx context.Context, connectionID string, profile *store.Profile) string {
	key := "ai-pgvector:" + connectionID
	if cached := s.cache.get(key, aiSchemaCacheTime); cached != nil {
		return cached.(string)
	}
	password, _ := s.st.GetProfilePassword(connectionID)
	var port int64
	if profile.Port != nil {
		port = *profile.Port
	}
	cp := engines.ConnProfile{
		Host:        strOf(profile.Host),
		Port:        port,
		Database:    strOf(profile.Database),
		Username:    strOf(profile.Username),
		Password:    password,
		HasPassword: true,
		SSL:         profile.SSL,
		SSLCACert:   strOf(profile.SSLCACert),
	}
	capability, err := postgres.DetectPgVectorCapability(ctx, cp)
	if err != nil || capability == nil || !capability.Available || len(capability.Columns) == 0 {
		return ""
	}
	var columns, indexes []string
	for i, c := range capability.Columns {
		if i >= 8 {
			break
		}
		columns = append(columns, fmt.Sprintf("- %s.%s.%s (%dd)", c.TableSchema, c.TableName, c.ColumnName, c.Dimensions))
	}
	for i, ix := range capability.Indexes {
		if i >= 8 {
			break
		}
		indexes = append(indexes, fmt.Sprintf("- %s.%s.%s via %s/%s", ix.TableSchema, ix.TableName, ix.ColumnName, ix.Method, ix.Operator))
	}
	parts := []string{
		"This PostgreSQL connection includes pgvector support for " + connectionID + ".",
		"When the user asks for vector similarity search, prefer native pgvector SQL with the vector operators below:",
		"- `<=>` for cosine distance",
		"- `<->` for L2 distance",
		"- `<#>` for inner product",
		"Vector columns:",
		strings.Join(columns, "\n"),
	}
	if len(indexes) > 0 {
		parts = append(parts, "Vector indexes:\n"+strings.Join(indexes, "\n"))
	}
	prompt := strings.Join(parts, "\n")
	s.cache.set(key, prompt)
	return prompt
}

func buildSystemPrompt(ddl, mongoSchema, connectionKind, vectorPrompt string) string {
	prompt := `You are a database assistant embedded in a database admin tool called kamehadb. Your job is to help users write queries and understand their data.

Rules:
- Be concise. Put the natural-language answer FIRST, then put the SQL query in a code block at the bottom. Never guess actual row counts or values — you only have the schema.
- Default to read-only queries. If the user asks for a write, note the risk before providing it.
- Always use the correct language tag for the code block (see per-database rules below).`

	switch connectionKind {
	case engines.KindRedis:
		prompt += "\n\nCurrent connection: Redis.\n- Use ```redis``` blocks with Redis CLI syntax only.\n- Prefer read-only commands: SCAN, TYPE, TTL, MEMORY USAGE, INFO, DBSIZE, HGETALL, LRANGE, SMEMBERS, ZRANGE.\n- Do NOT use SQL or JavaScript syntax."
	case engines.KindMongoDB:
		prompt += "\n\nCurrent connection: MongoDB.\n- Use ```javascript``` blocks for all queries (filter, find, aggregate, etc.).\n- Do NOT use SQL syntax.\n- Write the query using direct shell syntax: `db.collectionName.find(...)` or `db.collectionName.aggregate([...])`.\n- Prefix the query with a comment explaining what it does."
	case appengines.KindTigerBeetle:
		prompt += "\n\nCurrent connection: TigerBeetle (financial transaction database).\n- Do NOT use SQL, MongoDB, or Redis syntax.\n- TigerBeetle is a double-entry accounting database with accounts and transfers.\n- Use the TigerBeetle CLI syntax or Node.js client API in ```javascript``` blocks.\n- Key operations: create_accounts, lookup_accounts, create_transfers, lookup_transfers, get_account_transfers, get_account_balances.\n- Accounts have: id (u128), debits_posted, debits_pending, credits_posted, credits_pending, flags, ledger, code.\n- Transfers have: id (u128), debit_account_id, credit_account_id, amount, flags, ledger, code.\n- Prefer read-only operations: lookup_accounts, lookup_transfers, get_account_balances."
	case "":
	default:
		prompt += fmt.Sprintf("\n\nCurrent connection: %s (SQL).\n- Use ```sql``` blocks only. Do NOT use ```javascript``` or ```js``` — this is a SQL database, not MongoDB.\n- The user reviews and runs your SQL in the editor; the system never executes it for you and never sends the results back. Never guess actual row counts or values — you only have the schema.\n- Write queries directly without extra back-and-forth.", connectionKind)
	}
	if ddl != "" {
		prompt += "\n\nThe current database schema is:\n\n" + ddl
	}
	if mongoSchema != "" {
		prompt += "\n\n" + mongoSchema
	}
	if vectorPrompt != "" {
		prompt += "\n\n" + vectorPrompt
	}
	return prompt
}
