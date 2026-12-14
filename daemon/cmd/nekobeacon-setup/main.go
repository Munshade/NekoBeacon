package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/sys/windows/registry"

	"nekobeacon/daemon/internal/config"
)

// Build-time injectable official store Extension IDs (overridden via -ldflags in release builds).
var (
	DefaultChromeStoreID  = ""
	DefaultFirefoxAddonID = "nekobeacon@munshade.github.io"
)

const (
	nativeHostName = "com.nekobeacon.host"
	braveRegPath   = `Software\BraveSoftware\Brave-Browser\NativeMessagingHosts\` + nativeHostName
	chromeRegPath  = `Software\Google\Chrome\NativeMessagingHosts\` + nativeHostName
	edgeRegPath    = `Software\Microsoft\Edge\NativeMessagingHosts\` + nativeHostName
	chromiumReg    = `Software\Chromium\NativeMessagingHosts\` + nativeHostName
	firefoxRegPath = `Software\Mozilla\NativeMessagingHosts\` + nativeHostName
)

var (
	extIDRegex          = regexp.MustCompile(`^[a-p]{32}$`)
	chromeOriginRegex   = regexp.MustCompile(`^chrome-extension://([a-p]{32})/$`)
	firefoxEmailIDRegex = regexp.MustCompile(`^[a-zA-Z0-9._-]+@[a-zA-Z0-9._-]+$`)
	firefoxGUIDRegex    = regexp.MustCompile(`^\{[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\}$`)
)

func isValidFirefoxAddonID(id string) bool {
	return len(id) > 0 && len(id) <= 80 && (firefoxEmailIDRegex.MatchString(id) || firefoxGUIDRegex.MatchString(id))
}

func exeDir() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Dir(exe), nil
}

func readExistingChromiumOrigins(manifestPath string) []string {
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil
	}
	var existing struct {
		AllowedOrigins []string `json:"allowed_origins"`
	}
	if err := json.Unmarshal(raw, &existing); err != nil {
		return nil
	}
	return existing.AllowedOrigins
}

func mergeChromiumOrigins(existingOrigins []string, newExtIDs []string) ([]string, error) {
	var origins []string
	seen := make(map[string]struct{})

	for _, origin := range existingOrigins {
		trimmed := strings.TrimSpace(origin)
		if m := chromeOriginRegex.FindStringSubmatch(trimmed); len(m) == 2 {
			id := m[1]
			if _, dup := seen[id]; !dup {
				seen[id] = struct{}{}
				origins = append(origins, "chrome-extension://"+id+"/")
			}
		}
	}

	for _, raw := range newExtIDs {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if !extIDRegex.MatchString(id) {
			return nil, fmt.Errorf("invalid Chromium extension ID %q (expected 32 lowercase letters a-p)", id)
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		origins = append(origins, "chrome-extension://"+id+"/")
	}

	if len(origins) == 0 {
		return nil, fmt.Errorf("no valid Chromium extension ID provided")
	}
	return origins, nil
}

func registerChromium(extIDs []string) error {
	dir, err := exeDir()
	if err != nil {
		return fmt.Errorf("resolve executable dir: %w", err)
	}
	nmHostPath := filepath.Join(dir, "nekobeacon-nm-host.exe")
	if _, err := os.Stat(nmHostPath); err != nil {
		return fmt.Errorf("missing %s: %w", nmHostPath, err)
	}

	appDir, err := config.DefaultDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(appDir, 0o700); err != nil {
		return err
	}

	manifestPath := filepath.Join(appDir, nativeHostName+".json")
	existingOrigins := readExistingChromiumOrigins(manifestPath)
	origins, err := mergeChromiumOrigins(existingOrigins, extIDs)
	if err != nil {
		return err
	}

	manifest := map[string]any{
		"name":            nativeHostName,
		"description":     "NekoBeacon Native Messaging Bridge",
		"path":            nmHostPath,
		"type":            "stdio",
		"allowed_origins": origins,
	}
	raw, _ := json.MarshalIndent(manifest, "", "  ")
	if err := os.WriteFile(manifestPath, raw, 0o600); err != nil {
		return fmt.Errorf("write chromium native host manifest: %w", err)
	}

	for _, regPath := range []string{chromeRegPath, braveRegPath, edgeRegPath, chromiumReg} {
		k, _, err := registry.CreateKey(registry.CURRENT_USER, regPath, registry.SET_VALUE)
		if err != nil {
			return fmt.Errorf("create registry key HKCU\\%s: %w", regPath, err)
		}
		setErr := k.SetStringValue("", manifestPath)
		_ = k.Close()
		if setErr != nil {
			return fmt.Errorf("set registry value HKCU\\%s: %w", regPath, setErr)
		}
	}
	fmt.Printf("Registered Chromium Native Messaging host (%d origin(s)) -> %s\n", len(origins), manifestPath)
	return nil
}

func readExistingFirefoxExtensions(manifestPath string) []string {
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil
	}
	var existing struct {
		AllowedExtensions []string `json:"allowed_extensions"`
	}
	if err := json.Unmarshal(raw, &existing); err != nil {
		return nil
	}
	return existing.AllowedExtensions
}

