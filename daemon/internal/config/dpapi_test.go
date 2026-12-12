package config

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"nekobeacon/daemon/internal/protocol"
)

func TestDefaultRelayURLIsEmpty(t *testing.T) {
	if DefaultRelayURL != "" {
		t.Fatalf("expected DefaultRelayURL to be empty in source, got %q", DefaultRelayURL)
	}
}

func TestDPAPIRoundTrip(t *testing.T) {
	secret := []byte("super-secret-e2ee-key-material")
	enc, err := ProtectDPAPI(secret)
	if err != nil {
		t.Fatalf("ProtectDPAPI: %v", err)
	}
	if bytes.Equal(enc, secret) {
		t.Fatalf("DPAPI output must not equal plaintext")
	}
	dec, err := UnprotectDPAPI(enc)
	if err != nil {
		t.Fatalf("UnprotectDPAPI: %v", err)
	}
	if !bytes.Equal(dec, secret) {
		t.Fatalf("DPAPI round-trip mismatch")
	}
}

func TestSaveLoadAndAutoInitConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.dat")

	autoCfg, created, err := EnsureInitialized(path)
	if err != nil {
		t.Fatalf("EnsureInitialized: %v", err)
	}
	if !created {
		t.Fatalf("expected created=true on first run")
	}
	if autoCfg.PhonePaired || autoCfg.DisplayMode != protocol.DisplayModeArtist {
		t.Fatalf("unexpected defaults: %+v", autoCfg)
	}

	in := Config{
		DiscordAppID:          "123456789012345678",
		RelayURL:              "https://relay.example.workers.dev",
		RelayAccessKey:        "private-key",
		PhonePaired:           true,
		RoomID:                "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		PubHash:               "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB",
		SubscriberToken:       "CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC",
		E2EEKey:               "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8",
		DisplayMode:           protocol.DisplayModeTrack,
		ExternalArtworkLookup: true,
	}
	if err := SaveConfig(path, in); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	out, created2, err := EnsureInitialized(path)
	if err != nil {
		t.Fatalf("EnsureInitialized existing: %v", err)
	}
	if created2 {
		t.Fatalf("expected created=false on existing config")
	}
	if out != in {
		t.Fatalf("config mismatch: got %+v, want %+v", out, in)
	}
	if !out.HasCompleteRelayPairing() {
		t.Fatalf("expected HasCompleteRelayPairing=true")
	}
}

func TestEnsureInitializedRecoversCorruptDPAPIFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.dat")
	corruptData := []byte("not-a-valid-dpapi-blob-at-all")
	if err := os.WriteFile(path, corruptData, 0o600); err != nil {
		t.Fatalf("write corrupt config: %v", err)
	}

	cfg, created, err := EnsureInitialized(path)
	if err != nil {
		t.Fatalf("expected clean recovery from corrupt DPAPI blob, got error: %v", err)
	}
	if !created {
		t.Fatalf("expected created=true after corrupt config recovery")
	}
	if cfg.PhonePaired || cfg.DisplayMode != protocol.DisplayModeArtist {
		t.Fatalf("unexpected recovered defaults: %+v", cfg)
	}

	bakBytes, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatalf("expected backup file at config.dat.bak: %v", err)
	}
	if !bytes.Equal(bakBytes, corruptData) {
		t.Fatalf("backup content mismatch: got %q", bakBytes)
	}

	// Subsequent load succeeds cleanly without re-creating.
	reloaded, createdAgain, err := EnsureInitialized(path)
	if err != nil || createdAgain || reloaded != cfg {
		t.Fatalf("unexpected reload after recovery: cfg=%+v created=%v err=%v", reloaded, createdAgain, err)
	}
}

func TestUpdateConfigConcurrentMutex(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.dat")
	var wg sync.WaitGroup
	errCh := make(chan error, 8)

	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 5; i++ {
			if _, err := UpdateConfig(path, func(c *Config) {
				c.DiscordAppID = "123456789012345678"
			}); err != nil {
				errCh <- err
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 5; i++ {
			if _, err := UpdateConfig(path, func(c *Config) {
				c.RelayURL = "https://relay.example.com"
			}); err != nil {
				errCh <- err
				return
			}
		}
	}()
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent UpdateConfig error: %v", err)
	}

	finalCfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig after concurrent updates: %v", err)
	}
	if finalCfg.DiscordAppID != "123456789012345678" || finalCfg.RelayURL != "https://relay.example.com" {
		t.Fatalf("lost update under concurrent UpdateConfig: %+v", finalCfg)
	}
}

func TestConfigValidators(t *testing.T) {
	// RelayURL
	if got, err := ValidateRelayURL("https://relay.example.com/"); err != nil || got != "https://relay.example.com" {
		t.Fatalf("expected valid https relay URL, got %q err=%v", got, err)
	}
	if got, err := ValidateRelayURL(""); err != nil || got != "" {
		t.Fatalf("expected empty relay URL allowed, got %q err=%v", got, err)
	}
	for _, bad := range []string{
		"http://relay.example.com",
		"https://",
		"https://user:pass@relay.example.com",
		"https://relay.example.com?foo=bar",
		"https://relay.example.com#frag",
		"https:opaque.example.com",
		"https://relay.example.com/has space",
	} {
		if _, err := ValidateRelayURL(bad); err == nil {
			t.Fatalf("expected ValidateRelayURL(%q) to fail", bad)
		}
	}

	// DiscordAppID
	if got, err := ValidateDiscordAppID("123456789012345678"); err != nil || got != "123456789012345678" {
		t.Fatalf("expected valid DiscordAppID, got %q err=%v", got, err)
	}
	for _, bad := range []string{"12345", "123456789012345678901", "12345678901234567a", "not-a-snowflake"} {
		if _, err := ValidateDiscordAppID(bad); err == nil {
			t.Fatalf("expected ValidateDiscordAppID(%q) to fail", bad)
		}
	}

	// RelayAccessKey
	if got, err := ValidateRelayAccessKey("secret_key-123!@#"); err != nil || got != "secret_key-123!@#" {
		t.Fatalf("expected valid RelayAccessKey, got %q err=%v", got, err)
	}
	for _, bad := range []string{
		"has space",
		"has\nnewline",
		"non-ascii-\xc3\xa9",
		strings.Repeat("a", 257),
	} {
		if _, err := ValidateRelayAccessKey(bad); err == nil {
			t.Fatalf("expected ValidateRelayAccessKey(%q) to fail", bad)
		}
	}
}
