package arbiter

import (
	"sync"
	"time"

	"nekobeacon/daemon/internal/protocol"
)

const (
	PauseGraceDuration     = 15 * time.Second
	MobileTakeoverOnPause  = 10 * time.Second
	WatchdogExtraDuration  = 15 * time.Second
	NoDurationMaxTrackIdle = 10 * time.Minute
)

type desktopSession struct {
	state            protocol.TrackState
	updatedAt        time.Time
	startedPlayingAt time.Time
	pausedAt         time.Time
}

type Arbiter struct {
	mu       sync.Mutex
	desktops map[uint64]*desktopSession

	mobile          *protocol.TrackState
	mobileUpdatedAt time.Time
	mobilePausedAt  time.Time

	pausedSharing bool
}

func New() *Arbiter {
	return &Arbiter{
		desktops: make(map[uint64]*desktopSession),
	}
}

func (a *Arbiter) UpdateDesktop(state protocol.TrackState, now time.Time) {
	a.UpdateDesktopClient(0, state, now)
}

func (a *Arbiter) UpdateDesktopClient(clientID uint64, state protocol.TrackState, now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.desktops == nil {
		a.desktops = make(map[uint64]*desktopSession)
	}
	a.pruneExpiredDesktopsLocked(now)

	clean := protocol.SanitizeTrackState(state)
	clean.Source = protocol.SourceDesktop

	var migrated *desktopSession
	if clean.BootID != "" {
		for id, sess := range a.desktops {
			if id != clientID && sess.state.BootID == clean.BootID {
				migrated = sess
				delete(a.desktops, id)
			}
		}
	}

	if clean.Status == protocol.StatusStopped || clean.Title == "" {
		delete(a.desktops, clientID)
		return
	}

	prev := a.desktops[clientID]
	if prev == nil {
		prev = migrated
	}

	var startedPlayingAt time.Time
	var pausedAt time.Time

	if clean.Status == protocol.StatusPlaying {
		samePlayingTrack := prev != nil &&
			prev.state.Status == protocol.StatusPlaying &&
			prev.state.Title == clean.Title &&
			prev.state.Artist == clean.Artist &&
			prev.state.VideoID == clean.VideoID
		if samePlayingTrack && !prev.startedPlayingAt.IsZero() {
			startedPlayingAt = prev.startedPlayingAt
		} else {
			startedPlayingAt = now
		}
	} else if clean.Status == protocol.StatusPaused {
		if prev != nil && prev.state.Status == protocol.StatusPaused && !prev.pausedAt.IsZero() {
			pausedAt = prev.pausedAt
		} else {
			pausedAt = now
		}
	}

	a.desktops[clientID] = &desktopSession{
		state:            clean,
		updatedAt:        now,
		startedPlayingAt: startedPlayingAt,
		pausedAt:         pausedAt,
	}
}

func (a *Arbiter) RemoveDesktopClient(clientID uint64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.desktops, clientID)
}

func (a *Arbiter) EffectiveDesktop(now time.Time) protocol.TrackState {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.pruneExpiredDesktopsLocked(now)
	if playSess, _ := a.bestPlayingDesktopLocked(now); playSess != nil {
		return playSess.state
	}
	if pauseSess, _ := a.bestPausedDesktopLocked(now); pauseSess != nil {
		return pauseSess.state
	}
	return protocol.TrackState{
		V:      protocol.ProtocolVersion,
		Source: protocol.SourceDesktop,
		Status: protocol.StatusStopped,
	}
}

func (a *Arbiter) UpdateMobile(state protocol.TrackState, now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()

	clean := protocol.SanitizeTrackState(state)
	clean.Source = protocol.SourceAndroid

	if clean.Status == protocol.StatusStopped || clean.Title == "" {
		a.mobile = nil
		a.mobileUpdatedAt = time.Time{}
		a.mobilePausedAt = time.Time{}
		return
	}

	if clean.Status == protocol.StatusPaused {
		if a.mobilePausedAt.IsZero() {
			a.mobilePausedAt = now
		}
	} else {
		a.mobilePausedAt = time.Time{}
	}

	a.mobile = &clean
	a.mobileUpdatedAt = now
}

func (a *Arbiter) ClearMobile() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.mobile = nil
	a.mobileUpdatedAt = time.Time{}
	a.mobilePausedAt = time.Time{}
}

func (a *Arbiter) SetPausedSharing(paused bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pausedSharing = paused
}

func (a *Arbiter) IsPausedSharing() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.pausedSharing
}