func mergeFirefoxExtensions(existingIDs []string, newIDs []string) ([]string, error) {
	var ids []string
	seen := make(map[string]struct{})

	for _, raw := range existingIDs {
		trimmed := strings.TrimSpace(raw)
		if isValidFirefoxAddonID(trimmed) {
			if _, dup := seen[trimmed]; !dup {
				seen[trimmed] = struct{}{}
				ids = append(ids, trimmed)
			}
		}
	}

	for _, raw := range newIDs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if !isValidFirefoxAddonID(trimmed) {
			return nil, fmt.Errorf("invalid Firefox/Zen add-on ID %q", trimmed)
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		ids = append(ids, trimmed)
	}

	if len(ids) == 0 {
		return nil, fmt.Errorf("no valid Firefox/Zen add-on ID provided")
	}
	return ids, nil
}

func registerFirefox(extID string) error {
	id := strings.TrimSpace(extID)
	if id == "" || strings.EqualFold(id, "default") {
		id = DefaultFirefoxAddonID
	}
	if !isValidFirefoxAddonID(id) {
		return fmt.Errorf("invalid Firefox/Zen add-on ID %q", id)
	}

	dir, err := exeDir()
	if err != nil {
		return err
	}
	nmHostPath := filepath.Join(dir, "nekobeacon-nm-host.exe")
	if _, err := os.Stat(nmHostPath); err != nil {
		return fmt.Errorf("missing %s: %w", nmHostPath, err)
	}
	appDir, err := config.DefaultDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(appDir, 0o700); err != nil {
		return err
	}

	manifestPath := filepath.Join(appDir, nativeHostName+".firefox.json")
	existingIDs := readExistingFirefoxExtensions(manifestPath)
	allowedIDs, err := mergeFirefoxExtensions(existingIDs, []string{id})
	if err != nil {
		return err
	}

	manifest := map[string]any{
		"name":               nativeHostName,
		"description":        "NekoBeacon Native Messaging Bridge",
		"path":               nmHostPath,
		"type":               "stdio",
		"allowed_extensions": allowedIDs,
	}
	raw, _ := json.MarshalIndent(manifest, "", "  ")
	if err := os.WriteFile(manifestPath, raw, 0o600); err != nil {
		return fmt.Errorf("write firefox native host manifest: %w", err)
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, firefoxRegPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("create registry key HKCU\\%s: %w", firefoxRegPath, err)
	}
	setErr := k.SetStringValue("", manifestPath)
	_ = k.Close()
	if setErr != nil {
		return fmt.Errorf("set registry value HKCU\\%s: %w", firefoxRegPath, setErr)
	}
	fmt.Printf("Registered Firefox / Zen Native Messaging host (%d add-on ID(s)) -> %s\n", len(allowedIDs), manifestPath)
	return nil
}

func unregisterAll() {
	for _, regPath := range []string{chromeRegPath, braveRegPath, edgeRegPath, chromiumReg, firefoxRegPath} {
		_ = registry.DeleteKey(registry.CURRENT_USER, regPath)
	}
	if appDir, err := config.DefaultDir(); err == nil {
		_ = os.Remove(filepath.Join(appDir, nativeHostName+".json"))
		_ = os.Remove(filepath.Join(appDir, nativeHostName+".firefox.json"))
	}
	fmt.Println("Removed all NekoBeacon Native Messaging host registrations.")
}

