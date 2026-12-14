package webui

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nekobeacon/daemon/internal/protocol"
)

func TestWebUISecurityAndQRPairingFlow(t *testing.T) {
	mode := protocol.DisplayModeArtist
	paired := false
	hasKey := true
	var clearedKey atomic.Bool

	srv := NewServer(Hooks{
		GetStatus: func() StatusSnapshot {
			return StatusSnapshot{
				DisplayMode:              mode,
				PhonePaired:              paired,
				HasEffectiveDiscordAppID: true,
				HasEffectiveRelayURL:     true,
				HasRelayAccessKey:        hasKey,
			}
		},
		SetDisplayMode: func(m protocol.DisplayMode) error {
			mode = m
			return nil
		},
		StartPairing: func() (string, error) {
			return "nekobeacon://pair?v=2&r=https%3A%2F%2Frelay.example&id=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA&p=BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB&sh=CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC&k=AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8", nil
		},
		UnpairPhone: func() error {
			paired = false
			return nil
		},
		UpdateAdvanced: func(relayURL, relayAccessKey string, clearRelayAccessKey bool, discordAppID string) error {
			if clearRelayAccessKey {
				hasKey = false
				clearedKey.Store(true)
			}
			return nil
		},
	})
	defer srv.Stop()

	launchURL, err := srv.EnsureRunning()
	if err != nil {
		t.Fatalf("EnsureRunning: %v", err)
	}
	parsedLaunch, err := url.Parse(launchURL)
	if err != nil {
		t.Fatalf("parse launchURL: %v", err)
	}
	baseURL := "http://" + parsedLaunch.Host
	bootstrapNonce := parsedLaunch.Query().Get("t")

	// 1. Unauthenticated /api/status must return 401.
	resp, err := http.Get(baseURL + "/api/status")
	if err != nil {
		t.Fatalf("GET /api/status: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without session cookie, got %d", resp.StatusCode)
	}

	// 2. DNS rebinding (wrong Host header) must return 403.
	rebindReq, _ := http.NewRequest(http.MethodGet, launchURL, nil)
	rebindReq.Host = "evil.example:12345"
	rebindResp, err := http.DefaultClient.Do(rebindReq)
	if err != nil {
		t.Fatalf("rebind request: %v", err)
	}
	rebindResp.Body.Close()
	if rebindResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for forged Host header, got %d", rebindResp.StatusCode)
	}

	// 3. Exchange single-use /auth?t=<nonce> for independent HttpOnly nb_session cookie.
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	authResp, err := client.Get(launchURL)
	if err != nil {
		t.Fatalf("GET launchURL: %v", err)
	}
	authResp.Body.Close()
	if authResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after auth redirect, got %d", authResp.StatusCode)
	}
	if authResp.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("expected Referrer-Policy: no-referrer, got %q", authResp.Header.Get("Referrer-Policy"))
	}
	if csp := authResp.Header.Get("Content-Security-Policy"); strings.Contains(csp, "unsafe-inline") {
		t.Fatalf("CSP must not contain unsafe-inline, got %q", csp)
	}
	cookies := jar.Cookies(parsedLaunch)
	if len(cookies) == 0 || cookies[0].Name != sessionCookieName {
		t.Fatalf("expected nb_session cookie to be set")
	}
	if cookies[0].Value == bootstrapNonce {
		t.Fatalf("session cookie must be independent of single-use bootstrap nonce")
	}

	// 3b. Replaying the same bootstrap nonce must fail with 401.
	replayResp, err := http.Get(launchURL)
	if err != nil {
		t.Fatalf("replay GET launchURL: %v", err)
	}
	replayResp.Body.Close()
	if replayResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 when replaying single-use bootstrap nonce, got %d", replayResp.StatusCode)
	}

	// 3c. Embedded /app.js and /app.css load cleanly with session cookie.
	for _, asset := range []struct {
		path string
		ct   string
	}{
		{"/app.js", "application/javascript"},
		{"/app.css", "text/css"},
	} {
		aResp, err := client.Get(baseURL + asset.path)
		if err != nil {
			t.Fatalf("GET %s: %v", asset.path, err)
		}
		aResp.Body.Close()
		if aResp.StatusCode != http.StatusOK || !strings.Contains(aResp.Header.Get("Content-Type"), asset.ct) {
			t.Fatalf("unexpected response for %s: status=%d ct=%q", asset.path, aResp.StatusCode, aResp.Header.Get("Content-Type"))
		}
	}

	// 4. POST without valid Origin must return 403.
	badOriginReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/preferences", bytes.NewBufferString(`{"displayMode":2}`))
	badOriginReq.Header.Set("Origin", "https://attacker.example")
	badOriginReq.Header.Set("Content-Type", "application/json")
	badOriginResp, err := client.Do(badOriginReq)
	if err != nil {
		t.Fatalf("bad origin POST: %v", err)
	}
	badOriginResp.Body.Close()
	if badOriginResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for bad Origin, got %d", badOriginResp.StatusCode)
	}

	// 4b. POST with cross-site Sec-Fetch-Site must return 403.
	badSFSReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/preferences", bytes.NewBufferString(`{"displayMode":2}`))
	badSFSReq.Header.Set("Origin", baseURL)
	badSFSReq.Header.Set("Sec-Fetch-Site", "cross-site")
	badSFSReq.Header.Set("Content-Type", "application/json")
	badSFSResp, err := client.Do(badSFSReq)
	if err != nil {
		t.Fatalf("bad Sec-Fetch-Site POST: %v", err)
	}
	badSFSResp.Body.Close()
	if badSFSResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-site Sec-Fetch-Site, got %d", badSFSResp.StatusCode)
	}

	// 4c. POST without application/json Content-Type must return 415.
	badCTReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/preferences", bytes.NewBufferString(`{"displayMode":2}`))
	badCTReq.Header.Set("Origin", baseURL)
	badCTReq.Header.Set("Content-Type", "text/plain")
	badCTResp, err := client.Do(badCTReq)
	if err != nil {
		t.Fatalf("bad Content-Type POST: %v", err)
	}
	badCTResp.Body.Close()
	if badCTResp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for non-JSON Content-Type, got %d", badCTResp.StatusCode)
	}

	// 5. Valid POST updates preferences.
	prefReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/preferences", bytes.NewBufferString(`{"displayMode":2}`))
	prefReq.Header.Set("Origin", baseURL)
	prefReq.Header.Set("Sec-Fetch-Site", "same-origin")
	prefReq.Header.Set("Content-Type", "application/json")
	prefResp, err := client.Do(prefReq)
	if err != nil {
		t.Fatalf("valid preferences POST: %v", err)
	}
	prefResp.Body.Close()
	if prefResp.StatusCode != http.StatusOK || mode != protocol.DisplayModeTrack {
		t.Fatalf("expected displayMode=Track after POST, status=%d mode=%v", prefResp.StatusCode, mode)
	}

	// 5b. Clear RelayAccessKey flag passes through /api/advanced.
	advReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/advanced", bytes.NewBufferString(`{"relayUrl":"https://relay.example.com","clearRelayAccessKey":true}`))
	advReq.Header.Set("Origin", baseURL)
	advReq.Header.Set("Content-Type", "application/json")
	advResp, err := client.Do(advReq)
	if err != nil {
		t.Fatalf("POST /api/advanced: %v", err)
	}
	advResp.Body.Close()
	if advResp.StatusCode != http.StatusOK || !clearedKey.Load() {
		t.Fatalf("expected clearRelayAccessKey to clear key, status=%d cleared=%v", advResp.StatusCode, clearedKey.Load())
	}

	// 6. Start QR pairing returns crisp SVG + base64 data URI, then NotifyPhoneVerified flips pairingConfirmed.
	pairReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/pair/start", bytes.NewBufferString(`{}`))
	pairReq.Header.Set("Origin", baseURL)
	pairReq.Header.Set("Content-Type", "application/json")
	pairResp, err := client.Do(pairReq)
	if err != nil {
		t.Fatalf("POST /api/pair/start: %v", err)
	}
	var session PairingSession
	if err := json.NewDecoder(pairResp.Body).Decode(&session); err != nil {
		t.Fatalf("decode pairing session: %v", err)
	}
	pairResp.Body.Close()
	if !strings.HasPrefix(session.QRSvg, "<svg ") ||
		!strings.HasPrefix(session.QRDataURI, "data:image/svg+xml;base64,") ||
		!strings.HasPrefix(session.PairingURI, "nekobeacon://pair?v=2") {
		t.Fatalf("unexpected pairing session: uri=%q dataUriPrefix=%q", session.PairingURI, session.QRDataURI[:min(30, len(session.QRDataURI))])
	}

	paired = true
	srv.NotifyPhoneVerified()
	stResp, err := client.Get(baseURL + "/api/status")
	if err != nil {
		t.Fatalf("GET /api/status after verify: %v", err)
	}
	var snap StatusSnapshot
	_ = json.NewDecoder(stResp.Body).Decode(&snap)
	stResp.Body.Close()
	if !snap.PairingConfirmed || !snap.PhonePaired {
		t.Fatalf("expected PairingConfirmed=true and PhonePaired=true, got %+v", snap)
	}
}

