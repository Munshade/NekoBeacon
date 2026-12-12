package arbiter

import (
	"testing"
	"time"

	"nekobeacon/daemon/internal/protocol"
)

func TestArbiterPrecedencePauseAndExpiry(t *testing.T) {
	a := New()
	t0 := time.Unix(1795700000, 0)

	mobile := protocol.TrackState{
		V:          1,
		Status:     protocol.StatusPlaying,
		Title:      "Phone Song",
		Artist:     "Phone Artist",
		DurationMs: 60000,
		PositionMs: 0,
	}
	desktop := protocol.TrackState{
		V:          1,
		Status:     protocol.StatusPlaying,
		Title:      "PC Song",
		Artist:     "PC Artist",
		DurationMs: 60000,
		PositionMs: 0,
	}

	// Mobile active alone -> mobile wins.
	a.UpdateMobile(mobile, t0)
	active, _ := a.Evaluate(t0)
	if active == nil || active.Title != "Phone Song" || active.Source != protocol.SourceAndroid {
		t.Fatalf("expected mobile track, got %+v", active)
	}

	// Desktop starts playing -> desktop overrides mobile immediately.
	a.UpdateDesktop(desktop, t0.Add(2*time.Second))
	active, _ = a.Evaluate(t0.Add(2 * time.Second))
	if active == nil || active.Title != "PC Song" || active.Source != protocol.SourceDesktop {
		t.Fatalf("expected desktop override, got %+v", active)
	}

	// Desktop pauses -> holds paused desktop for <10s, then switches to mobile at +10s.
	desktop.Status = protocol.StatusPaused
	a.UpdateDesktop(desktop, t0.Add(5*time.Second))
	active, next := a.Evaluate(t0.Add(10 * time.Second))
	if active == nil || active.Title != "PC Song" || next <= 0 {
		t.Fatalf("expected desktop pause grace before 10s, got active=%+v next=%v", active, next)
	}
	active, _ = a.Evaluate(t0.Add(15 * time.Second))
	if active == nil || active.Title != "Phone Song" {
		t.Fatalf("expected mobile takeover after 10s desktop pause, got %+v", active)
	}

	// Clear mobile -> falls back to nil after desktop pause grace (15s total).
	a.ClearMobile()
	active, _ = a.Evaluate(t0.Add(21 * time.Second))
	if active != nil {
		t.Fatalf("expected nil after mobile clear and desktop pause grace expired, got %+v", active)
	}

	// Manual Pause Sharing immediately suppresses active desktop track.
	desktop.Status = protocol.StatusPlaying
	a.UpdateDesktop(desktop, t0.Add(22*time.Second))
	a.SetPausedSharing(true)
	if active, _ := a.Evaluate(t0.Add(22 * time.Second)); active != nil {
		t.Fatalf("expected nil when sharing is paused")
	}
	a.SetPausedSharing(false)

	// Watchdog expiry after duration + 15s clears track automatically.
	if active, _ := a.Evaluate(t0.Add(22*time.Second + 76*time.Second)); active != nil {
		t.Fatalf("expected watchdog expiry after duration+15s, got %+v", active)
	}
}

func TestArbiterConcurrentDesktopBrowsers(t *testing.T) {
	a := New()
	t0 := time.Unix(1795701000, 0)

	braveTrack := protocol.TrackState{
		V:          1,
		BootID:     "brave-tab-1",
		Status:     protocol.StatusPlaying,
		Title:      "Brave Song",
		Artist:     "Brave Artist",
		DurationMs: 180000,
		PositionMs: 10000,
	}
	zenTrack := protocol.TrackState{
		V:          1,
		BootID:     "zen-tab-1",
		Status:     protocol.StatusPlaying,
		Title:      "Zen Song",
		Artist:     "Zen Artist",
		DurationMs: 200000,
		PositionMs: 5000,
	}

	// Client 1 (Brave) starts playing.
	a.UpdateDesktopClient(1, braveTrack, t0)
	if active, _ := a.Evaluate(t0); active == nil || active.Title != "Brave Song" {
		t.Fatalf("expected Brave Song, got %+v", active)
	}

	// Client 2 (Zen) opens an idle/paused tab -> must NOT steal focus from playing Brave.
	zenPaused := zenTrack
	zenPaused.Status = protocol.StatusPaused
	a.UpdateDesktopClient(2, zenPaused, t0.Add(3*time.Second))
	if active, _ := a.Evaluate(t0.Add(3 * time.Second)); active == nil || active.Title != "Brave Song" {
		t.Fatalf("paused Zen tab should not override playing Brave, got %+v", active)
	}

	// Client 2 (Zen) starts playing -> newer startedPlayingAt takes over cleanly.
	a.UpdateDesktopClient(2, zenTrack, t0.Add(5*time.Second))
	if active, _ := a.Evaluate(t0.Add(5 * time.Second)); active == nil || active.Title != "Zen Song" {
		t.Fatalf("newly playing Zen tab should take over, got %+v", active)
	}

	// Client 1 (Brave) sends a 20s keepalive for its older still-playing track -> must NOT ping-pong back to Brave.
	braveKeepalive := braveTrack
	braveKeepalive.PositionMs = 30000
	a.UpdateDesktopClient(1, braveKeepalive, t0.Add(20*time.Second))
	if active, _ := a.Evaluate(t0.Add(20 * time.Second)); active == nil || active.Title != "Zen Song" {
		t.Fatalf("Brave keepalive should not steal focus from newer Zen playback, got %+v", active)
	}

	// Client 1 (Brave) closes its tab (sends stopped + disconnects) -> Zen stays uninterrupted.
	braveStopped := braveTrack
	braveStopped.Status = protocol.StatusStopped
	a.UpdateDesktopClient(1, braveStopped, t0.Add(22*time.Second))
	a.RemoveDesktopClient(1)
	if eff := a.EffectiveDesktop(t0.Add(22 * time.Second)); eff.Status != protocol.StatusPlaying || eff.Title != "Zen Song" {
		t.Fatalf("closing Brave should leave Zen effective, got %+v", eff)
	}

	// Client 2 (Zen) browser closes abruptly (pipe disconnect) -> clears immediately without waiting 3m for watchdog.
	a.RemoveDesktopClient(2)
	if active, _ := a.Evaluate(t0.Add(23 * time.Second)); active != nil {
		t.Fatalf("expected nil immediately after active browser pipe disconnects, got %+v", active)
	}
	if eff := a.EffectiveDesktop(t0.Add(23 * time.Second)); eff.Status != protocol.StatusStopped {
		t.Fatalf("expected EffectiveDesktop stopped after disconnect, got %+v", eff)
	}
}
