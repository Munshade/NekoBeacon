package relay

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"nekobeacon/daemon/internal/crypto"
	"nekobeacon/daemon/internal/protocol"
)

func TestBuildSubscribeURL(t *testing.T) {
	creds, _ := crypto.GenerateRoomCredentials()
	got, err := BuildSubscribeURL("https://example.workers.dev", creds.RoomID, false)
	if err != nil || got != "wss://example.workers.dev/v2/rooms/"+creds.RoomID+"/subscribe" {
		t.Fatalf("unexpected ws url: %q err=%v", got, err)
	}
	if _, err := BuildSubscribeURL("http://127.0.0.1:8787", creds.RoomID, false); err == nil {
		t.Fatalf("expected insecure localhost http to be rejected in production mode")
	}
	if _, err := BuildSubscribeURL("http://remote.example.com", creds.RoomID, true); err == nil {
		t.Fatalf("expected non-localhost http to be rejected")
	}
	gotLocal, err := BuildSubscribeURL("http://127.0.0.1:8787", creds.RoomID, true)
	if err != nil || gotLocal != "ws://127.0.0.1:8787/v2/rooms/"+creds.RoomID+"/subscribe" {
		t.Fatalf("expected localhost ws allowed in test mode, got %q err=%v", gotLocal, err)
	}
	for _, bad := range []string{
		"https://",
		"https://user:pass@example.workers.dev",
		"https:opaque.workers.dev",
		"https://example.workers.dev?foo=bar",
		"https://example.workers.dev#frag",
	} {
		if _, err := BuildSubscribeURL(bad, creds.RoomID, false); err == nil {
			t.Fatalf("expected BuildSubscribeURL(%q) to fail", bad)
		}
	}
}

func TestClientRejectsRedirectAndSurfacesAuthErrors(t *testing.T) {
	creds, _ := crypto.GenerateRoomCredentials()
	key, _ := crypto.DecodeKeyBase64URL(creds.E2EEKey)

	var targetHits atomic.Int32
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer targetSrv.Close()

	redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSrv.URL, http.StatusFound)
	}))
	defer redirectSrv.Close()

	statusErrCh := make(chan error, 4)
	client, err := newClient(
		RoomConfig{
			BaseURL:         redirectSrv.URL,
			RoomID:          creds.RoomID,
			PubHash:         creds.PubHash,
			SubscriberToken: creds.SubToken,
			E2EEKey:         key,
			RelayAccessKey:  "secret-relay-key",
		},
		true,
		nil,
		nil,
		func(connected bool, err error) {
			if !connected && err != nil {
				select {
				case statusErrCh <- err:
				default:
				}
			}
		},
	)
	if err != nil {
		t.Fatalf("newClient redirect: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		client.Run(ctx)
	}()

	select {
	case gotErr := <-statusErrCh:
		if gotErr == nil {
			t.Fatalf("expected redirect rejection error")
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for redirect rejection")
	}
	cancel()
	<-done

	if targetHits.Load() != 0 {
		t.Fatalf("expected redirect target never to be hit, got %d hits", targetHits.Load())
	}
	// Verify e2eeKey was zeroed when Run exited.
	for i, b := range client.e2eeKey {
		if b != 0 {
			t.Fatalf("expected e2eeKey to be zeroed on Run exit, byte %d was %d", i, b)
		}
	}

	// Verify HTTP 401 surfaces *AuthError cleanly in onStatus.
	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
	}))
	defer authSrv.Close()

	authErrCh := make(chan error, 4)
	authClient, err := newClient(
		RoomConfig{
			BaseURL:         authSrv.URL,
			RoomID:          creds.RoomID,
			PubHash:         creds.PubHash,
			SubscriberToken: creds.SubToken,
			E2EEKey:         key,
		},
		true,
		nil,
		nil,
		func(connected bool, err error) {
			if !connected && err != nil {
				select {
				case authErrCh <- err:
				default:
				}
			}
		},
	)
	if err != nil {
		t.Fatalf("newClient auth: %v", err)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	go authClient.Run(ctx2)
	defer cancel2()

	select {
	case gotErr := <-authErrCh:
		var ae *AuthError
		if !errors.As(gotErr, &ae) || ae.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected *AuthError(401), got %T: %v", gotErr, gotErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for HTTP 401 AuthError")
	}
}

