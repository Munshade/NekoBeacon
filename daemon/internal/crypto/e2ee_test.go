package crypto

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

func TestRoomDerivationAndPairingURI(t *testing.T) {
	creds, err := GenerateRoomCredentials()
	if err != nil {
		t.Fatalf("GenerateRoomCredentials: %v", err)
	}
	if !IsValidBase64URL43(creds.RoomID) || !IsValidBase64URL43(creds.PubToken) ||
		!IsValidBase64URL43(creds.PubHash) || !IsValidBase64URL43(creds.SubToken) ||
		!IsValidBase64URL43(creds.SubHash) || !IsValidBase64URL43(creds.E2EEKey) {
		t.Fatalf("expected all 43-char base64url credentials: %+v", creds)
	}
	if DeriveRoomID(DerivePubHash(creds.PubToken), DeriveSubHash(creds.SubToken)) != creds.RoomID {
		t.Fatalf("roomId derivation mismatch")
	}

	uri, err := BuildPairingURI(PairingPayload{
		RelayURL:       "https://nekobeacon-relay.example.workers.dev/",
		RoomID:         creds.RoomID,
		PubToken:       creds.PubToken,
		SubHash:        creds.SubHash,
		E2EEKey:        creds.E2EEKey,
		RelayAccessKey: "optional-key",
	})
	if err != nil {
		t.Fatalf("BuildPairingURI: %v", err)
	}
	parsed, err := ParsePairingURI(uri)
	if err != nil {
		t.Fatalf("ParsePairingURI: %v", err)
	}
	if parsed.RelayURL != "https://nekobeacon-relay.example.workers.dev" ||
		parsed.RoomID != creds.RoomID ||
		parsed.PubToken != creds.PubToken ||
		parsed.SubHash != creds.SubHash ||
		parsed.E2EEKey != creds.E2EEKey ||
		parsed.RelayAccessKey != "optional-key" {
		t.Fatalf("pairing roundtrip mismatch: %+v", parsed)
	}

	if _, err := ParsePairingURI("nekobeacon://pair?v=2&r=http://insecure.example&id=" + creds.RoomID + "&p=" + creds.PubToken + "&sh=" + creds.SubHash + "&k=" + creds.E2EEKey); err == nil {
		t.Fatalf("expected non-https relayUrl to be rejected")
	}

	// Reject roomId checksum mismatch in BuildPairingURI.
	if _, err := BuildPairingURI(PairingPayload{
		RelayURL: "https://relay.example.com",
		RoomID:   "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		PubToken: creds.PubToken,
		SubHash:  creds.SubHash,
		E2EEKey:  creds.E2EEKey,
	}); err == nil {
		t.Fatalf("expected BuildPairingURI to reject roomId checksum mismatch")
	}

	// Reject userinfo, opaque, query, fragment in relayUrl for BuildPairingURI & ParsePairingURI.
	for _, badRelay := range []string{
		"https://user:pass@relay.example.com",
		"https:opaque.example.com",
		"https://relay.example.com?a=1",
		"https://relay.example.com#frag",
	} {
		if _, err := BuildPairingURI(PairingPayload{
			RelayURL: badRelay,
			RoomID:   creds.RoomID,
			PubToken: creds.PubToken,
			SubHash:  creds.SubHash,
			E2EEKey:  creds.E2EEKey,
		}); err == nil {
			t.Fatalf("expected BuildPairingURI to reject relayUrl %q", badRelay)
		}
		badURI := "nekobeacon://pair?v=2&r=" + badRelay + "&id=" + creds.RoomID + "&p=" + creds.PubToken + "&sh=" + creds.SubHash + "&k=" + creds.E2EEKey
		if _, err := ParsePairingURI(badURI); err == nil {
			t.Fatalf("expected ParsePairingURI to reject relayUrl %q", badRelay)
		}
	}

	// Reject invalid RelayAccessKey values.
	for _, badAK := range []string{
		"has space",
		"has\ttab",
		"bad\x7fchar",
		strings.Repeat("x", 257),
	} {
		if _, err := BuildPairingURI(PairingPayload{
			RelayURL:       "https://relay.example.com",
			RoomID:         creds.RoomID,
			PubToken:       creds.PubToken,
			SubHash:        creds.SubHash,
			E2EEKey:        creds.E2EEKey,
			RelayAccessKey: badAK,
		}); err == nil {
			t.Fatalf("expected BuildPairingURI to reject invalid RelayAccessKey %q", badAK)
		}
	}
	if _, err := ParsePairingURI(uri + "%20space"); err == nil {
		t.Fatalf("expected ParsePairingURI to reject space in ak")
	}
}

