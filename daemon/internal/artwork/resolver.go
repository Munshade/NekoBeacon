package artwork

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"nekobeacon/daemon/internal/protocol"
)

const (
	defaultBaseURL = "https://itunes.apple.com"
	maxCacheSize   = 500
	hitTTL         = 30 * 24 * time.Hour
	missTTL        = 6 * time.Hour
	errorCooldown  = 2 * time.Minute
	maxRespBytes   = 128 * 1024
)

type cacheEntry struct {
	Key       string `json:"key"`
	URL       string `json:"url"`
	ExpiresAt int64  `json:"expiresAt"`
	transient bool
}

type Resolver struct {
	mu              sync.Mutex
	cachePath       string
	baseURL         string
	httpClient      *http.Client
	maxEntries      int
	externalEnabled bool
	entries         map[string]cacheEntry
	order           []string
	now             func() time.Time
}

func NewResolver(cachePath string) *Resolver {
	r := &Resolver{
		cachePath: cachePath,
		baseURL:   defaultBaseURL,
		httpClient: &http.Client{
			Timeout: 3 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		maxEntries:      maxCacheSize,
		externalEnabled: false, // Strictly opt-in to avoid leaking track metadata to Apple.
		entries:         make(map[string]cacheEntry),
		now:             time.Now,
	}
	r.load()
	return r
}

func (r *Resolver) SetExternalLookup(enabled bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.externalEnabled = enabled
}

func (r *Resolver) ExternalLookupEnabled() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.externalEnabled
}

func hashCacheKey(artist, album, title string) string {
	normalized := strings.ToLower(strings.TrimSpace(artist) + "|" + strings.TrimSpace(album) + "|" + strings.TrimSpace(title))
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}

func isValidHashedKey(k string) bool {
	if len(k) != 64 {
		return false
	}
	for _, c := range k {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func (r *Resolver) Resolve(ctx context.Context, state protocol.TrackState) string {
	if protocol.IsAllowedArtworkURL(state.ArtworkURL) {
		return state.ArtworkURL
	}
	if !r.ExternalLookupEnabled() {
		return ""
	}
	title := strings.TrimSpace(state.Title)
	artist := strings.TrimSpace(state.Artist)
	album := strings.TrimSpace(state.Album)
	if title == "" {
		return ""
	}

	key := hashCacheKey(artist, album, title)
	now := r.now()

	if cachedURL, ok := r.getCached(key, now); ok {
		return cachedURL
	}

	query := title
	if artist != "" {
		query = artist + " " + title
	}
	fetched, transientErr := r.fetchITunes(ctx, query)
	if fetched != "" {
		r.putCached(key, fetched, now.Add(hitTTL), false)
		return fetched
	}
	if transientErr {
		r.putCached(key, "", now.Add(errorCooldown), true)
		return ""
	}
	r.putCached(key, "", now.Add(missTTL), false)
	return ""
}

func (r *Resolver) removeFromOrderLocked(key string) {
	for i, existing := range r.order {
		if existing == key {
			r.order = append(r.order[:i], r.order[i+1:]...)
			return
		}
	}
}

func (r *Resolver) getCached(key string, now time.Time) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	entry, ok := r.entries[key]
	if !ok {
		return "", false
	}
	if entry.ExpiresAt <= now.Unix() {
		delete(r.entries, key)
		r.removeFromOrderLocked(key)
		return "", false
	}
	if entry.URL != "" && !protocol.IsAllowedArtworkURL(entry.URL) {
		delete(r.entries, key)
		r.removeFromOrderLocked(key)
		return "", false
	}
	return entry.URL, true
}

func (r *Resolver) putCached(key, urlStr string, expiresAt time.Time, transient bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.entries[key]; exists {
		r.removeFromOrderLocked(key)
	} else if len(r.order) >= r.maxEntries {
		evict := r.order[0]
		r.order = r.order[1:]
		delete(r.entries, evict)
	}
	r.order = append(r.order, key)
	r.entries[key] = cacheEntry{
		Key:       key,
		URL:       urlStr,
		ExpiresAt: expiresAt.Unix(),
		transient: transient,
	}
	if !transient {
		r.saveLocked()
	}
}

func (r *Resolver) fetchITunes(ctx context.Context, query string) (string, bool) {
	endpoint := fmt.Sprintf("%s/search?entity=song&limit=1&term=%s", strings.TrimRight(r.baseURL, "/"), url.QueryEscape(query))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", true
	}
	req.Header.Set("User-Agent", "NekoBeacon/1.0")

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return "", true
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", true
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes))
	if err != nil {
		return "", true
	}

	var parsed struct {
		ResultCount int `json:"resultCount"`
		Results     []struct {
			ArtworkURL100 string `json:"artworkUrl100"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", true
	}
	if len(parsed.Results) == 0 {
		return "", false
	}

	raw := strings.Replace(parsed.Results[0].ArtworkURL100, "100x100bb", "600x600bb", 1)
	if !protocol.IsAllowedArtworkURL(raw) {
		return "", false
	}
	return raw, false
}

func (r *Resolver) load() {
	if r.cachePath == "" {
		return
	}
	raw, err := os.ReadFile(r.cachePath)
	if err != nil {
		return
	}
	var items []cacheEntry
	if err := json.Unmarshal(raw, &items); err != nil {
		return
	}
	now := r.now().Unix()
	hadLegacyPlaintext := false
	for _, item := range items {
		if !isValidHashedKey(item.Key) {
			hadLegacyPlaintext = true
			continue
		}
		if item.ExpiresAt <= now {
			continue
		}
		if item.URL != "" && !protocol.IsAllowedArtworkURL(item.URL) {
			continue
		}
		if _, dup := r.entries[item.Key]; dup {
			continue
		}
		if len(r.order) >= r.maxEntries {
			break
		}
		r.entries[item.Key] = item
		r.order = append(r.order, item.Key)
	}
	if hadLegacyPlaintext {
		// Automatically scrub legacy plaintext track history cache from disk.
		r.saveLocked()
	}
}

func (r *Resolver) saveLocked() {
	if r.cachePath == "" {
		return
	}
	items := make([]cacheEntry, 0, len(r.order))
	for _, key := range r.order {
		if e, ok := r.entries[key]; ok && !e.transient {
			items = append(items, e)
		}
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return
	}
	dir := filepath.Dir(r.cachePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, "art-cache-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	if err := os.Rename(tmpName, r.cachePath); err != nil {
		_ = os.Remove(tmpName)
	}
}
