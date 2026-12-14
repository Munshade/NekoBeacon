package relay

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"

	"nekobeacon/daemon/internal/crypto"
	"nekobeacon/daemon/internal/protocol"
)

const (
	DefaultPingInterval = 20 * time.Second
	DefaultReadTimeout  = 30 * time.Second
	DefaultReplayPast   = 150 * time.Second
	DefaultReplayFuture = 30 * time.Second
	MinBackoff          = 1 * time.Second
	MaxBackoff          = 30 * time.Second
	HealthyThreshold    = 15 * time.Second
	MaxWSSMessageBytes  = 8192
)

type RoomConfig struct {
	BaseURL         string
	RoomID          string
	PubHash         string
	SubscriberToken string
	E2EEKey         []byte
	RelayAccessKey  string
}

type Client struct {
	wsURL           string
	roomID          string
	pubHash         string
	subscriberToken string
	relayAccessKey  string
	e2eeKey         []byte
	replay          *crypto.ReplayGuard
	onTrack         func(protocol.TrackState)
	onClear         func()
	onStatus        func(connected bool, err error)

	OnDrop       func(reason string)
	PingInterval time.Duration
	ReadTimeout  time.Duration
}

// AuthError indicates the relay rejected the WebSocket handshake with HTTP 401 or 403.
type AuthError struct {
	StatusCode int
}

func (e *AuthError) Error() string {
	switch e.StatusCode {
	case http.StatusUnauthorized:
		return "relay authentication rejected (HTTP 401): check Relay Access Key or re-pair"
	case http.StatusForbidden:
		return "relay access forbidden (HTTP 403): check Relay Access Key or re-pair"
	default:
		return fmt.Sprintf("relay authentication error (HTTP %d)", e.StatusCode)
	}
}

func BuildSubscribeURL(baseURL string, roomID string, allowInsecureLocal bool) (string, error) {
	if !crypto.IsValidBase64URL43(roomID) {
		return "", errors.New("invalid roomId")
	}
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return "", fmt.Errorf("parse relay url: %w", err)
	}
	if u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("relay URL must have a valid host without userinfo, opaque data, query, or fragment")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		u.Scheme = "wss"
	case "wss":
	case "http":
		if !allowInsecureLocal || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
			return "", fmt.Errorf("insecure relay scheme %q is not permitted", u.Scheme)
		}
		u.Scheme = "ws"
	case "ws":
		if !allowInsecureLocal || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
			return "", fmt.Errorf("insecure relay scheme %q is not permitted", u.Scheme)
		}
	default:
		return "", fmt.Errorf("unsupported relay URL scheme: %q", u.Scheme)
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/v2/rooms/" + roomID + "/subscribe"
	return u.String(), nil
}

func NewClient(
	cfg RoomConfig,
	onTrack func(protocol.TrackState),
	onClear func(),
	onStatus func(connected bool, err error),
) (*Client, error) {
	return newClient(cfg, false, onTrack, onClear, onStatus)
}

func newClient(
	cfg RoomConfig,
	allowInsecureLocal bool,
	onTrack func(protocol.TrackState),
	onClear func(),
	onStatus func(connected bool, err error),
) (*Client, error) {
	if !crypto.IsValidBase64URL43(cfg.PubHash) {
		return nil, errors.New("invalid pubHash")
	}
	if !crypto.IsValidBase64URL43(cfg.SubscriberToken) {
		return nil, errors.New("invalid subscriberToken")
	}
	if len(cfg.E2EEKey) != crypto.KeySize {
		return nil, errors.New("invalid E2EE key size")
	}
	wsURL, err := BuildSubscribeURL(cfg.BaseURL, cfg.RoomID, allowInsecureLocal)
	if err != nil {
		return nil, err
	}
	return &Client{
		wsURL:           wsURL,
		roomID:          cfg.RoomID,
		pubHash:         cfg.PubHash,
		subscriberToken: cfg.SubscriberToken,
		relayAccessKey:  strings.TrimSpace(cfg.RelayAccessKey),
		e2eeKey:         append([]byte(nil), cfg.E2EEKey...),
		replay:          crypto.NewReplayGuard(DefaultReplayPast, DefaultReplayFuture),
		onTrack:         onTrack,
		onClear:         onClear,
		onStatus:        onStatus,
		PingInterval:    DefaultPingInterval,
		ReadTimeout:     DefaultReadTimeout,
	}, nil
}