func TestBootstrapNonceExpiry(t *testing.T) {
	now := time.Unix(1795700000, 0)
	srv := NewServer(Hooks{})
	srv.bootstrapTTL = 60 * time.Second
	srv.now = func() time.Time { return now }
	defer srv.Stop()

	launchURL, err := srv.EnsureRunning()
	if err != nil {
		t.Fatalf("EnsureRunning: %v", err)
	}

	// Advance past 60s TTL -> nonce must be rejected.
	now = now.Add(61 * time.Second)
	resp, err := http.Get(launchURL)
	if err != nil {
		t.Fatalf("GET expired launchURL: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for expired bootstrap nonce, got %d", resp.StatusCode)
	}
}

func TestIdleAutoShutdownIgnoresStatusPollAndDismissesPendingPairing(t *testing.T) {
	var dismissed atomic.Bool
	srv := NewServer(Hooks{
		GetStatus: func() StatusSnapshot {
			return StatusSnapshot{HasEffectiveRelayURL: true}
		},
		StartPairing: func() (string, error) {
			return "nekobeacon://pair?v=2&r=https%3A%2F%2Frelay.example&id=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA&p=BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB&sh=CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC&k=AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8", nil
		},
		DismissPairing: func() {
			dismissed.Store(true)
		},
	})
	srv.idleTimeout = 180 * time.Millisecond
	defer srv.Stop()

	launchURL, err := srv.EnsureRunning()
	if err != nil {
		t.Fatalf("EnsureRunning: %v", err)
	}
	parsedLaunch, _ := url.Parse(launchURL)
	baseURL := "http://" + parsedLaunch.Host

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	resp, err := client.Get(launchURL)
	if err != nil {
		t.Fatalf("GET launchURL: %v", err)
	}
	resp.Body.Close()

	// Start pending pairing (resets idle timer to 180ms from now).
	pairReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/pair/start", bytes.NewBufferString(`{}`))
	pairReq.Header.Set("Origin", baseURL)
	pairReq.Header.Set("Content-Type", "application/json")
	pairResp, err := client.Do(pairReq)
	if err != nil {
		t.Fatalf("POST /api/pair/start: %v", err)
	}
	pairResp.Body.Close()

	// Poll /api/status every 40ms for 350ms; passive polls must NOT keep the server alive forever.
	deadline := time.Now().Add(600 * time.Millisecond)
	stopped := false
	for time.Now().Before(deadline) {
		r, err := client.Get(baseURL + "/api/status")
		if err != nil {
			stopped = true
			break
		}
		r.Body.Close()
		time.Sleep(40 * time.Millisecond)
	}
	if !stopped {
		t.Fatalf("expected WebUI server to auto-shutdown despite passive /api/status polling")
	}
	if !dismissed.Load() {
		t.Fatalf("expected idle auto-shutdown to invoke DismissPairing for pending pairing")
	}
}

