package webui

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"nekobeacon/daemon/internal/protocol"
)

//go:embed assets/index.html
var indexHTML []byte

//go:embed assets/app.js
var appJS []byte

//go:embed assets/app.css
var appCSS []byte

const (
	sessionCookieName   = "nb_session"
	defaultIdleTimeout  = 15 * time.Minute
	defaultBootstrapTTL = 60 * time.Second
	maxPendingNonces    = 16
	maxAPIBodyBytes     = 4096
)

type StatusSnapshot struct {
	ActiveTrack              string               `json:"activeTrack"`
	Paused                   bool                 `json:"paused"`
	DiscordConnected         bool                 `json:"discordConnected"`
	PhonePaired              bool                 `json:"phonePaired"`
	RelayConnected           bool                 `json:"relayConnected"`
	RelayError               string               `json:"relayError,omitempty"`
	DisplayMode              protocol.DisplayMode `json:"displayMode"`
	ExternalArtwork          bool                 `json:"externalArtwork"`
	Autostart                bool                 `json:"autostart"`
	HasEffectiveDiscordAppID bool                 `json:"hasEffectiveDiscordAppId"`
	HasEffectiveRelayURL     bool                 `json:"hasEffectiveRelayUrl"`
	HasRelayAccessKey        bool                 `json:"hasRelayAccessKey"`
	CustomRelayURL           string               `json:"customRelayUrl"`
	CustomDiscordAppID       string               `json:"customDiscordAppId"`
	PairingPending           bool                 `json:"pairingPending"`
	PairingConfirmed         bool                 `json:"pairingConfirmed"`
}

type PairingSession struct {
	PairingURI string `json:"pairingUri"`
	QRSvg      string `json:"qrSvg"`
	QRDataURI  string `json:"qrDataUri"`
}

type Hooks struct {
	GetStatus      func() StatusSnapshot
	TogglePause    func()
	SetDisplayMode func(protocol.DisplayMode) error
	SetExternalArt func(bool) error
	SetAutostart   func(bool) error
	StartPairing   func() (string, error) // returns pairing URI
	DismissPairing func()
	UnpairPhone    func() error
	UpdateAdvanced func(relayURL, relayAccessKey string, clearRelayAccessKey bool, discordAppID string) error
}

type Server struct {
	hooks        Hooks
	idleTimeout  time.Duration
	bootstrapTTL time.Duration
	now          func() time.Time

	mu               sync.Mutex
	srv              *http.Server
	addr             string
	sessionToken     string
	nonces           map[string]time.Time
	idleGen          uint64
	idleTimer        *time.Timer
	pairingGen       uint64
	pairingPending   bool
	pairingConfirmed bool
}

func NewServer(hooks Hooks) *Server {
	return &Server{
		hooks:        hooks,
		idleTimeout:  defaultIdleTimeout,
		bootstrapTTL: defaultBootstrapTTL,
		now:          time.Now,
	}
}

func generateToken() (string, error) {
	b := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (s *Server) addBootstrapNonceLocked(nonce string) {
	now := s.now()
	if s.nonces == nil {
		s.nonces = make(map[string]time.Time)
	}
	// Prune expired nonces first.
	for k, exp := range s.nonces {
		if !exp.After(now) {
			delete(s.nonces, k)
		}
	}
	// Bound pending nonces by evicting the earliest-expiring entry if full.
	for len(s.nonces) >= maxPendingNonces {
		var oldestKey string
		var oldestExp time.Time
		first := true
		for k, exp := range s.nonces {
			if first || exp.Before(oldestExp) {
				oldestKey = k
				oldestExp = exp
				first = false
			}
		}
		delete(s.nonces, oldestKey)
	}
	ttl := s.bootstrapTTL
	if ttl <= 0 {
		ttl = defaultBootstrapTTL
	}
	s.nonces[nonce] = now.Add(ttl)
}

func (s *Server) consumeBootstrapNonce(provided string) bool {
	if provided == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	matchedKey := ""
	for k, exp := range s.nonces {
		if !exp.After(now) {
			delete(s.nonces, k)
			continue
		}
		if constantTimeEqual(provided, k) {
			matchedKey = k
		}
	}
	if matchedKey == "" {
		return false
	}
	delete(s.nonces, matchedKey)
	if s.srv != nil {
		s.resetIdleLocked()
	}
	return true
}

// EnsureRunning starts the ephemeral localhost HTTP server if not already active
// and returns a single-use, short-lived bootstrap launch URL to open in the user's browser.
func (s *Server) EnsureRunning() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	nonce, err := generateToken()
	if err != nil {
		return "", fmt.Errorf("generate bootstrap nonce: %w", err)
	}

	if s.srv != nil && s.addr != "" && s.sessionToken != "" {
		s.addBootstrapNonceLocked(nonce)
		s.resetIdleLocked()
		return fmt.Sprintf("http://%s/auth?t=%s", s.addr, nonce), nil
	}

	sessionTok, err := generateToken()
	if err != nil {
		return "", fmt.Errorf("generate webui session token: %w", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("listen loopback: %w", err)
	}

	addr := ln.Addr().String()
	httpSrv := &http.Server{
		Handler:           s.routes(addr, sessionTok),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
	}

	s.srv = httpSrv
	s.addr = addr
	s.sessionToken = sessionTok
	s.nonces = make(map[string]time.Time)
	s.addBootstrapNonceLocked(nonce)
	s.resetIdleLocked()

	go func() {
		_ = httpSrv.Serve(ln)
	}()

	return fmt.Sprintf("http://%s/auth?t=%s", addr, nonce), nil
}

func (s *Server) NotifyPhoneVerified() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pairingPending {
		s.pairingPending = false
		s.pairingConfirmed = true
	}
}