func TestClientReceivesDecryptsAndHandlesPingClear(t *testing.T) {
	creds, err := crypto.GenerateRoomCredentials()
	if err != nil {
		t.Fatalf("GenerateRoomCredentials: %v", err)
	}
	key, err := crypto.DecodeKeyBase64URL(creds.E2EEKey)
	if err != nil {
		t.Fatalf("DecodeKeyBase64URL: %v", err)
	}

	type headersSeen struct {
		auth string
		peer string
		key  string
	}
	hdrCh := make(chan headersSeen, 1)
	pingSeenCh := make(chan bool, 1)

	expectedPath := "/v2/rooms/" + creds.RoomID + "/subscribe"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != expectedPath {
			http.NotFound(w, r)
			return
		}
		select {
		case hdrCh <- headersSeen{
			auth: r.Header.Get("Authorization"),
			peer: r.Header.Get("X-Room-Peer"),
			key:  r.Header.Get("X-Relay-Key"),
		}:
		default:
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()

		ctx := r.Context()
		go func() {
			for {
				_, data, err := conn.Read(ctx)
				if err != nil {
					return
				}
				if string(data) == "ping" {
					_ = conn.Write(ctx, websocket.MessageText, []byte("pong"))
					select {
					case pingSeenCh <- true:
					default:
					}
				}
			}
		}()

		track := protocol.TrackState{
			V:          1,
			Source:     protocol.SourceDesktop, // Verify client forces SourceAndroid
			BootID:     "phone-boot-1",
			Seq:        1,
			SentAtMs:   time.Now().UnixMilli(),
			Status:     protocol.StatusPlaying,
			Title:      "Mobile Song",
			Artist:     "Mobile Artist",
			DurationMs: 180000,
			PositionMs: 5000,
		}
		rawTrack, _ := json.Marshal(track)
		env, _ := crypto.EncryptEnvelopeForRoom(key, creds.RoomID, rawTrack, 300)
		envJSON, _ := json.Marshal(env)
		_ = conn.Write(ctx, websocket.MessageText, envJSON)

		// Send duplicate seq=1 to verify replay rejection, then send clear message.
		_ = conn.Write(ctx, websocket.MessageText, envJSON)
		time.Sleep(50 * time.Millisecond)
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"v":1,"clear":true}`))

		<-ctx.Done()
	}))
	defer srv.Close()

	tracks := make(chan protocol.TrackState, 4)
	clears := make(chan bool, 4)

	client, err := newClient(
		RoomConfig{
			BaseURL:         srv.URL,
			RoomID:          creds.RoomID,
			PubHash:         creds.PubHash,
			SubscriberToken: creds.SubToken,
			E2EEKey:         key,
			RelayAccessKey:  "optional-access-key",
		},
		true,
		func(s protocol.TrackState) { tracks <- s },
		func() { clears <- true },
		nil,
	)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	client.PingInterval = 50 * time.Millisecond
	client.ReadTimeout = 500 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go client.Run(ctx)

	select {
	case hdr := <-hdrCh:
		if hdr.auth != "Bearer "+creds.SubToken || hdr.peer != creds.PubHash || hdr.key != "optional-access-key" {
			t.Fatalf("unexpected headers: %+v", hdr)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for auth headers")
	}

	select {
	case tr := <-tracks:
		if tr.Title != "Mobile Song" || tr.Source != protocol.SourceAndroid {
			t.Fatalf("unexpected track: %+v", tr)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for decrypted track")
	}

	select {
	case <-clears:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for clear message")
	}

	select {
	case <-pingSeenCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for ping/pong keepalive")
	}

	if len(tracks) != 0 {
		t.Fatalf("expected replayed seq=1 packet to be dropped")
	}
}
