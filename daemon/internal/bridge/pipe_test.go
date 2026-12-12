package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/Microsoft/go-winio"

	"nekobeacon/daemon/internal/protocol"
)

func TestPipeServerRoundTrip(t *testing.T) {
	_, sddl, err := PipeNameForCurrentUser()
	if err != nil {
		t.Fatalf("PipeNameForCurrentUser: %v", err)
	}
	testPipe := fmt.Sprintf(`\\.\pipe\nekobeacon-test-%d`, time.Now().UnixNano())

	received := make(chan protocol.TrackState, 1)
	srv := NewServer(testPipe, sddl, func(state protocol.TrackState) {
		received <- state
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}

	timeout := 2 * time.Second
	conn, err := winio.DialPipe(testPipe, &timeout)
	if err != nil {
		t.Fatalf("DialPipe: %v", err)
	}
	defer conn.Close()

	// Intentionally claim wrong source to prove server overwrites Source to desktop.
	payload, _ := json.Marshal(protocol.TrackState{
		V:      1,
		Source: protocol.SourceAndroid,
		Status: protocol.StatusPlaying,
		Title:  "Pipe Track",
		Artist: "Pipe Artist",
	})
	if err := WriteFrame(conn, payload); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	ack, err := ReadFrame(conn)
	if err != nil {
		t.Fatalf("ReadFrame ack: %v", err)
	}
	if string(ack) != `{"ok":true}` {
		t.Fatalf("unexpected ack: %s", ack)
	}

	select {
	case got := <-received:
		if got.Source != protocol.SourceDesktop || got.Title != "Pipe Track" {
			t.Fatalf("unexpected state: %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for pipe callback")
	}
}

func TestMultiServerConcurrentClientsAndDisconnect(t *testing.T) {
	_, sddl, err := PipeNameForCurrentUser()
	if err != nil {
		t.Fatalf("PipeNameForCurrentUser: %v", err)
	}
	testPipe := fmt.Sprintf(`\\.\pipe\nekobeacon-multitest-%d`, time.Now().UnixNano())

	type clientEvent struct {
		id    uint64
		title string
	}
	tracks := make(chan clientEvent, 4)
	disconnects := make(chan uint64, 4)

	srv := NewMultiServer(
		testPipe,
		sddl,
		func(clientID uint64, state protocol.TrackState) {
			tracks <- clientEvent{id: clientID, title: state.Title}
		},
		func(clientID uint64) {
			disconnects <- clientID
		},
	)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}

	timeout := 2 * time.Second
	conn1, err := winio.DialPipe(testPipe, &timeout)
	if err != nil {
		t.Fatalf("DialPipe 1: %v", err)
	}
	defer conn1.Close()

	conn2, err := winio.DialPipe(testPipe, &timeout)
	if err != nil {
		t.Fatalf("DialPipe 2: %v", err)
	}
	defer conn2.Close()

	send := func(c interface {
		Write([]byte) (int, error)
		Read([]byte) (int, error)
	}, title string) {
		t.Helper()
		raw, _ := json.Marshal(protocol.TrackState{
			V:      1,
			Status: protocol.StatusPlaying,
			Title:  title,
			Artist: "Artist",
		})
		if err := WriteFrame(c, raw); err != nil {
			t.Fatalf("WriteFrame(%s): %v", title, err)
		}
		if _, err := ReadFrame(c); err != nil {
			t.Fatalf("ReadFrame(%s): %v", title, err)
		}
	}

	send(conn1, "Brave")
	send(conn2, "Zen")

	ev1 := <-tracks
	ev2 := <-tracks
	if ev1.id == ev2.id || ev1.id == 0 || ev2.id == 0 {
		t.Fatalf("expected distinct non-zero client IDs, got %+v and %+v", ev1, ev2)
	}

	_ = conn1.Close()
	select {
	case discID := <-disconnects:
		var braveID uint64
		if ev1.title == "Brave" {
			braveID = ev1.id
		} else {
			braveID = ev2.id
		}
		if discID != braveID {
			t.Fatalf("expected disconnect for Brave client %d, got %d", braveID, discID)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for disconnect callback")
	}
}