func (s *Server) Stop() {
	s.shutdown(false, 0)
}

func (s *Server) stopIfCurrent(gen uint64) {
	s.shutdown(true, gen)
}

func (s *Server) shutdown(matchGen bool, gen uint64) {
	s.mu.Lock()
	if s.srv == nil || (matchGen && s.idleGen != gen) {
		s.mu.Unlock()
		return
	}
	s.idleGen++
	httpSrv := s.srv
	timer := s.idleTimer
	hadPending := s.pairingPending
	s.srv = nil
	s.addr = ""
	s.sessionToken = ""
	s.nonces = nil
	s.idleTimer = nil
	s.pairingGen++
	s.pairingPending = false
	s.pairingConfirmed = false
	s.mu.Unlock()

	if timer != nil {
		timer.Stop()
	}
	if hadPending && s.hooks.DismissPairing != nil {
		s.hooks.DismissPairing()
	}
	if httpSrv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(ctx)
	}
}

func (s *Server) resetIdleLocked() {
	if s.idleTimeout <= 0 {
		return
	}
	s.idleGen++
	gen := s.idleGen
	if s.idleTimer != nil {
		s.idleTimer.Stop()
	}
	s.idleTimer = time.AfterFunc(s.idleTimeout, func() {
		s.stopIfCurrent(gen)
	})
}

func (s *Server) touchActivity() {
	s.mu.Lock()
	if s.srv != nil {
		s.resetIdleLocked()
	}
	s.mu.Unlock()
}

