package discord

import (
	"encoding/json"
	"net"
	"testing"
	"time"

	"nekobeacon/daemon/internal/protocol"
)

func TestBuildActivity(t *testing.T) {
	now := time.Unix(1795700010, 0)
	state := protocol.TrackState{
		V:          1,
		Source:     protocol.SourceDesktop,
		Status:     protocol.StatusPlaying,
		SentAtMs:   now.Add(-5 * time.Second).UnixMilli(),
		Title:      "A",
		Artist:     "Artist Name",
		Album:      "Album Title",
		DurationMs: 200000,
		PositionMs: 10000,
		VideoID:    "dQw4w9WgXcQ",
		ArtworkURL: "https://lh3.googleusercontent.com/cover",
	}

	act := BuildActivity(state, "", protocol.DisplayModeArtist, now)
	if act == nil {
		t.Fatalf("expected non-nil activity")
	}
	if act.Type != 2 {
		t.Fatalf("expected Listening type=2, got %d", act.Type)
	}
	if act.StatusDisplayType != int(protocol.DisplayModeArtist) {
		t.Fatalf("expected status_display_type=1, got %d", act.StatusDisplayType)
	}
	if act.Details != "A " {
		t.Fatalf("expected padded 1-char title 'A ', got %q", act.Details)
	}
	if act.Assets == nil || act.Assets.LargeImage != "https://lh3.googleusercontent.com/cover" {
		t.Fatalf("unexpected artwork asset: %+v", act.Assets)
	}
	if len(act.Buttons) != 1 || act.Buttons[0].URL != "https://music.youtube.com/watch?v=dQw4w9WgXcQ" {
		t.Fatalf("unexpected buttons: %+v", act.Buttons)
	}
	if act.DetailsURL != "https://music.youtube.com/watch?v=dQw4w9WgXcQ" {
		t.Fatalf("expected direct details_url, got %q", act.DetailsURL)
	}
	if act.Assets.LargeURL != "https://music.youtube.com/watch?v=dQw4w9WgXcQ" {
		t.Fatalf("expected direct large_url, got %q", act.Assets.LargeURL)
	}
	if act.StateURL != "https://music.youtube.com/search?q=Artist+Name" {
		t.Fatalf("expected artist search state_url, got %q", act.StateURL)
	}

	// Missing videoId falls back cleanly to a YouTube Music search URL <= 256 chars.
	noID := state
	noID.VideoID = ""
	noID.Title = "Very Long Track Title With Unicode 音楽 テスト"
	fallbackAct := BuildActivity(noID, "", protocol.DisplayModeArtist, now)
	if fallbackAct == nil || fallbackAct.DetailsURL == "" || len(fallbackAct.DetailsURL) > maxFieldURLLen {
		t.Fatalf("unexpected fallback details_url: %+v", fallbackAct)
	}
	if len(fallbackAct.Buttons) != 1 || fallbackAct.Buttons[0].Label != "Find on YouTube Music" {
		t.Fatalf("unexpected fallback buttons: %+v", fallbackAct.Buttons)
	}
	if act.Timestamps == nil || act.Timestamps.End <= act.Timestamps.Start {
		t.Fatalf("expected valid timestamps, got %+v", act.Timestamps)
	}

	// Paused tracks should omit timestamps.
	state.Status = protocol.StatusPaused
	pausedAct := BuildActivity(state, "", protocol.DisplayModeTrack, now)
	if pausedAct == nil || pausedAct.Timestamps != nil {
		t.Fatalf("expected paused activity without timestamps, got %+v", pausedAct)
	}
	if pausedAct.StatusDisplayType != int(protocol.DisplayModeTrack) {
		t.Fatalf("expected status_display_type=2, got %d", pausedAct.StatusDisplayType)
	}

	// Missing artist/album/artwork should use brand-neutral NekoBeacon fallbacks.
	minimal := protocol.TrackState{
		V:      1,
		Status: protocol.StatusPlaying,
		Title:  "Track Only",
	}
	minAct := BuildActivity(minimal, "", protocol.DisplayModeApp, now)
	if minAct == nil {
		t.Fatalf("expected non-nil minimal activity")
	}
	if minAct.State != "Unknown Artist" {
		t.Fatalf("expected fallback artist 'Unknown Artist', got %q", minAct.State)
	}
	if minAct.Assets == nil || minAct.Assets.LargeImage != "nekobeacon_default" || minAct.Assets.LargeText != "NekoBeacon" {
		t.Fatalf("unexpected fallback assets: %+v", minAct.Assets)
	}
}

