package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"testing"
	"time"

	"nekobeacon/daemon/internal/arbiter"
	"nekobeacon/daemon/internal/crypto"
	"nekobeacon/daemon/internal/discord"
	"nekobeacon/daemon/internal/protocol"
)

func TestLiveWranglerDevE2E(t *testing.T) {
	baseURL := os.Getenv("NEKOBEACON_WRANGLER_URL")
	if baseURL == "" {
		t.Skip("set NEKOBEACON_WRANGLER_URL to run against live wrangler dev")
	}

	creds, err := crypto.GenerateRoomCredentials()
	if err != nil {
		t.Fatalf("GenerateRoomCredentials: %v", err)
	}
	key, err := crypto.DecodeKeyBase64URL(creds.E2EEKey)
	if err != nil {
		t.Fatalf("decode key: %v", err)
	}
	accessKey := os.Getenv("NEKOBEACON_RELAY_ACCESS_KEY")

	arb := arbiter.New()
	received := make(chan protocol.TrackState, 2)
	connected := make(chan struct{}, 1)

	client, err := newClient(
		RoomConfig{
			BaseURL:         baseURL,
			RoomID:          creds.RoomID,
			PubHash:         creds.PubHash,
			SubscriberToken: creds.SubToken,
			E2EEKey:         key,
			RelayAccessKey:  accessKey,
		},
		true,
		func(s protocol.TrackState) {
			arb.UpdateMobile(s, time.Now())
			received <- s
		},
		func() {
			arb.ClearMobile()
		},
		func(ok bool, _ error) {
			if ok {
				select {
				case connected <- struct{}{}:
				default:
				}
			}
		},
	)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go client.Run(ctx)

	select {
	case <-connected:
	case <-time.After(15 * time.Second):
		t.Fatalf("timed out connecting to %s", baseURL)
	}

	track := protocol.TrackState{
		V:          1,
		Source:     protocol.SourceAndroid,
		BootID:     "e2e-android-boot",
		Seq:        1,
		SentAtMs:   time.Now().UnixMilli(),
		Status:     protocol.StatusPlaying,
		Title:      "Live Wrangler Song",
		Artist:     "Live Wrangler Artist",
		Album:      "Live Album",
		DurationMs: 180000,
		PositionMs: 12000,
		ArtworkURL: "https://lh3.googleusercontent.com/live",
	}
	plain, _ := json.Marshal(track)
	env, err := crypto.EncryptEnvelopeForRoom(key, creds.RoomID, plain, 120)
	if err != nil {
		t.Fatalf("EncryptEnvelopeForRoom: %v", err)
	}
	envBytes, _ := json.Marshal(env)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v2/rooms/"+creds.RoomID+"/publish", bytes.NewReader(envBytes))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+creds.PubToken)
	req.Header.Set("X-Room-Peer", creds.SubHash)
	if accessKey != "" {
		req.Header.Set("X-Relay-Key", accessKey)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /publish: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("unexpected /publish status: %d", resp.StatusCode)
	}

	select {
	case got := <-received:
		if got.Title != "Live Wrangler Song" || got.Source != protocol.SourceAndroid {
			t.Fatalf("unexpected decrypted track: %+v", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for track from wrangler dev DO broadcast")
	}

	active, _ := arb.Evaluate(time.Now())
	if active == nil {
		t.Fatalf("expected arbiter active track")
	}
	act := discord.BuildActivity(*active, "", protocol.DisplayModeArtist, time.Now())
	if act == nil || act.Type != 2 || act.StatusDisplayType != 1 || act.Details != "Live Wrangler Song" {
		t.Fatalf("unexpected Discord activity: %+v", act)
	}
}
