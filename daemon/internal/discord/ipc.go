package discord

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Microsoft/go-winio"

	"nekobeacon/daemon/internal/protocol"
)

const (
	OpcodeHandshake uint32 = 0
	OpcodeFrame     uint32 = 1
	OpcodeClose     uint32 = 2
	OpcodePing      uint32 = 3
	OpcodePong      uint32 = 4

	maxFrameBytes = 1 << 20
)

type Timestamps struct {
	Start int64 `json:"start,omitempty"`
	End   int64 `json:"end,omitempty"`
}

type Assets struct {
	LargeImage string `json:"large_image,omitempty"`
	LargeText  string `json:"large_text,omitempty"`
	LargeURL   string `json:"large_url,omitempty"`
}

type Button struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

type Activity struct {
	Type              int         `json:"type"`
	StatusDisplayType int         `json:"status_display_type"`
	Details           string      `json:"details,omitempty"`
	DetailsURL        string      `json:"details_url,omitempty"`
	State             string      `json:"state,omitempty"`
	StateURL          string      `json:"state_url,omitempty"`
	Timestamps        *Timestamps `json:"timestamps,omitempty"`
	Assets            *Assets     `json:"assets,omitempty"`
	Buttons           []Button    `json:"buttons,omitempty"`
}

type SetActivityArgs struct {
	PID      int       `json:"pid"`
	Activity *Activity `json:"activity"`
}

type Command struct {
	Cmd   string `json:"cmd"`
	Args  any    `json:"args"`
	Nonce string `json:"nonce"`
}

func EncodeFrame(opcode uint32, payload []byte) []byte {
	frame := make([]byte, 8+len(payload))
	binary.LittleEndian.PutUint32(frame[0:4], opcode)
	binary.LittleEndian.PutUint32(frame[4:8], uint32(len(payload)))
	copy(frame[8:], payload)
	return frame
}

func ReadFrame(r io.Reader) (uint32, []byte, error) {
	var header [8]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	opcode := binary.LittleEndian.Uint32(header[0:4])
	length := binary.LittleEndian.Uint32(header[4:8])
	if length > maxFrameBytes {
		return 0, nil, fmt.Errorf("discord IPC frame too large: %d", length)
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	return opcode, payload, nil
}

const (
	ytmWatchBase  = "https://music.youtube.com/watch?v="
	ytmSearchBase = "https://music.youtube.com/search?q="
	maxFieldURLLen = 256
)

func buildSearchURL(query string) string {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return ""
	}
	runes := []rune(trimmed)
	for len(runes) > 0 {
		candidate := ytmSearchBase + url.QueryEscape(string(runes))
		if len(candidate) <= maxFieldURLLen {
			return candidate
		}
		runes = runes[:len(runes)-1]
	}
	return ""
}

func BuildTrackLink(clean protocol.TrackState) (trackURL string, buttonLabel string) {
	if protocol.IsValidVideoID(clean.VideoID) {
		return ytmWatchBase + clean.VideoID, "Listen on YouTube Music"
	}
	query := clean.Title
	if clean.Artist != "" {
		query = clean.Artist + " " + clean.Title
	}
	if searchURL := buildSearchURL(query); searchURL != "" {
		return searchURL, "Find on YouTube Music"
	}
	return "", ""
}

func BuildActivity(state protocol.TrackState, artworkURL string, displayMode protocol.DisplayMode, now time.Time) *Activity {
	clean := protocol.SanitizeTrackState(state)
	if clean.Title == "" {
		return nil
	}

	artist := clean.Artist
	if artist == "" {
		artist = "Unknown Artist"
	}
	album := clean.Album
	if album == "" {
		album = "NekoBeacon"
	}

	largeImage := "nekobeacon_default"
	if protocol.IsAllowedArtworkURL(artworkURL) && len(artworkURL) <= protocol.MaxURLLength {
		largeImage = artworkURL
	} else if protocol.IsAllowedArtworkURL(clean.ArtworkURL) && len(clean.ArtworkURL) <= protocol.MaxURLLength {
		largeImage = clean.ArtworkURL
	}

	if !displayMode.Valid() {
		displayMode = protocol.DisplayModeArtist
	}

	trackURL, btnLabel := BuildTrackLink(clean)
	artistURL := ""
	if clean.Artist != "" {
		artistURL = buildSearchURL(clean.Artist)
	}

	act := &Activity{
		Type:              2, // Listening
		StatusDisplayType: int(displayMode),
		Details:           protocol.PadDiscordMinLength(clean.Title),
		DetailsURL:        trackURL,
		State:             protocol.PadDiscordMinLength(artist),
		StateURL:          artistURL,
		Assets: &Assets{
			LargeImage: largeImage,
			LargeText:  protocol.PadDiscordMinLength(album),
			LargeURL:   trackURL,
		},
	}

	if clean.Status == protocol.StatusPlaying && clean.DurationMs > 0 {
		posMs := clean.PositionMs
		if clean.SentAtMs > 0 {
			drift := now.UnixMilli() - clean.SentAtMs
			if drift > 0 && drift < 15*60*1000 {
				posMs += drift
			}
		}
		if posMs > clean.DurationMs {
			posMs = clean.DurationMs
		}
		if posMs < 0 {
			posMs = 0
		}
		startSec := (now.UnixMilli() - posMs) / 1000
		endSec := startSec + clean.DurationMs/1000
		if endSec <= startSec {
			endSec = startSec + 1
		}
		act.Timestamps = &Timestamps{
			Start: startSec,
			End:   endSec,
		}
	}

	if trackURL != "" && btnLabel != "" {
		act.Buttons = []Button{
			{
				Label: btnLabel,
				URL:   trackURL,
			},
		}
	}

	return act
}