func (s *Server) routes(expectedHost, expectedSessionToken string) http.Handler {
	expectedOrigin := "http://" + expectedHost
	mux := http.NewServeMux()

	mux.HandleFunc("/auth", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		provided := r.URL.Query().Get("t")
		if !s.consumeBootstrapNonce(provided) {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name:     sessionCookieName,
			Value:    expectedSessionToken,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteStrictMode,
		})
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})

	requireAuth := func(touch bool, next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			c, err := r.Cookie(sessionCookieName)
			if err != nil || !constantTimeEqual(c.Value, expectedSessionToken) {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			if r.Method == http.MethodPost {
				origin := strings.TrimSpace(r.Header.Get("Origin"))
				if origin != expectedOrigin {
					http.Error(w, "Invalid Origin", http.StatusForbidden)
					return
				}
				if sfs := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")); sfs != "" && sfs != "same-origin" {
					http.Error(w, "Forbidden Cross-Site Request", http.StatusForbidden)
					return
				}
				mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(r.Header.Get("Content-Type")))
				if err != nil || mediaType != "application/json" {
					http.Error(w, "Unsupported Media Type", http.StatusUnsupportedMediaType)
					return
				}
			}
			if touch {
				s.touchActivity()
			}
			next(w, r)
		}
	}

	mux.HandleFunc("/", requireAuth(true, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexHTML)
	}))

	mux.HandleFunc("/app.js", requireAuth(true, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		_, _ = w.Write(appJS)
	}))

	mux.HandleFunc("/app.css", requireAuth(true, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = w.Write(appCSS)
	}))

	// Passive status polling does not reset the 15-minute idle auto-shutdown timer.
	mux.HandleFunc("/api/status", requireAuth(false, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, s.snapshotStatus())
	}))

	mux.HandleFunc("/api/toggle-pause", requireAuth(true, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		if s.hooks.TogglePause != nil {
			s.hooks.TogglePause()
		}
		writeJSON(w, s.snapshotStatus())
	}))

	mux.HandleFunc("/api/preferences", requireAuth(true, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			DisplayMode     *int  `json:"displayMode"`
			ExternalArtwork *bool `json:"externalArtwork"`
			Autostart       *bool `json:"autostart"`
		}
		if err := decodeJSONBody(r, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.DisplayMode != nil && s.hooks.SetDisplayMode != nil {
			mode := protocol.DisplayMode(*req.DisplayMode)
			if !mode.Valid() {
				http.Error(w, "invalid displayMode", http.StatusBadRequest)
				return
			}
			if err := s.hooks.SetDisplayMode(mode); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		if req.ExternalArtwork != nil && s.hooks.SetExternalArt != nil {
			if err := s.hooks.SetExternalArt(*req.ExternalArtwork); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		if req.Autostart != nil && s.hooks.SetAutostart != nil {
			if err := s.hooks.SetAutostart(*req.Autostart); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		writeJSON(w, s.snapshotStatus())
	}))

	mux.HandleFunc("/api/pair/start", requireAuth(true, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		if s.hooks.StartPairing == nil {
			http.Error(w, "pairing unavailable", http.StatusServiceUnavailable)
			return
		}
		s.mu.Lock()
		s.pairingGen++
		gen := s.pairingGen
		s.mu.Unlock()

		uri, err := s.hooks.StartPairing()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		svg, err := RenderQRSVG(uri)
		if err != nil {
			if s.hooks.DismissPairing != nil {
				s.hooks.DismissPairing()
			}
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		dataURI := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg))

		s.mu.Lock()
		if s.pairingGen == gen {
			s.pairingPending = true
			s.pairingConfirmed = false
		}
		s.mu.Unlock()

		writeJSON(w, PairingSession{
			PairingURI: uri,
			QRSvg:      svg,
			QRDataURI:  dataURI,
		})
	}))

	mux.HandleFunc("/api/pair/dismiss", requireAuth(true, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		s.mu.Lock()
		s.pairingGen++
		s.pairingPending = false
		s.pairingConfirmed = false
		s.mu.Unlock()
		if s.hooks.DismissPairing != nil {
			s.hooks.DismissPairing()
		}
		writeJSON(w, map[string]bool{"ok": true})
	}))

	mux.HandleFunc("/api/pair/unpair", requireAuth(true, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		s.mu.Lock()
		s.pairingGen++
		s.pairingPending = false
		s.pairingConfirmed = false
		s.mu.Unlock()
		if s.hooks.UnpairPhone != nil {
			if err := s.hooks.UnpairPhone(); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		writeJSON(w, s.snapshotStatus())
	}))

	mux.HandleFunc("/api/advanced", requireAuth(true, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			RelayURL            string `json:"relayUrl"`
			RelayAccessKey      string `json:"relayAccessKey"`
			ClearRelayAccessKey bool   `json:"clearRelayAccessKey"`
			DiscordAppID        string `json:"discordAppId"`
		}
		if err := decodeJSONBody(r, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if s.hooks.UpdateAdvanced != nil {
			if err := s.hooks.UpdateAdvanced(req.RelayURL, req.RelayAccessKey, req.ClearRelayAccessKey, req.DiscordAppID); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		s.mu.Lock()
		s.pairingGen++
		s.pairingPending = false
		s.pairingConfirmed = false
		s.mu.Unlock()
		writeJSON(w, s.snapshotStatus())
	}))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Enforce exact loopback Host header to defeat DNS rebinding.
		if r.Host != expectedHost {
			http.Error(w, "Forbidden Host", http.StatusForbidden)
			return
		}

		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) snapshotStatus() StatusSnapshot {
	var snap StatusSnapshot
	if s.hooks.GetStatus != nil {
		snap = s.hooks.GetStatus()
	}
	s.mu.Lock()
	snap.PairingPending = s.pairingPending
	snap.PairingConfirmed = s.pairingConfirmed
	if s.pairingConfirmed {
		s.pairingConfirmed = false
	}
	s.mu.Unlock()
	return snap
}

func constantTimeEqual(a, b string) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func decodeJSONBody(r *http.Request, out any) error {
	defer r.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxAPIBodyBytes+1))
	if err != nil {
		return errors.New("read body failed")
	}
	if len(raw) > maxAPIBodyBytes {
		return errors.New("payload too large")
	}
	if len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return errors.New("invalid JSON")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}
