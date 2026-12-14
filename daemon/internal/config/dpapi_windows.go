package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"nekobeacon/daemon/internal/protocol"
)

// Build-time injectable public defaults (overridden via -ldflags in release builds).
var (
	DefaultDiscordAppID = ""
	DefaultRelayURL     = ""
)

const (
	AutostartRegPath  = `Software\Microsoft\Windows\CurrentVersion\Run`
	AutostartValueKey = "NekoBeacon"
	configMutexName   = `Local\NekoBeaconConfigMutex`
)

var (
	// ErrCorruptConfig signals that config.dat exists on disk but failed DPAPI decryption or JSON decoding.
	ErrCorruptConfig = errors.New("corrupt or unreadable config")

	discordAppIDRegex = regexp.MustCompile(`^\d{17,20}$`)
)

// ValidateRelayURL validates an optional custom relay URL.
// Empty input returns ("", nil). Non-empty values must be strict https:// URLs
// without userinfo, opaque parts, query strings, or fragments.
func ValidateRelayURL(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", nil
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] <= 0x20 || trimmed[i] == 0x7f {
			return "", errors.New("custom relay URL contains invalid whitespace or control characters")
		}
	}
	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" {
		return "", errors.New("custom relay URL must be a valid https:// URL")
	}
	if u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("custom relay URL must not include userinfo, query, or fragment")
	}
	return u.String(), nil
}

// ValidateDiscordAppID validates an optional Discord Application Client ID (17-20 digit snowflake).
func ValidateDiscordAppID(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if !discordAppIDRegex.MatchString(trimmed) {
		return "", errors.New("Discord Application ID must be 17 to 20 digits")
	}
	return trimmed, nil
}

// ValidateRelayAccessKey validates an optional relay access key (printable ASCII 0x21..0x7e, <= 256 chars).
func ValidateRelayAccessKey(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > 256 {
		return "", errors.New("relay access key must be at most 256 characters")
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < 0x21 || trimmed[i] > 0x7e {
			return "", errors.New("relay access key must contain only printable ASCII characters without spaces")
		}
	}
	return trimmed, nil
}

type Config struct {
	DiscordAppID          string               `json:"discordAppId,omitempty"`
	RelayURL              string               `json:"relayUrl,omitempty"`
	RelayAccessKey        string               `json:"relayAccessKey,omitempty"`
	PhonePaired           bool                 `json:"phonePaired"`
	RoomID                string               `json:"roomId,omitempty"`
	PubHash               string               `json:"pubHash,omitempty"`
	SubscriberToken       string               `json:"subscriberToken,omitempty"`
	E2EEKey               string               `json:"e2eeKey,omitempty"`
	DisplayMode           protocol.DisplayMode `json:"displayMode"`
	ExternalArtworkLookup bool                 `json:"externalArtworkLookup"`
}

func (c Config) EffectiveDiscordAppID() string {
	if s := strings.TrimSpace(c.DiscordAppID); s != "" {
		return s
	}
	return strings.TrimSpace(DefaultDiscordAppID)
}

func (c Config) EffectiveRelayURL() string {
	if s := strings.TrimRight(strings.TrimSpace(c.RelayURL), "/"); s != "" {
		return s
	}
	return strings.TrimRight(strings.TrimSpace(DefaultRelayURL), "/")
}

func (c Config) HasCompleteRelayPairing() bool {
	return c.PhonePaired &&
		c.EffectiveRelayURL() != "" &&
		c.RoomID != "" &&
		c.PubHash != "" &&
		c.SubscriberToken != "" &&
		c.E2EEKey != ""
}

func DefaultDir() (string, error) {
	localAppData := os.Getenv("LOCALAPPDATA")
	if localAppData == "" {
		var err error
		localAppData, err = os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("resolve app data dir: %w", err)
		}
	}
	return filepath.Join(localAppData, "NekoBeacon"), nil
}

func DefaultConfigPath() (string, error) {
	dir, err := DefaultDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.dat"), nil
}

func ProtectDPAPI(plain []byte) ([]byte, error) {
	if len(plain) == 0 {
		return nil, fmt.Errorf("cannot protect empty payload")
	}
	inBlob := windows.DataBlob{
		Size: uint32(len(plain)),
		Data: &plain[0],
	}
	var outBlob windows.DataBlob
	if err := windows.CryptProtectData(&inBlob, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &outBlob); err != nil {
		return nil, fmt.Errorf("CryptProtectData: %w", err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.Data)))

	out := make([]byte, outBlob.Size)
	copy(out, unsafe.Slice(outBlob.Data, outBlob.Size))
	return out, nil
}

