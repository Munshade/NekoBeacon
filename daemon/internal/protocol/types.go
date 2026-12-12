package protocol

import (
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	ProtocolVersion = 1

	SourceDesktop = "desktop"
	SourceAndroid = "android"

	StatusPlaying = "playing"
	StatusPaused  = "paused"
	StatusStopped = "stopped"

	MaxTextRunes  = 128
	MaxURLLength  = 300
	MaxDurationMs = 24 * 60 * 60 * 1000
)

type DisplayMode int

const (
	DisplayModeApp    DisplayMode = 0
	DisplayModeArtist DisplayMode = 1
	DisplayModeTrack  DisplayMode = 2
)

func (m DisplayMode) Valid() bool {
	return m == DisplayModeApp || m == DisplayModeArtist || m == DisplayModeTrack
}

type TrackState struct {
	V          int    `json:"v"`
	Source     string `json:"source"`
	BootID     string `json:"bootId"`
	Seq        uint64 `json:"seq"`
	SentAtMs   int64  `json:"sentAtMs"`
	Status     string `json:"status"`
	Title      string `json:"title"`
	Artist     string `json:"artist"`
	Album      string `json:"album"`
	DurationMs int64  `json:"durationMs"`
	PositionMs int64  `json:"positionMs"`
	VideoID    string `json:"videoId,omitempty"`
	ArtworkURL string `json:"artworkUrl,omitempty"`
}

type WireEnvelope struct {
	V          int    `json:"v"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
	TTLSec     int    `json:"ttlSec"`
}

type ClearMessage struct {
	V     int  `json:"v"`
	Clear bool `json:"clear"`
}

var videoIDRegex = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)

var allowedArtworkHosts = map[string]struct{}{
	"lh3.googleusercontent.com": {},
	"i.ytimg.com":               {},
	"is1-ssl.mzstatic.com":      {},
	"is2-ssl.mzstatic.com":      {},
	"is3-ssl.mzstatic.com":      {},
	"is4-ssl.mzstatic.com":      {},
	"is5-ssl.mzstatic.com":      {},
}

func IsValidVideoID(id string) bool {
	return videoIDRegex.MatchString(id)
}

func IsAllowedArtworkURL(raw string) bool {
	if raw == "" || len(raw) > MaxURLLength {
		return false
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return false
	}
	if parsed.User != nil || parsed.Opaque != "" || parsed.Port() != "" {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	_, ok := allowedArtworkHosts[host]
	return ok
}

func StripAndClamp(s string, maxRunes int) string {
	if s == "" || maxRunes <= 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\r' || r == '\n' || r == '\t' {
			b.WriteByte(' ')
			continue
		}
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	cleaned := strings.TrimSpace(b.String())
	if utf8.RuneCountInString(cleaned) <= maxRunes {
		return cleaned
	}
	runes := []rune(cleaned)
	return strings.TrimSpace(string(runes[:maxRunes]))
}

func PadDiscordMinLength(s string) string {
	if utf8.RuneCountInString(s) == 1 {
		return s + " "
	}
	return s
}

func SanitizeTrackState(in TrackState) TrackState {
	out := in
	out.V = ProtocolVersion

	switch out.Status {
	case StatusPlaying, StatusPaused, StatusStopped:
	default:
		out.Status = StatusStopped
	}

	out.BootID = StripAndClamp(out.BootID, 64)
	out.Title = StripAndClamp(out.Title, MaxTextRunes)
	out.Artist = StripAndClamp(out.Artist, MaxTextRunes)
	out.Album = StripAndClamp(out.Album, MaxTextRunes)

	if out.DurationMs < 0 {
		out.DurationMs = 0
	} else if out.DurationMs > MaxDurationMs {
		out.DurationMs = MaxDurationMs
	}
	if out.PositionMs < 0 {
		out.PositionMs = 0
	} else if out.PositionMs > MaxDurationMs {
		out.PositionMs = MaxDurationMs
	}
	if !IsValidVideoID(out.VideoID) {
		out.VideoID = ""
	}
	if !IsAllowedArtworkURL(out.ArtworkURL) {
		out.ArtworkURL = ""
	}
	return out
}
