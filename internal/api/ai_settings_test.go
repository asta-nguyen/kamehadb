package api

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/asta-nguyen/kamehadb/internal/store"
)

func newAISettingsTestService(t *testing.T) (*AiService, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "kamehadb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := &AiService{st: st, cache: newTTLCache(), chats: map[string]context.CancelFunc{}}
	if err := svc.SaveAISettings(AISettingsView{
		ActiveProvider: "9router",
		Providers: map[string]AIProviderView{
			"9router": {Enabled: true, Model: "m", BaseURL: "https://router.example/v1", APIKey: "sk-saved"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	return svc, st
}

func savedKey(t *testing.T, st *store.Store, provider string) string {
	t.Helper()
	settings, err := st.GetAISettings()
	if err != nil {
		t.Fatal(err)
	}
	return settings.Providers[provider].APIKey
}

// The webview only learns that a key exists, never the key itself. (Why)
func TestGetAISettingsHidesAPIKeys(t *testing.T) {
	svc, _ := newAISettingsTestService(t)
	view, err := svc.GetAISettings()
	if err != nil {
		t.Fatal(err)
	}
	cfg := view.Providers["9router"]
	if cfg.APIKey != "" || !cfg.HasAPIKey {
		t.Fatalf("got %+v, want blank key with hasApiKey", cfg)
	}
	if view.Providers["openai"].HasAPIKey {
		t.Fatal("openai has no saved key")
	}
}

func TestSaveAISettingsKeepsKeyOnlyForSameBaseURL(t *testing.T) {
	svc, st := newAISettingsTestService(t)

	// Same base URL (trailing slash only), blank key: the saved key stays.
	if err := svc.SaveAISettings(AISettingsView{ActiveProvider: "9router", Providers: map[string]AIProviderView{
		"9router": {Enabled: true, Model: "m2", BaseURL: "https://router.example/v1/"},
	}}); err != nil {
		t.Fatal(err)
	}
	if got := savedKey(t, st, "9router"); got != "sk-saved" {
		t.Fatalf("key after same-URL save = %q", got)
	}

	// New base URL, blank key: the key is not sent to the new endpoint, so
	// the active provider now fails validation and nothing is saved.
	if err := svc.SaveAISettings(AISettingsView{ActiveProvider: "9router", Providers: map[string]AIProviderView{
		"9router": {Enabled: true, Model: "m2", BaseURL: "https://evil.example/v1"},
	}}); err == nil {
		t.Fatal("want validation error when the key would move to a new base URL")
	}
	if got := savedKey(t, st, "9router"); got != "sk-saved" {
		t.Fatalf("refused save changed the key to %q", got)
	}

	// New base URL on an inactive provider: saved, with the key dropped.
	if err := svc.SaveAISettings(AISettingsView{ActiveProvider: "ollama-local", Providers: map[string]AIProviderView{
		"ollama-local": {Enabled: true, Model: "llama3.1", BaseURL: "http://localhost:11434/v1"},
		"9router":      {Enabled: true, Model: "m2", BaseURL: "https://evil.example/v1"},
	}}); err != nil {
		t.Fatal(err)
	}
	if got := savedKey(t, st, "9router"); got != "" {
		t.Fatalf("key followed the new base URL: %q", got)
	}
}

func TestSaveAISettingsClearsAndReplacesKey(t *testing.T) {
	svc, st := newAISettingsTestService(t)
	if err := svc.SaveAISettings(AISettingsView{ActiveProvider: "9router", Providers: map[string]AIProviderView{
		"9router": {Enabled: true, Model: "m", BaseURL: "https://router.example/v1", APIKey: "sk-new"},
	}}); err != nil {
		t.Fatal(err)
	}
	if got := savedKey(t, st, "9router"); got != "sk-new" {
		t.Fatalf("key = %q, want sk-new", got)
	}
	if err := svc.SaveAISettings(AISettingsView{ActiveProvider: "ollama-local", Providers: map[string]AIProviderView{
		"ollama-local": {Enabled: true, Model: "llama3.1", BaseURL: "http://localhost:11434/v1"},
		"9router":      {Enabled: false, Model: "m", BaseURL: "https://router.example/v1", ClearAPIKey: true},
	}}); err != nil {
		t.Fatal(err)
	}
	if got := savedKey(t, st, "9router"); got != "" {
		t.Fatalf("cleared key still saved: %q", got)
	}
}

func TestModelsAPIKeyUsesSavedKeyOnlyForSavedBaseURL(t *testing.T) {
	svc, _ := newAISettingsTestService(t)
	cases := []struct {
		provider, baseURL, typed, want string
	}{
		{"9router", "https://router.example/v1", "", "sk-saved"},
		{"9router", "https://router.example/v1", "sk-typed", "sk-typed"},
		{"9router", "https://evil.example/v1", "", ""},
		{"", "https://router.example/v1", "", ""},
	}
	for _, c := range cases {
		got, err := svc.modelsAPIKey(c.provider, c.baseURL, c.typed)
		if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("modelsAPIKey(%q, %q, %q) = %q, want %q", c.provider, c.baseURL, c.typed, got, c.want)
		}
	}
}