func UnprotectDPAPI(ciphertext []byte) ([]byte, error) {
	if len(ciphertext) == 0 {
		return nil, fmt.Errorf("empty DPAPI blob")
	}
	inBlob := windows.DataBlob{
		Size: uint32(len(ciphertext)),
		Data: &ciphertext[0],
	}
	var outBlob windows.DataBlob
	if err := windows.CryptUnprotectData(&inBlob, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &outBlob); err != nil {
		return nil, fmt.Errorf("CryptUnprotectData: %w", err)
	}
	rawOut := unsafe.Slice(outBlob.Data, outBlob.Size)
	defer func() {
		clear(rawOut)
		_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.Data)))
	}()

	out := make([]byte, outBlob.Size)
	copy(out, rawOut)
	return out, nil
}

func SaveConfig(path string, cfg Config) error {
	if !cfg.DisplayMode.Valid() {
		cfg.DisplayMode = protocol.DisplayModeArtist
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	defer clear(raw)

	protected, err := ProtectDPAPI(raw)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("mkdir config dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(protected); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("close temp config: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("replace config: %w", err)
	}
	return nil
}

func LoadConfig(path string) (Config, error) {
	protected, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	plain, err := UnprotectDPAPI(protected)
	if err != nil {
		return Config{}, fmt.Errorf("%w: %v", ErrCorruptConfig, err)
	}
	defer clear(plain)

	var cfg Config
	if err := json.Unmarshal(plain, &cfg); err != nil {
		return Config{}, fmt.Errorf("%w: unmarshal config: %v", ErrCorruptConfig, err)
	}
	if !cfg.DisplayMode.Valid() {
		cfg.DisplayMode = protocol.DisplayModeArtist
	}
	return cfg, nil
}

func withConfigMutex(fn func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	namePtr, err := windows.UTF16PtrFromString(configMutexName)
	if err != nil {
		return fmt.Errorf("config mutex name: %w", err)
	}
	h, err := windows.CreateMutex(nil, false, namePtr)
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return fmt.Errorf("create config mutex: %w", err)
	}
	defer windows.CloseHandle(h)

	event, err := windows.WaitForSingleObject(h, 10000)
	if err != nil {
		return fmt.Errorf("wait config mutex: %w", err)
	}
	if event != windows.WAIT_OBJECT_0 && event != windows.WAIT_ABANDONED {
		return fmt.Errorf("acquire config mutex timed out (status=%d)", event)
	}
	defer windows.ReleaseMutex(h)

	return fn()
}

func ensureInitializedUnlocked(path string) (cfg Config, created bool, err error) {
	loaded, err := LoadConfig(path)
	if err == nil {
		return loaded, false, nil
	}
	if errors.Is(err, ErrCorruptConfig) {
		bakPath := path + ".bak"
		_ = os.Remove(bakPath)
		if renameErr := os.Rename(path, bakPath); renameErr != nil {
			// Best-effort copy fallback before removing unreadable file.
			if raw, readErr := os.ReadFile(path); readErr == nil {
				_ = os.WriteFile(bakPath, raw, 0o600)
			}
			_ = os.Remove(path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Config{}, false, err
	}
	initial := Config{
		DisplayMode:           protocol.DisplayModeArtist,
		ExternalArtworkLookup: false,
		PhonePaired:           false,
	}
	if err := SaveConfig(path, initial); err != nil {
		return Config{}, false, err
	}
	return initial, true, nil
}

// EnsureInitialized loads existing config or creates a default config.dat on first run.
// If an existing config.dat fails DPAPI decryption (e.g. migrated Windows profile or corruption),
// it is backed up to config.dat.bak and cleanly re-initialized with defaults.
func EnsureInitialized(path string) (cfg Config, created bool, err error) {
	err = withConfigMutex(func() error {
		var initErr error
		cfg, created, initErr = ensureInitializedUnlocked(path)
		return initErr
	})
	return cfg, created, err
}

func UpdateConfig(path string, mutate func(*Config)) (Config, error) {
	var updated Config
	err := withConfigMutex(func() error {
		cfg, _, err := ensureInitializedUnlocked(path)
		if err != nil {
			return err
		}
		mutate(&cfg)
		if err := SaveConfig(path, cfg); err != nil {
			return err
		}
		updated = cfg
		return nil
	})
	if err != nil {
		return Config{}, err
	}
	return updated, nil
}

func AutostartEnabled() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, AutostartRegPath, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	val, _, err := k.GetStringValue(AutostartValueKey)
	return err == nil && strings.TrimSpace(val) != ""
}

func SetAutostart(enabled bool, exePath string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, AutostartRegPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open Run key: %w", err)
	}
	defer k.Close()

	if !enabled {
		if err := k.DeleteValue(AutostartValueKey); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return err
		}
		return nil
	}
	if strings.TrimSpace(exePath) == "" {
		var err error
		exePath, err = os.Executable()
		if err != nil {
			return err
		}
	}
	return k.SetStringValue(AutostartValueKey, `"`+exePath+`"`)
}
