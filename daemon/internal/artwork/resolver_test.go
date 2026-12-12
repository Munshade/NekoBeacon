package artwork

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nekobeacon/daemon/internal/protocol"
)

func TestResolverDefaultDisablesExternalLookup(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.NotFound(w, r)
	}))
	defer srv.Close()

	res := NewResolver(filepath.Join(t.TempDir(), "art-cache.json"))
	res.baseURL = srv.URL

	// Direct allowlisted URL still works with external lookup disabled.
	gotDirect := res.Resolve(context.Background(), protocol.TrackState{
		Title:      "Song",
		Artist:     "Artist",
		ArtworkURL: "https://lh3.googleusercontent.com/direct",
	})
	if gotDirect != "https://lh3.googleusercontent.com/direct" {
		t.Fatalf("expected direct URL, got %q", gotDirect)
	}

	// Missing artwork URL must make zero external calls by default.
	gotEmpty := res.Resolve(context.Background(), protocol.TrackState{
		Title:  "Private Audio",
		Artist: "Secret Artist",
	})
	if gotEmpty != "" || hits.Load() != 0 {
		t.Fatalf("expected zero external lookups when disabled; hits=%d got=%q", hits.Load(), gotEmpty)
	}
}

func TestResolverOptInHashesCacheKeysAndScrubsLegacyPlaintext(t *testing.T) {
	var hits atomic.Int32
	var returnURL string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"resultCount": 1,
			"results": []map[string]string{
				{"artworkUrl100": returnURL},
			},
		})
	}))
	defer srv.Close()

	cacheFile := filepath.Join(t.TempDir(), "art-cache.json")
	// Seed a legacy plaintext cache entry and verify it is scrubbed on startup.
	legacy, _ := json.Marshal([]cacheEntry{{
		Key:       "legacy artist|legacy album|legacy song",
		URL:       "https://is1-ssl.mzstatic.com/image/thumb/old/600x600bb.jpg",
		ExpiresAt: time.Now().Add(time.Hour).Unix(),
	}})
	_ = os.WriteFile(cacheFile, legacy, 0o600)

	res := NewResolver(cacheFile)
	res.baseURL = srv.URL
	res.SetExternalLookup(true)

	scrubbedBytes, _ := os.ReadFile(cacheFile)
	if strings.Contains(string(scrubbedBytes), "legacy song") {
		t.Fatalf("expected legacy plaintext cache entry to be scrubbed on load: %s", scrubbedBytes)
	}

	returnURL = "https://is1-ssl.mzstatic.com/image/thumb/Music/source/100x100bb.jpg"
	track := protocol.TrackState{Title: "Track A", Artist: "Artist A"}

	got1 := res.Resolve(context.Background(), track)
	if got1 != "https://is1-ssl.mzstatic.com/image/thumb/Music/source/600x600bb.jpg" {
		t.Fatalf("unexpected resolved URL: %q", got1)
	}
	got2 := res.Resolve(context.Background(), track)
	if got2 != got1 || hits.Load() != 1 {
		t.Fatalf("expected cached hit without extra HTTP request; hits=%d got2=%q", hits.Load(), got2)
	}

	rawCache, _ := os.ReadFile(cacheFile)
	if strings.Contains(string(rawCache), "Track A") || strings.Contains(string(rawCache), "Artist A") {
		t.Fatalf("cache file must not contain plaintext track names: %s", rawCache)
	}

	// Reload from disk cache using hashed key.
	res2 := NewResolver(cacheFile)
	res2.baseURL = srv.URL
	res2.SetExternalLookup(true)
	if got3 := res2.Resolve(context.Background(), track); got3 != got1 || hits.Load() != 1 {
		t.Fatalf("expected disk cache hit; hits=%d got3=%q", hits.Load(), got3)
	}

	// Reject disallowed external artwork host.
	returnURL = "https://evil.example.com/100x100bb.jpg"
	gotBad := res.Resolve(context.Background(), protocol.TrackState{Title: "Track B", Artist: "Artist B"})
	if gotBad != "" {
		t.Fatalf("expected disallowed host to return empty string, got %q", gotBad)
	}
}

func TestResolverRejectsRedirectsAndShortCooldownOnTransientErrors(t *testing.T) {
	var targetHits atomic.Int32
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"resultCount": 1,
			"results":     []map[string]string{{"artworkUrl100": "https://is1-ssl.mzstatic.com/image/thumb/x/100x100bb.jpg"}},
		})
	}))
	defer redirectTarget.Close()

	var mode atomic.Int32 // 0=redirect, 1=500, 2=200 hit
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch mode.Load() {
		case 0:
			http.Redirect(w, r, redirectTarget.URL, http.StatusFound)
		case 1:
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"resultCount": 1,
				"results":     []map[string]string{{"artworkUrl100": "https://is1-ssl.mzstatic.com/image/thumb/ok/100x100bb.jpg"}},
			})
		}
	}))
	defer srv.Close()

	now := time.Unix(1795700000, 0)
	cacheFile := filepath.Join(t.TempDir(), "art-cache.json")
	res := NewResolver(cacheFile)
	res.baseURL = srv.URL
	res.now = func() time.Time { return now }
	res.SetExternalLookup(true)

	track := protocol.TrackState{Title: "Redirect Song", Artist: "Artist"}
	if got := res.Resolve(context.Background(), track); got != "" {
		t.Fatalf("expected redirect to be rejected, got %q", got)
	}
	if targetHits.Load() != 0 {
		t.Fatalf("redirect target must never be contacted, got %d hits", targetHits.Load())
	}

	// Transient 503 error uses 2-minute cooldown, not 6-hour miss, and does not persist to disk.
	mode.Store(1)
	trackErr := protocol.TrackState{Title: "Transient Song", Artist: "Artist"}
	if got := res.Resolve(context.Background(), trackErr); got != "" {
		t.Fatalf("expected empty on 503, got %q", got)
	}
	hitsAfterFirst := hits.Load()
	// Within 2 minutes: cooldown avoids hammering upstream.
	now = now.Add(1 * time.Minute)
	if got := res.Resolve(context.Background(), trackErr); got != "" || hits.Load() != hitsAfterFirst {
		t.Fatalf("expected transient cooldown hit within 2m; hits=%d vs %d", hits.Load(), hitsAfterFirst)
	}
	// After 2 minutes: retries and succeeds when upstream recovers.
	mode.Store(2)
	now = now.Add(2 * time.Minute)
	gotRecovered := res.Resolve(context.Background(), trackErr)
	if gotRecovered != "https://is1-ssl.mzstatic.com/image/thumb/ok/600x600bb.jpg" {
		t.Fatalf("expected recovery after 2m transient cooldown, got %q", gotRecovered)
	}
}
