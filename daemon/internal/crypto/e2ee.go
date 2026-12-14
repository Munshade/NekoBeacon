package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"nekobeacon/daemon/internal/protocol"
)

const (
	KeySize   = 32
	NonceSize = 12

	PairingScheme = "nekobeacon"
	AADPrefixV2   = "nekobeacon:v2:"
)

var base64URL43Regex = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

type RoomCredentials struct {
	RoomID   string
	PubToken string
	PubHash  string
	SubToken string
	SubHash  string
	E2EEKey  string
}

type PairingPayload struct {
	RelayURL       string
	RoomID         string
	PubToken       string
	SubHash        string
	E2EEKey        string
	RelayAccessKey string
}

func IsValidBase64URL43(s string) bool {
	return base64URL43Regex.MatchString(s)
}

func randomBase64URL32() (string, error) {
	b := make([]byte, KeySize)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func sha256Base64URL(input string) string {
	sum := sha256.Sum256([]byte(input))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func DerivePubHash(pubToken string) string {
	return sha256Base64URL("pub:" + pubToken)
}

func DeriveSubHash(subToken string) string {
	return sha256Base64URL("sub:" + subToken)
}

func DeriveRoomID(pubHash, subHash string) string {
	return sha256Base64URL("room:v2:" + pubHash + ":" + subHash)
}

func GenerateRoomCredentials() (RoomCredentials, error) {
	pubToken, err := randomBase64URL32()
	if err != nil {
		return RoomCredentials{}, fmt.Errorf("generate pubToken: %w", err)
	}
	subToken, err := randomBase64URL32()
	if err != nil {
		return RoomCredentials{}, fmt.Errorf("generate subToken: %w", err)
	}
	e2eeKey, err := randomBase64URL32()
	if err != nil {
		return RoomCredentials{}, fmt.Errorf("generate e2eeKey: %w", err)
	}
	pubHash := DerivePubHash(pubToken)
	subHash := DeriveSubHash(subToken)
	roomID := DeriveRoomID(pubHash, subHash)
	return RoomCredentials{
		RoomID:   roomID,
		PubToken: pubToken,
		PubHash:  pubHash,
		SubToken: subToken,
		SubHash:  subHash,
		E2EEKey:  e2eeKey,
	}, nil
}

func AADForRoom(roomID string) []byte {
	return []byte(AADPrefixV2 + roomID)
}

// IsValidRelayAccessKey reports whether s is empty or consists solely of printable ASCII
// characters (0x21..0x7e) with length <= 256.
func IsValidRelayAccessKey(s string) bool {
	if len(s) == 0 {
		return true
	}
	if len(s) > 256 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func validateStrictHTTPSRelayURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" {
		return nil, errors.New("relayUrl must be a valid https URL")
	}
	if u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("relayUrl must not contain userinfo, opaque data, query, or fragment")
	}
	return u, nil
}

func BuildPairingURI(p PairingPayload) (string, error) {
	u, err := validateStrictHTTPSRelayURL(p.RelayURL)
	if err != nil {
		return "", err
	}
	if !IsValidBase64URL43(p.RoomID) || !IsValidBase64URL43(p.PubToken) ||
		!IsValidBase64URL43(p.SubHash) || !IsValidBase64URL43(p.E2EEKey) {
		return "", errors.New("invalid room pairing credentials")
	}
	if DeriveRoomID(DerivePubHash(p.PubToken), p.SubHash) != p.RoomID {
		return "", errors.New("pairing roomId checksum mismatch")
	}
	if _, err := DecodeKeyBase64URL(p.E2EEKey); err != nil {
		return "", err
	}
	if p.RelayAccessKey != "" && !IsValidRelayAccessKey(p.RelayAccessKey) {
		return "", errors.New("invalid relayAccessKey")
	}
	q := url.Values{}
	q.Set("v", "2")
	q.Set("r", u.String())
	q.Set("id", p.RoomID)
	q.Set("p", p.PubToken)
	q.Set("sh", p.SubHash)
	q.Set("k", p.E2EEKey)
	if p.RelayAccessKey != "" {
		q.Set("ak", p.RelayAccessKey)
	}
	return PairingScheme + "://pair?" + q.Encode(), nil
}

func ParsePairingURI(raw string) (PairingPayload, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return PairingPayload{}, fmt.Errorf("parse pairing URI: %w", err)
	}
	if parsed.Scheme != PairingScheme || parsed.Host != "pair" || parsed.User != nil || parsed.Opaque != "" || parsed.Fragment != "" {
		return PairingPayload{}, errors.New("unsupported pairing URI scheme")
	}
	q := parsed.Query()
	if q.Get("v") != "2" {
		return PairingPayload{}, errors.New("unsupported pairing version")
	}
	ru, err := validateStrictHTTPSRelayURL(q.Get("r"))
	if err != nil {
		return PairingPayload{}, errors.New("relayUrl must be https without userinfo, query, or fragment")
	}
	roomID := q.Get("id")
	pubToken := q.Get("p")
	subHash := q.Get("sh")
	e2eeKey := q.Get("k")
	if !IsValidBase64URL43(roomID) || !IsValidBase64URL43(pubToken) ||
		!IsValidBase64URL43(subHash) || !IsValidBase64URL43(e2eeKey) {
		return PairingPayload{}, errors.New("malformed pairing credential fields")
	}
	if DeriveRoomID(DerivePubHash(pubToken), subHash) != roomID {
		return PairingPayload{}, errors.New("pairing roomId checksum mismatch")
	}
	if _, err := DecodeKeyBase64URL(e2eeKey); err != nil {
		return PairingPayload{}, err
	}
	ak := q.Get("ak")
	if ak != "" && !IsValidRelayAccessKey(ak) {
		return PairingPayload{}, errors.New("invalid relayAccessKey")
	}
	return PairingPayload{
		RelayURL:       ru.String(),
		RoomID:         roomID,
		PubToken:       pubToken,
		SubHash:        subHash,
		E2EEKey:        e2eeKey,
		RelayAccessKey: ak,
	}, nil
}

