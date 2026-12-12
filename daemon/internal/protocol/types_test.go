package protocol

import (
	"strings"
	"testing"
)

func TestIsAllowedArtworkURL(t *testing.T) {
	allowed := []string{
		"https://lh3.googleusercontent.com/abc123=w544-h544",
		"https://i.ytimg.com/vi/dQw4w9WgXcQ/hqdefault.jpg",
		"https://is1-ssl.mzstatic.com/image/thumb/600x600bb.jpg",
		"https://is5-ssl.mzstatic.com/image/thumb/600x600bb.jpg",
	}
	for _, u := range allowed {
		if !IsAllowedArtworkURL(u) {
			t.Fatalf("expected URL to be allowed: %s", u)
		}
	}

	blocked := []string{
		"",
		"http://lh3.googleusercontent.com/abc",
		"https://coverartarchive.org/release/1234/front-500",
		"https://evil.example.com/pixel.png",
		"https://lh3.googleusercontent.com.evil.com/abc",
		"https://user:pass@lh3.googleusercontent.com/abc",
		"https://lh3.googleusercontent.com:8443/abc",
		"https://lh3.googleusercontent.com/abc\nHost:evil",
		"https://lh3.googleusercontent.com/" + strings.Repeat("a", 300),
		"javascript:alert(1)",
	}
	for _, u := range blocked {
		if IsAllowedArtworkURL(u) {
			t.Fatalf("expected URL to be blocked: %q", u)
		}
	}
}

func TestSanitizeTrackState(t *testing.T) {
	longTitle := strings.Repeat("a", 200)
	in := TrackState{
		V:          99,
		Source:     SourceDesktop,
		BootID:     "boot-1\x00\n",
		Status:     "unknown",
		Title:      "  Hello\x07\nWorld " + longTitle,
		Artist:     "X",
		Album:      "Alb\x1fum",
		DurationMs: -10,
		PositionMs: -5,
		VideoID:    "https://evil.com",
		ArtworkURL: "http://evil.com/track.png",
	}
	out := SanitizeTrackState(in)
	if out.V != ProtocolVersion {
		t.Fatalf("expected V=1, got %d", out.V)
	}
	if out.Status != StatusStopped {
		t.Fatalf("expected StatusStopped, got %s", out.Status)
	}
	if out.BootID != "boot-1" {
		t.Fatalf("unexpected BootID: %q", out.BootID)
	}
	if len([]rune(out.Title)) > MaxTextRunes {
		t.Fatalf("title not clamped: len=%d", len([]rune(out.Title)))
	}
	if strings.ContainsAny(out.Title, "\x07\n") {
		t.Fatalf("control chars remain in title: %q", out.Title)
	}
	if PadDiscordMinLength(out.Artist) != "X " {
		t.Fatalf("expected 1-char string to be padded, got %q", PadDiscordMinLength(out.Artist))
	}
	if out.DurationMs != 0 || out.PositionMs != 0 {
		t.Fatalf("expected negative times clamped to 0")
	}
	if out.VideoID != "" {
		t.Fatalf("expected invalid videoId cleared, got %q", out.VideoID)
	}
	if out.ArtworkURL != "" {
		t.Fatalf("expected invalid artworkUrl cleared, got %q", out.ArtworkURL)
	}
}
