package tray

import "testing"

func TestEscapeMenuTextPreservesDoubledAmpersands(t *testing.T) {
	if got := escapeMenuText("Settings & Pair Phone..."); got != "Settings && Pair Phone..." {
		t.Fatalf("expected single ampersand escaped, got %q", got)
	}
	if got := escapeMenuText("Rock && Roll"); got != "Rock &&&& Roll" {
		t.Fatalf("expected doubled ampersands preserved (escaped to &&&&), got %q", got)
	}
}

func TestIconMaskRowBytesWordAligned(t *testing.T) {
	cases := []struct {
		width int
		want  int
	}{
		{1, 2},
		{16, 2},
		{17, 4},
		{24, 4},
		{32, 4},
		{48, 6},
	}
	for _, tc := range cases {
		if got := iconMaskRowBytes(tc.width); got != tc.want {
			t.Fatalf("iconMaskRowBytes(%d) = %d, want %d", tc.width, got, tc.want)
		}
	}
}