func main() {
	registerAllFlag := flag.Bool("register-all", false, "Register Native Messaging for Firefox/Zen and built-in Chromium store ID (if set)")
	registerChromiumFlag := flag.String("register-chromium", "", "Register Chromium (Chrome/Brave/Edge) Native Messaging host for comma-separated 32-char extension ID(s)")
	registerFirefoxFlag := flag.String("register-firefox", "", "Register Firefox/Zen Native Messaging host for add-on ID (or 'default')")
	unregisterAllFlag := flag.Bool("unregister-all", false, "Remove all browser Native Messaging registrations")
	autostartFlag := flag.String("autostart", "", "Configure Windows startup (on|off)")
	setDiscordAppID := flag.String("set-discord-app-id", "", "Set custom Discord Application Client ID (17-20 digits)")
	setRelayURL := flag.String("set-relay-url", "", "Set custom Cloudflare relay URL (strict https://)")
	checkConfigFlag := flag.Bool("check-config", false, "Print non-secret config status")
	flag.Parse()

	cfgPath, err := config.DefaultConfigPath()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	didWork := false

	if *registerAllFlag {
		didWork = true
		if err := registerFirefox(DefaultFirefoxAddonID); err != nil {
			fmt.Fprintf(os.Stderr, "register firefox: %v\n", err)
			os.Exit(1)
		}
		if DefaultChromeStoreID != "" {
			if err := registerChromium([]string{DefaultChromeStoreID}); err != nil {
				fmt.Fprintf(os.Stderr, "register chromium: %v\n", err)
				os.Exit(1)
			}
		}
	}

	if *registerChromiumFlag != "" {
		didWork = true
		ids := strings.Split(*registerChromiumFlag, ",")
		if DefaultChromeStoreID != "" {
			ids = append(ids, DefaultChromeStoreID)
		}
		if err := registerChromium(ids); err != nil {
			fmt.Fprintf(os.Stderr, "register chromium: %v\n", err)
			os.Exit(1)
		}
	}

	if *registerFirefoxFlag != "" {
		didWork = true
		if err := registerFirefox(*registerFirefoxFlag); err != nil {
			fmt.Fprintf(os.Stderr, "register firefox: %v\n", err)
			os.Exit(1)
		}
	}

	if *unregisterAllFlag {
		didWork = true
		unregisterAll()
	}

	if *autostartFlag != "" {
		didWork = true
		dir, err := exeDir()
		if err != nil {
			fmt.Fprintf(os.Stderr, "resolve executable dir: %v\n", err)
			os.Exit(1)
		}
		daemonPath := filepath.Join(dir, "nekobeacon.exe")
		switch strings.ToLower(strings.TrimSpace(*autostartFlag)) {
		case "on":
			if err := config.SetAutostart(true, daemonPath); err != nil {
				fmt.Fprintf(os.Stderr, "enable autostart: %v\n", err)
				os.Exit(1)
			}
			fmt.Printf("Enabled Windows startup for %s\n", daemonPath)
		case "off":
			if err := config.SetAutostart(false, ""); err != nil {
				fmt.Fprintf(os.Stderr, "disable autostart: %v\n", err)
				os.Exit(1)
			}
			fmt.Println("Disabled Windows startup.")
		default:
			fmt.Fprintf(os.Stderr, "invalid --autostart value %q (use on or off)\n", *autostartFlag)
			os.Exit(1)
		}
	}

	if *setDiscordAppID != "" || *setRelayURL != "" {
		didWork = true
		var validatedAppID, validatedRelayURL string
		if *setDiscordAppID != "" {
			validatedAppID, err = config.ValidateDiscordAppID(*setDiscordAppID)
			if err != nil {
				fmt.Fprintf(os.Stderr, "invalid --set-discord-app-id: %v\n", err)
				os.Exit(1)
			}
		}
		if *setRelayURL != "" {
			validatedRelayURL, err = config.ValidateRelayURL(*setRelayURL)
			if err != nil {
				fmt.Fprintf(os.Stderr, "invalid --set-relay-url: %v\n", err)
				os.Exit(1)
			}
		}

		_, err := config.UpdateConfig(cfgPath, func(c *config.Config) {
			if *setDiscordAppID != "" {
				c.DiscordAppID = validatedAppID
			}
			if *setRelayURL != "" {
				c.RelayURL = validatedRelayURL
			}
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "update config: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("Updated config successfully.")
	}

	if *checkConfigFlag {
		didWork = true
		cfg, _, err := config.EnsureInitialized(cfgPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "load config: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("effectiveRelayUrl=%s phonePaired=%v hasEffectiveDiscordAppId=%v autostart=%v\n",
			cfg.EffectiveRelayURL(), cfg.PhonePaired, cfg.EffectiveDiscordAppID() != "", config.AutostartEnabled())
	}

	if !didWork {
		flag.Usage()
	}
}