func (c *Client) Run(ctx context.Context) {
	defer clear(c.e2eeKey)
	backoff := MinBackoff

	for {
		if ctx.Err() != nil {
			return
		}

		connectedAt := time.Now()
		err := c.connectAndServe(ctx)
		if ctx.Err() != nil {
			return
		}

		if c.onStatus != nil {
			c.onStatus(false, err)
		}

		if time.Since(connectedAt) >= HealthyThreshold {
			backoff = MinBackoff
		}

		wait := jitteredBackoff(backoff)
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}

		backoff *= 2
		if backoff > MaxBackoff {
			backoff = MaxBackoff
		}
	}
}

func (c *Client) connectAndServe(ctx context.Context) error {
	dialCtx, cancelDial := context.WithTimeout(ctx, 10*time.Second)
	defer cancelDial()

	hdr := http.Header{
		"Authorization": {"Bearer " + c.subscriberToken},
		"X-Room-Peer":   {c.pubHash},
	}
	if c.relayAccessKey != "" {
		hdr.Set("X-Relay-Key", c.relayAccessKey)
	}

	noRedirectHTTP := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	conn, resp, err := websocket.Dial(dialCtx, c.wsURL, &websocket.DialOptions{
		HTTPClient: noRedirectHTTP,
		HTTPHeader: hdr,
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			return &AuthError{StatusCode: resp.StatusCode}
		}
		if resp != nil && resp.StatusCode >= 300 && resp.StatusCode < 400 {
			return fmt.Errorf("relay redirect rejected (HTTP %d)", resp.StatusCode)
		}
		return err
	}
	defer conn.CloseNow()
	conn.SetReadLimit(MaxWSSMessageBytes)

	if ctx.Err() == nil && c.onStatus != nil {
		c.onStatus(true, nil)
	}

	connCtx, cancelConn := context.WithCancel(ctx)
	defer cancelConn()

	errCh := make(chan error, 1)

	go func() {
		ticker := time.NewTicker(c.PingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-connCtx.Done():
				return
			case <-ticker.C:
				writeCtx, cancelWrite := context.WithTimeout(connCtx, 5*time.Second)
				err := conn.Write(writeCtx, websocket.MessageText, []byte("ping"))
				cancelWrite()
				if err != nil {
					select {
					case errCh <- err:
					default:
					}
					cancelConn()
					return
				}
			}
		}
	}()

	for {
		readCtx, cancelRead := context.WithTimeout(connCtx, c.ReadTimeout)
		msgType, data, err := conn.Read(readCtx)
		cancelRead()
		if err != nil {
			select {
			case pingErr := <-errCh:
				return pingErr
			default:
				return err
			}
		}
		if msgType != websocket.MessageText {
			continue
		}
		if string(data) == "pong" {
			continue
		}
		c.handleMessage(ctx, data)
	}
}

func (c *Client) reportDrop(ctx context.Context, reason string) {
	if ctx.Err() == nil && c.OnDrop != nil {
		c.OnDrop(reason)
	}
}

func (c *Client) handleMessage(ctx context.Context, data []byte) {
	if ctx.Err() != nil {
		return
	}
	var clearMsg protocol.ClearMessage
	if err := json.Unmarshal(data, &clearMsg); err == nil && clearMsg.V == protocol.ProtocolVersion && clearMsg.Clear {
		if ctx.Err() == nil && c.onClear != nil {
			c.onClear()
		}
		return
	}

	var env protocol.WireEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		c.reportDrop(ctx, "invalid envelope json")
		return
	}

	plaintext, err := crypto.DecryptEnvelopeForRoom(c.e2eeKey, c.roomID, env)
	if err != nil {
		c.reportDrop(ctx, err.Error())
		return
	}

	var state protocol.TrackState
	if err := json.Unmarshal(plaintext, &state); err != nil {
		c.reportDrop(ctx, "invalid track json")
		return
	}
	if err := c.replay.Check(state.BootID, state.Seq, state.SentAtMs, time.Now()); err != nil {
		c.reportDrop(ctx, err.Error())
		return
	}

	clean := protocol.SanitizeTrackState(state)
	clean.Source = protocol.SourceAndroid
	if ctx.Err() == nil && c.onTrack != nil {
		c.onTrack(clean)
	}
}

func jitteredBackoff(base time.Duration) time.Duration {
	var b [2]byte
	if _, err := rand.Read(b[:]); err != nil {
		return base
	}
	frac := float64(binary.LittleEndian.Uint16(b[:])) / 65535.0
	factor := 0.8 + 0.4*frac
	return time.Duration(float64(base) * factor)
}