func randomNonce() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

type Client struct {
	mu       sync.Mutex
	appID    string
	pid      int
	conn     net.Conn
	dialPipe func(path string, timeout time.Duration) (net.Conn, error)
}

func NewClient(appID string) *Client {
	return &Client{
		appID: appID,
		pid:   os.Getpid(),
		dialPipe: func(path string, timeout time.Duration) (net.Conn, error) {
			return winio.DialPipe(path, &timeout)
		},
	}
}

func (c *Client) SetActivity(state protocol.TrackState, artworkURL string, displayMode protocol.DisplayMode, now time.Time) error {
	act := BuildActivity(state, artworkURL, displayMode, now)
	if act == nil {
		return c.ClearActivity()
	}
	return c.sendCommand(Command{
		Cmd: "SET_ACTIVITY",
		Args: SetActivityArgs{
			PID:      c.pid,
			Activity: act,
		},
		Nonce: randomNonce(),
	})
}

func (c *Client) ClearActivity() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		return nil
	}
	err := c.sendCommandLocked(Command{
		Cmd: "SET_ACTIVITY",
		Args: SetActivityArgs{
			PID:      c.pid,
			Activity: nil,
		},
		Nonce: randomNonce(),
	})
	if err != nil {
		c.closeLocked()
	}
	return err
}

func (c *Client) SetAppID(appID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.appID == appID {
		return
	}
	c.closeLocked()
	c.appID = appID
}

func (c *Client) IsConnected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn != nil
}

func (c *Client) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closeLocked()
}

func (c *Client) closeLocked() {
	if c.conn != nil {
		_ = c.conn.Close()
		c.conn = nil
	}
}

func (c *Client) ensureConnectedLocked() error {
	if c.conn != nil {
		return nil
	}
	if c.appID == "" {
		return errors.New("missing Discord App ID")
	}

	var lastErr error
	for i := 0; i < 10; i++ {
		path := fmt.Sprintf(`\\.\pipe\discord-ipc-%d`, i)
		conn, err := c.dialPipe(path, 500*time.Millisecond)
		if err != nil {
			lastErr = err
			continue
		}
		if err := c.handshake(conn); err != nil {
			_ = conn.Close()
			lastErr = err
			continue
		}
		c.conn = conn
		return nil
	}
	if lastErr == nil {
		lastErr = errors.New("discord IPC pipe unavailable")
	}
	return lastErr
}

type ipcResponse struct {
	Cmd   string `json:"cmd"`
	Evt   string `json:"evt"`
	Nonce string `json:"nonce"`
	Data  struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"data"`
}

func checkIPCResponse(op uint32, body []byte) error {
	if op == OpcodeClose {
		return errors.New("discord closed IPC connection")
	}
	var resp ipcResponse
	if err := json.Unmarshal(body, &resp); err == nil && resp.Evt == "ERROR" {
		return fmt.Errorf("discord RPC error %d: %s", resp.Data.Code, resp.Data.Message)
	}
	return nil
}

func readIPCReply(conn net.Conn, expectedNonce string) error {
	for i := 0; i < 16; i++ {
		op, body, err := ReadFrame(conn)
		if err != nil {
			return err
		}
		if op == OpcodePing {
			if _, err := conn.Write(EncodeFrame(OpcodePong, body)); err != nil {
				return err
			}
			continue
		}
		if op == OpcodePong {
			continue
		}
		if op == OpcodeClose {
			return errors.New("discord closed IPC connection")
		}
		var resp ipcResponse
		if err := json.Unmarshal(body, &resp); err != nil {
			return fmt.Errorf("invalid discord IPC json: %w", err)
		}
		if resp.Evt == "ERROR" {
			if expectedNonce == "" || resp.Nonce == "" || resp.Nonce == expectedNonce {
				return fmt.Errorf("discord RPC error %d: %s", resp.Data.Code, resp.Data.Message)
			}
			continue
		}
		if expectedNonce != "" {
			if resp.Cmd == "DISPATCH" && resp.Nonce == "" {
				continue
			}
			if resp.Nonce != "" && resp.Nonce != expectedNonce {
				continue
			}
		}
		return nil
	}
	return errors.New("discord IPC exceeded frame limit waiting for reply")
}

func (c *Client) handshake(conn net.Conn) error {
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	defer conn.SetDeadline(time.Time{})

	payload, err := json.Marshal(map[string]any{
		"v":         1,
		"client_id": c.appID,
	})
	if err != nil {
		return err
	}
	if _, err := conn.Write(EncodeFrame(OpcodeHandshake, payload)); err != nil {
		return err
	}
	return readIPCReply(conn, "")
}

func (c *Client) sendCommand(cmd Command) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.ensureConnectedLocked(); err != nil {
		return err
	}
	if err := c.sendCommandLocked(cmd); err != nil {
		c.closeLocked()
		return err
	}
	return nil
}

func (c *Client) sendCommandLocked(cmd Command) error {
	_ = c.conn.SetDeadline(time.Now().Add(2 * time.Second))
	defer c.conn.SetDeadline(time.Time{})

	payload, err := json.Marshal(cmd)
	if err != nil {
		return err
	}
	if _, err := c.conn.Write(EncodeFrame(OpcodeFrame, payload)); err != nil {
		return err
	}
	return readIPCReply(c.conn, cmd.Nonce)
}