func DecodeKeyBase64URL(encoded string) ([]byte, error) {
	key, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("decode key: %w", err)
	}
	if len(key) != KeySize {
		return nil, fmt.Errorf("invalid key size: got %d, want %d", len(key), KeySize)
	}
	return key, nil
}

func EncryptEnvelopeForRoom(key []byte, roomID string, plaintext []byte, ttlSec int) (protocol.WireEnvelope, error) {
	nonce := make([]byte, NonceSize)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return protocol.WireEnvelope{}, fmt.Errorf("generate nonce: %w", err)
	}
	return EncryptEnvelopeWithNonce(key, roomID, nonce, plaintext, ttlSec)
}

func EncryptEnvelopeWithNonce(key []byte, roomID string, nonce []byte, plaintext []byte, ttlSec int) (protocol.WireEnvelope, error) {
	if len(key) != KeySize {
		return protocol.WireEnvelope{}, fmt.Errorf("invalid key size: %d", len(key))
	}
	if !IsValidBase64URL43(roomID) {
		return protocol.WireEnvelope{}, errors.New("invalid roomId")
	}
	if len(nonce) != NonceSize {
		return protocol.WireEnvelope{}, fmt.Errorf("invalid nonce size: %d", len(nonce))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return protocol.WireEnvelope{}, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return protocol.WireEnvelope{}, err
	}
	sealed := gcm.Seal(nil, nonce, plaintext, AADForRoom(roomID))
	return protocol.WireEnvelope{
		V:          protocol.ProtocolVersion,
		Nonce:      base64.RawURLEncoding.EncodeToString(nonce),
		Ciphertext: base64.RawURLEncoding.EncodeToString(sealed),
		TTLSec:     ttlSec,
	}, nil
}

func DecryptEnvelopeForRoom(key []byte, roomID string, env protocol.WireEnvelope) ([]byte, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("invalid key size: %d", len(key))
	}
	if !IsValidBase64URL43(roomID) {
		return nil, errors.New("invalid roomId")
	}
	if env.V != protocol.ProtocolVersion {
		return nil, fmt.Errorf("unsupported envelope version: %d", env.V)
	}
	nonce, err := base64.RawURLEncoding.Strict().DecodeString(env.Nonce)
	if err != nil || len(nonce) != NonceSize {
		return nil, errors.New("invalid nonce")
	}
	ciphertext, err := base64.RawURLEncoding.Strict().DecodeString(env.Ciphertext)
	if err != nil {
		return nil, errors.New("invalid ciphertext encoding")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(ciphertext) < gcm.Overhead() {
		return nil, errors.New("ciphertext shorter than GCM tag")
	}
	plaintext, err := gcm.Open(nil, nonce, ciphertext, AADForRoom(roomID))
	if err != nil {
		return nil, fmt.Errorf("decrypt envelope: %w", err)
	}
	return plaintext, nil
}

type ReplayGuard struct {
	mu            sync.Mutex
	maxSkewPast   time.Duration
	maxSkewFuture time.Duration
	maxBootIDs    int
	lastByBoot    map[string]uint64
	order         []string
}

func NewReplayGuard(maxSkewPast, maxSkewFuture time.Duration) *ReplayGuard {
	return &ReplayGuard{
		maxSkewPast:   maxSkewPast,
		maxSkewFuture: maxSkewFuture,
		maxBootIDs:    64,
		lastByBoot:    make(map[string]uint64),
	}
}

func (g *ReplayGuard) Check(bootID string, seq uint64, sentAtMs int64, now time.Time) error {
	if bootID == "" {
		return errors.New("empty bootId")
	}
	if seq == 0 {
		return errors.New("seq must be positive")
	}
	sentAt := time.UnixMilli(sentAtMs)
	if now.Sub(sentAt) > g.maxSkewPast {
		return errors.New("stale packet timestamp")
	}
	if sentAt.Sub(now) > g.maxSkewFuture {
		return errors.New("future packet timestamp")
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if lastSeq, ok := g.lastByBoot[bootID]; ok {
		if seq <= lastSeq {
			return fmt.Errorf("replayed or out-of-order seq %d <= %d", seq, lastSeq)
		}
		g.lastByBoot[bootID] = seq
		return nil
	}

	if len(g.order) >= g.maxBootIDs {
		evict := g.order[0]
		g.order = g.order[1:]
		delete(g.lastByBoot, evict)
	}
	g.order = append(g.order, bootID)
	g.lastByBoot[bootID] = seq
	return nil
}