func TestAdvancedSaveClearsPendingPairing(t *testing.T) {
	srv := NewServer(Hooks{
		GetStatus: func() StatusSnapshot {
			return StatusSnapshot{HasEffectiveRelayURL: true}
		},
		StartPairing: func() (string, error) {
			return "nekobeacon://pair?v=2&r=https%3A%2F%2Frelay.example&id=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA&p=BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB&sh=CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC&k=AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8", nil
		},
		UpdateAdvanced: func(relayURL, relayAccessKey string, clearRelayAccessKey bool, discordAppID string) error {
			return nil
		},
	})
	defer srv.Stop()

	launchURL, err := srv.EnsureRunning()
	if err != nil {
		t.Fatalf("EnsureRunning: %v", err)
	}
	parsed, _ := url.Parse(launchURL)
	baseURL := parsed.Scheme + "://" + parsed.Host

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	resp, err := client.Get(launchURL)
	if err != nil {
		t.Fatalf("GET /auth: %v", err)
	}
	resp.Body.Close()

	pairReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/pair/start", bytes.NewReader([]byte(`{}`)))
	pairReq.Header.Set("Origin", baseURL)
	pairReq.Header.Set("Sec-Fetch-Site", "same-origin")
	pairReq.Header.Set("Content-Type", "application/json")
	pairResp, err := client.Do(pairReq)
	if err != nil {
		t.Fatalf("POST /api/pair/start: %v", err)
	}
	pairResp.Body.Close()

	advReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/advanced", bytes.NewReader([]byte(`{"relayUrl":"https://relay.example.com"}`)))
	advReq.Header.Set("Origin", baseURL)
	advReq.Header.Set("Sec-Fetch-Site", "same-origin")
	advReq.Header.Set("Content-Type", "application/json")
	advResp, err := client.Do(advReq)
	if err != nil {
		t.Fatalf("POST /api/advanced: %v", err)
	}
	defer advResp.Body.Close()
	if advResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /api/advanced, got %d", advResp.StatusCode)
	}
	var snap StatusSnapshot
	if err := json.NewDecoder(advResp.Body).Decode(&snap); err != nil {
		t.Fatalf("decode /api/advanced snapshot: %v", err)
	}
	if snap.PairingPending || snap.PairingConfirmed {
		t.Fatalf("expected /api/advanced to clear pending pairing state, got pending=%v confirmed=%v", snap.PairingPending, snap.PairingConfirmed)
	}
}