func TestClientHandshakeAndCommands(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()

	received := make(chan string, 3)
	go func() {
		defer close(received)
		// Handshake
		op, body, err := ReadFrame(serverConn)
		if err != nil || op != OpcodeHandshake {
			return
		}
		received <- string(body)
		_, _ = serverConn.Write(EncodeFrame(OpcodeFrame, []byte(`{"cmd":"DISPATCH","evt":"READY"}`)))

		// SET_ACTIVITY + ClearActivity
		for i := 0; i < 2; i++ {
			op, body, err := ReadFrame(serverConn)
			if err != nil || op != OpcodeFrame {
				return
			}
			received <- string(body)
			_, _ = serverConn.Write(EncodeFrame(OpcodeFrame, []byte(`{"cmd":"SET_ACTIVITY"}`)))
		}
	}()

	client := NewClient("1234567890")
	client.dialPipe = func(path string, _ time.Duration) (net.Conn, error) {
		if path != `\\.\pipe\discord-ipc-0` {
			return nil, net.ErrClosed
		}
		return clientConn, nil
	}
	defer client.Close()

	err := client.SetActivity(protocol.TrackState{
		V:      1,
		Status: protocol.StatusPlaying,
		Title:  "Track One",
		Artist: "Artist One",
	}, "", protocol.DisplayModeArtist, time.Now())
	if err != nil {
		t.Fatalf("SetActivity: %v", err)
	}
	if err := client.ClearActivity(); err != nil {
		t.Fatalf("ClearActivity: %v", err)
	}

	hsRaw := <-received
	var hs map[string]any
	if err := json.Unmarshal([]byte(hsRaw), &hs); err != nil || hs["client_id"] != "1234567890" {
		t.Fatalf("bad handshake: %s", hsRaw)
	}

	setRaw := <-received
	var setCmd map[string]any
	if err := json.Unmarshal([]byte(setRaw), &setCmd); err != nil || setCmd["cmd"] != "SET_ACTIVITY" {
		t.Fatalf("bad SET_ACTIVITY: %s", setRaw)
	}

	clrRaw := <-received
	var clrCmd map[string]any
	if err := json.Unmarshal([]byte(clrRaw), &clrCmd); err != nil {
		t.Fatalf("bad ClearActivity: %s", clrRaw)
	}
	args := clrCmd["args"].(map[string]any)
	if args["activity"] != nil {
		t.Fatalf("expected nil activity on ClearActivity, got %v", args["activity"])
	}
}

func TestClientReturnsErrorOnDiscordIPCErrorFrame(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()

	go func() {
		_, _, err := ReadFrame(serverConn)
		if err != nil {
			return
		}
		_, _ = serverConn.Write(EncodeFrame(OpcodeFrame, []byte(`{"cmd":"DISPATCH","evt":"READY"}`)))
		_, _, err = ReadFrame(serverConn)
		if err != nil {
			return
		}
		_, _ = serverConn.Write(EncodeFrame(OpcodeFrame, []byte(`{"cmd":"SET_ACTIVITY","evt":"ERROR","data":{"code":4000,"message":"large_image too long"}}`)))
	}()

	client := NewClient("1234567890")
	client.dialPipe = func(path string, _ time.Duration) (net.Conn, error) {
		if path != `\\.\pipe\discord-ipc-0` {
			return nil, net.ErrClosed
		}
		return clientConn, nil
	}
	defer client.Close()

	err := client.SetActivity(protocol.TrackState{
		V:      1,
		Status: protocol.StatusPlaying,
		Title:  "Track One",
		Artist: "Artist One",
	}, "", protocol.DisplayModeArtist, time.Now())
	if err == nil {
		t.Fatalf("expected SetActivity to fail on evt=ERROR")
	}
}

func TestClientHandlesPingAndIgnoresMismatchedNonce(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()

	pongReceived := make(chan bool, 1)
	go func() {
		// Handshake
		if _, _, err := ReadFrame(serverConn); err != nil {
			return
		}
		_, _ = serverConn.Write(EncodeFrame(OpcodeFrame, []byte(`{"cmd":"DISPATCH","evt":"READY"}`)))

		// Read SET_ACTIVITY command to extract its real nonce
		_, cmdBody, err := ReadFrame(serverConn)
		if err != nil {
			return
		}
		var cmd map[string]any
		_ = json.Unmarshal(cmdBody, &cmd)
		nonce, _ := cmd["nonce"].(string)

		// Send an unsolicited PING first
		_, _ = serverConn.Write(EncodeFrame(OpcodePing, []byte(`{"ping":1}`)))
		pongOp, _, err := ReadFrame(serverConn)
		pongReceived <- (err == nil && pongOp == OpcodePong)

		// Send an out-of-band frame with a mismatched nonce, then the real reply
		_, _ = serverConn.Write(EncodeFrame(OpcodeFrame, []byte(`{"cmd":"DISPATCH","nonce":"other-nonce"}`)))
		_, _ = serverConn.Write(EncodeFrame(OpcodeFrame, []byte(`{"cmd":"SET_ACTIVITY","nonce":"`+nonce+`"}`)))
	}()

	client := NewClient("1234567890")
	client.dialPipe = func(path string, _ time.Duration) (net.Conn, error) {
		if path != `\\.\pipe\discord-ipc-0` {
			return nil, net.ErrClosed
		}
		return clientConn, nil
	}
	defer client.Close()

	err := client.SetActivity(protocol.TrackState{
		V:      1,
		Status: protocol.StatusPlaying,
		Title:  "Track Ping",
		Artist: "Artist Ping",
	}, "", protocol.DisplayModeArtist, time.Now())
	if err != nil {
		t.Fatalf("SetActivity failed across ping/mismatched-nonce: %v", err)
	}
	if ok := <-pongReceived; !ok {
		t.Fatalf("expected client to reply with OpcodePong to OpcodePing")
	}
}