func TestDecodeKeyBase64URLStrict(t *testing.T) {
	// Valid canonical 32-byte key (last char '8' = 60 = 0b111100, trailing 2 bits are 00).
	if _, err := DecodeKeyBase64URL("AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"); err != nil {
		t.Fatalf("expected valid canonical key to decode: %v", err)
	}
	// Non-canonical trailing bits (last char '9' = 61 = 0b111101, trailing bit non-zero).
	if _, err := DecodeKeyBase64URL("AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh9"); err == nil {
		t.Fatalf("expected non-canonical base64url key to be rejected by Strict()")
	}
}

func TestE2EERoomBoundRoundTripAndTamperRejection(t *testing.T) {
	key, err := DecodeKeyBase64URL("AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8")
	if err != nil {
		t.Fatalf("DecodeKeyBase64URL: %v", err)
	}
	nonce, err := base64.RawURLEncoding.DecodeString("oaKjpKWmp6ipqqus")
	if err != nil {
		t.Fatalf("decode nonce: %v", err)
	}
	roomA := DeriveRoomID(DerivePubHash("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"), DeriveSubHash("BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"))
	roomB := DeriveRoomID(DerivePubHash("CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC"), DeriveSubHash("DDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDD"))

	plain := []byte(`{"v":1,"source":"android","bootId":"11111111-2222-4333-8444-555555555555","seq":1,"sentAtMs":1795700000000,"status":"playing","title":"Test Track","artist":"Test Artist","album":"Test Album","durationMs":200000,"positionMs":15000,"videoId":"dQw4w9WgXcQ","artworkUrl":"https://lh3.googleusercontent.com/test"}`)

	env, err := EncryptEnvelopeWithNonce(key, roomA, nonce, plain, 300)
	if err != nil {
		t.Fatalf("EncryptEnvelopeWithNonce: %v", err)
	}
	dec, err := DecryptEnvelopeForRoom(key, roomA, env)
	if err != nil {
		t.Fatalf("DecryptEnvelopeForRoom: %v", err)
	}
	if string(dec) != string(plain) {
		t.Fatalf("decrypted mismatch: got %q", dec)
	}

	// Cross-room replay must fail GCM AAD check.
	if _, err := DecryptEnvelopeForRoom(key, roomB, env); err == nil {
		t.Fatalf("expected wrong roomId AAD decryption to fail")
	}

	// Tampered ciphertext must fail.
	tampered := env
	tampered.Ciphertext = "A" + env.Ciphertext[1:]
	if _, err := DecryptEnvelopeForRoom(key, roomA, tampered); err == nil {
		t.Fatalf("expected tampered ciphertext to fail")
	}
}

func TestReplayGuard(t *testing.T) {
	g := NewReplayGuard(90*time.Second, 30*time.Second)
	now := time.UnixMilli(1795700000000)

	if err := g.Check("boot-1", 1, now.UnixMilli(), now); err != nil {
		t.Fatalf("seq 1 failed: %v", err)
	}
	if err := g.Check("boot-1", 1, now.UnixMilli(), now); err == nil {
		t.Fatalf("duplicate seq 1 must fail")
	}
	if err := g.Check("boot-1", 2, now.Add(-120*time.Second).UnixMilli(), now); err == nil {
		t.Fatalf("stale timestamp must fail")
	}
	if err := g.Check("boot-1", 2, now.Add(45*time.Second).UnixMilli(), now); err == nil {
		t.Fatalf("future timestamp must fail")
	}
	if err := g.Check("boot-1", 2, now.UnixMilli(), now); err != nil {
		t.Fatalf("seq 2 failed: %v", err)
	}
}