func (a *Arbiter) Evaluate(now time.Time) (*protocol.TrackState, time.Duration) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.pausedSharing {
		return nil, 0
	}

	a.pruneExpiredDesktopsLocked(now)

	if playSess, deskExp := a.bestPlayingDesktopLocked(now); playSess != nil {
		return cloneTrack(&playSess.state), deskExp
	}

	pauseSess, deskPauseRem := a.bestPausedDesktopLocked(now)
	deskPausedGrace := pauseSess != nil
	mobPlay, mobExp := playingRemaining(a.mobile, a.mobileUpdatedAt, now)

	// Mobile takes over when desktop is absent/stopped/expired, or paused > 10s.
	desktopAllowsMobile := !deskPausedGrace ||
		(!pauseSess.pausedAt.IsZero() && !now.Before(pauseSess.pausedAt.Add(MobileTakeoverOnPause)))

	if mobPlay {
		if desktopAllowsMobile {
			return cloneTrack(a.mobile), mobExp
		}
		// Desktop paused recently (< 10s); wake right when mobile takeover threshold hits.
		if deskPausedGrace && !pauseSess.pausedAt.IsZero() {
			takeoverIn := pauseSess.pausedAt.Add(MobileTakeoverOnPause).Sub(now)
			return cloneTrack(&pauseSess.state), minPositive(deskPauseRem, takeoverIn)
		}
	}

	if deskPausedGrace {
		return cloneTrack(&pauseSess.state), deskPauseRem
	}

	if mobPausedGrace, mobPauseRem := pausedRemaining(a.mobile, a.mobilePausedAt, now); mobPausedGrace {
		return cloneTrack(a.mobile), mobPauseRem
	}

	return nil, 0
}

func (a *Arbiter) pruneExpiredDesktopsLocked(now time.Time) {
	for id, sess := range a.desktops {
		playOk, _ := playingRemaining(&sess.state, sess.updatedAt, now)
		pauseOk, _ := pausedRemaining(&sess.state, sess.pausedAt, now)
		if !playOk && !pauseOk {
			delete(a.desktops, id)
		}
	}
}

func (a *Arbiter) bestPlayingDesktopLocked(now time.Time) (*desktopSession, time.Duration) {
	var best *desktopSession
	var bestID uint64
	var bestRem time.Duration
	for id, sess := range a.desktops {
		ok, rem := playingRemaining(&sess.state, sess.updatedAt, now)
		if !ok {
			continue
		}
		if best == nil ||
			sess.startedPlayingAt.After(best.startedPlayingAt) ||
			(sess.startedPlayingAt.Equal(best.startedPlayingAt) &&
				(sess.updatedAt.After(best.updatedAt) || (sess.updatedAt.Equal(best.updatedAt) && id > bestID))) {
			best = sess
			bestID = id
			bestRem = rem
		}
	}
	return best, bestRem
}

func (a *Arbiter) bestPausedDesktopLocked(now time.Time) (*desktopSession, time.Duration) {
	var best *desktopSession
	var bestID uint64
	var bestRem time.Duration
	for id, sess := range a.desktops {
		ok, rem := pausedRemaining(&sess.state, sess.pausedAt, now)
		if !ok {
			continue
		}
		if best == nil ||
			sess.pausedAt.After(best.pausedAt) ||
			(sess.pausedAt.Equal(best.pausedAt) && id > bestID) {
			best = sess
			bestID = id
			bestRem = rem
		}
	}
	return best, bestRem
}

func playingRemaining(s *protocol.TrackState, updatedAt, now time.Time) (bool, time.Duration) {
	if s == nil || s.Status != protocol.StatusPlaying || s.Title == "" {
		return false, 0
	}
	var deadline time.Time
	if s.DurationMs > 0 {
		remMs := s.DurationMs - s.PositionMs
		if remMs < 0 {
			remMs = 0
		}
		deadline = updatedAt.Add(time.Duration(remMs)*time.Millisecond + WatchdogExtraDuration)
	} else {
		deadline = updatedAt.Add(NoDurationMaxTrackIdle)
	}
	if !now.Before(deadline) {
		return false, 0
	}
	return true, deadline.Sub(now)
}

func pausedRemaining(s *protocol.TrackState, pausedAt, now time.Time) (bool, time.Duration) {
	if s == nil || s.Status != protocol.StatusPaused || s.Title == "" || pausedAt.IsZero() {
		return false, 0
	}
	deadline := pausedAt.Add(PauseGraceDuration)
	if !now.Before(deadline) {
		return false, 0
	}
	return true, deadline.Sub(now)
}

func minPositive(a, b time.Duration) time.Duration {
	if a <= 0 {
		return b
	}
	if b <= 0 || a < b {
		return a
	}
	return b
}

func cloneTrack(s *protocol.TrackState) *protocol.TrackState {
	if s == nil {
		return nil
	}
	c := *s
	return &c
}
