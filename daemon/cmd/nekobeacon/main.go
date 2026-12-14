package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"nekobeacon/daemon/internal/arbiter"
	"nekobeacon/daemon/internal/artwork"
	"nekobeacon/daemon/internal/bridge"
	"nekobeacon/daemon/internal/config"
	"nekobeacon/daemon/internal/crypto"
	"nekobeacon/daemon/internal/discord"
	"nekobeacon/daemon/internal/protocol"
	"nekobeacon/daemon/internal/relay"
	"nekobeacon/daemon/internal/tray"
	"nekobeacon/daemon/internal/webui"
)

const singleInstanceMutexName = `Local\NekoBeaconDaemonMutex`

var (
	user32           = windows.NewLazySystemDLL("user32.dll")
	shell32          = windows.NewLazySystemDLL("shell32.dll")
	procMessageBox   = user32.NewProc("MessageBoxW")
	procShellExecute = shell32.NewProc("ShellExecuteW")
)

func showErrorDialog(title, msg string) {
	tPtr, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return
	}
	mPtr, err := windows.UTF16PtrFromString(msg)
	if err != nil {
		return
	}
	procMessageBox.Call(0, uintptr(unsafe.Pointer(mPtr)), uintptr(unsafe.Pointer(tPtr)), 0x00000010)
}

func validateLocalSettingsURL(targetURL string) error {
	if !strings.HasPrefix(targetURL, "http://127.0.0.1:") {
		return errors.New("refusing to open non-loopback settings URL")
	}
	u, err := url.Parse(targetURL)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" {
		return errors.New("invalid loopback settings URL")
	}
	return nil
}

func openURLInBrowser(targetURL string) error {
	if err := validateLocalSettingsURL(targetURL); err != nil {
		return err
	}
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	uri, err := windows.UTF16PtrFromString(targetURL)
	if err != nil {
		return err
	}
	ret, _, callErr := procShellExecute.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(uri)), 0, 0, 1)
	if ret <= 32 {
		return fmt.Errorf("ShellExecuteW failed (code=%d): %w", ret, callErr)
	}
	return nil
}

func acquireSingleInstanceMutex() (windows.Handle, bool) {
	namePtr, err := windows.UTF16PtrFromString(singleInstanceMutexName)
	if err != nil {
		return 0, true
	}
	h, err := windows.CreateMutex(nil, false, namePtr)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) || errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
		return 0, false
	}
	if err != nil {
		return 0, true
	}
	return h, true
}

func main() {
	consoleMode := flag.Bool("console", false, "Log diagnostics to stderr")
	openSettingsOnStart := flag.Bool("settings", false, "Open Settings & Phone Pairing page on launch")
	flag.Parse()

	mutexHandle, acquired := acquireSingleInstanceMutex()
	if !acquired {
		signaled := tray.SignalExistingInstanceOpenSettings()
		if *consoleMode {
			log.Printf("NekoBeacon is already running (signaled settings=%v).", signaled)
		}
		os.Exit(0)
	}
	if mutexHandle != 0 {
		defer windows.CloseHandle(mutexHandle)
	}

	cfgPath, err := config.DefaultConfigPath()
	if err != nil {
		log.Fatalf("resolve config path: %v", err)
	}
	cfg, firstRun, err := config.EnsureInitialized(cfgPath)
	if err != nil {
		msg := fmt.Sprintf("Failed to initialize config at %s: %v", cfgPath, err)
		if *consoleMode {
			log.Fatal(msg)
		}
		showErrorDialog("NekoBeacon", msg)
		os.Exit(1)
	}

	pipeName, sddl, err := bridge.PipeNameForCurrentUser()
	if err != nil {
		log.Fatalf("resolve user pipe: %v", err)
	}

	dataDir := filepath.Dir(cfgPath)
	artResolver := artwork.NewResolver(filepath.Join(dataDir, "art-cache.json"))
	artResolver.SetExternalLookup(cfg.ExternalArtworkLookup)
	discordClient := discord.NewClient(cfg.EffectiveDiscordAppID())
	defer discordClient.Close()

	var clearDiscordOnce sync.Once
	clearDiscord := func() {
		clearDiscordOnce.Do(func() {
			_ = discordClient.ClearActivity()
		})
	}

	arb := arbiter.New()

	// cfgMu serializes all config mutations, pendingPairing transitions, and relay restarts.
	var cfgMu sync.Mutex
	currentCfg := cfg
	var pendingPairing *config.Config
	var relayCancel context.CancelFunc
	var relayGen atomic.Uint64
	var relayConnected atomic.Bool

	var relayErrMu sync.Mutex
	relayErrMsg := ""
	setRelayErr := func(msg string) {
		relayErrMu.Lock()
		relayErrMsg = msg
		relayErrMu.Unlock()
	}
	getRelayErr := func() string {
		relayErrMu.Lock()
		defer relayErrMu.Unlock()
		return relayErrMsg
	}

	var statusMu sync.Mutex
	lastStatusLine := ""

	notifyCh := make(chan struct{}, 1)
	poke := func() {
		select {
		case notifyCh <- struct{}{}:
		default:
		}
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	var webServer *webui.Server

	// Dynamic relay manager: opens zero connections unless PhonePaired == true
	// (either persisted or temporarily pending QR scan verification).
	// Caller must hold cfgMu.
	restartRelayLocked := func(c config.Config) {
		gen := relayGen.Add(1)
		if relayCancel != nil {
			relayCancel()
			relayCancel = nil
		}
		relayConnected.Store(false)
		setRelayErr("")

		if !c.HasCompleteRelayPairing() {
			arb.ClearMobile()
			poke()
			return
		}

		key, err := crypto.DecodeKeyBase64URL(c.E2EEKey)
		if err != nil {
			setRelayErr("Invalid stored encryption key — please re-pair")
			if *consoleMode {
				log.Printf("invalid E2EE key, relay disabled: %v", err)
			}
			return
		}

		expectedRoomID := c.RoomID
		rc, err := relay.NewClient(
			relay.RoomConfig{
				BaseURL:         c.EffectiveRelayURL(),
				RoomID:          c.RoomID,
				PubHash:         c.PubHash,
				SubscriberToken: c.SubscriberToken,
				E2EEKey:         key,
				RelayAccessKey:  c.RelayAccessKey,
			},
			func(state protocol.TrackState) {
				if relayGen.Load() != gen {
					return
				}
				verifiedPending := false
				cfgMu.Lock()
				if pendingPairing != nil && pendingPairing.RoomID == expectedRoomID {
					committed := *pendingPairing
					updated, updErr := config.UpdateConfig(cfgPath, func(cfg *config.Config) {
						cfg.PhonePaired = true
						cfg.RoomID = committed.RoomID
						cfg.PubHash = committed.PubHash
						cfg.SubscriberToken = committed.SubscriberToken
						cfg.E2EEKey = committed.E2EEKey
					})
					if updErr == nil {
						currentCfg = updated
						pendingPairing = nil
						verifiedPending = true
					} else if *consoleMode {
						log.Printf("commit verified pairing failed: %v", updErr)
					}
				}
				cfgMu.Unlock()

				if verifiedPending && webServer != nil {
					webServer.NotifyPhoneVerified()
				}
				if *consoleMode {
					log.Printf("mobile track: status=%s title=%q artist=%q artLen=%d",
						state.Status, state.Title, state.Artist, len(state.ArtworkURL))
				}
				arb.UpdateMobile(state, time.Now())
				poke()
			},
			func() {
				if relayGen.Load() != gen {
					return
				}
				arb.ClearMobile()
				poke()
			},
			func(connected bool, err error) {
				if relayGen.Load() != gen {
					return
				}
				relayConnected.Store(connected)
				if connected || err == nil {
					setRelayErr("")
				} else {
					var authErr *relay.AuthError
					if errors.As(err, &authErr) {
						setRelayErr(authErr.Error())
					}
				}
				if *consoleMode {
					log.Printf("relay connected=%v err=%v", connected, err)
				}
			},
		)
		clear(key)
		if err != nil {
			setRelayErr(err.Error())
			if *consoleMode {
				log.Printf("relay client disabled: %v", err)
			}
			return
		}

		rc.OnDrop = func(reason string) {
			if relayGen.Load() != gen {
				return
			}
			if *consoleMode {
				log.Printf("relay dropped packet: %s", reason)
			}
		}

		rCtx, rCancel := context.WithCancel(ctx)
		relayCancel = rCancel
		go rc.Run(rCtx)
	}

	pipeSrv := bridge.NewMultiServer(
		pipeName,
		sddl,
		func(clientID uint64, state protocol.TrackState) {
			if *consoleMode {
				log.Printf("desktop track [client=%d]: status=%s title=%q artist=%q artLen=%d videoId=%q",
					clientID, state.Status, state.Title, state.Artist, len(state.ArtworkURL), state.VideoID)
			}
			arb.UpdateDesktopClient(clientID, state, time.Now())
			poke()
		},
		func(clientID uint64) {
			if *consoleMode {
				log.Printf("desktop pipe client disconnected: client=%d", clientID)
			}
			arb.RemoveDesktopClient(clientID)
			poke()
		},
	)
	if err := pipeSrv.Start(ctx); err != nil {
		msg := fmt.Sprintf("Failed to listen on local pipe: %v", err)
		if *consoleMode {
			log.Fatal(msg)
		}
		showErrorDialog("NekoBeacon", msg)
		os.Exit(1)
	}

	webServer = webui.NewServer(webui.Hooks{
		GetStatus: func() webui.StatusSnapshot {
			cfgMu.Lock()
			c := currentCfg
			cfgMu.Unlock()
			statusMu.Lock()
			line := lastStatusLine
			statusMu.Unlock()
			return webui.StatusSnapshot{
				ActiveTrack:              line,
				Paused:                   arb.IsPausedSharing(),
				DiscordConnected:         discordClient.IsConnected(),
				PhonePaired:              c.PhonePaired,
				RelayConnected:           relayConnected.Load(),
				RelayError:               getRelayErr(),
				DisplayMode:              c.DisplayMode,
				ExternalArtwork:          c.ExternalArtworkLookup,
				Autostart:                config.AutostartEnabled(),
				HasEffectiveDiscordAppID: c.EffectiveDiscordAppID() != "",
				HasEffectiveRelayURL:     c.EffectiveRelayURL() != "",
				HasRelayAccessKey:        strings.TrimSpace(c.RelayAccessKey) != "",
				CustomRelayURL:           c.RelayURL,
				CustomDiscordAppID:       c.DiscordAppID,
			}
		},
		TogglePause: func() {
			arb.SetPausedSharing(!arb.IsPausedSharing())
			poke()
		},
		SetDisplayMode: func(mode protocol.DisplayMode) error {
			cfgMu.Lock()
			updated, err := config.UpdateConfig(cfgPath, func(c *config.Config) {
				c.DisplayMode = mode
			})
			if err != nil {
				cfgMu.Unlock()
				return err
			}
			currentCfg = updated
			cfgMu.Unlock()
			poke()
			return nil
		},
		SetExternalArt: func(enabled bool) error {
			cfgMu.Lock()
			updated, err := config.UpdateConfig(cfgPath, func(c *config.Config) {
				c.ExternalArtworkLookup = enabled
			})
			if err != nil {
				cfgMu.Unlock()
				return err
			}
			currentCfg = updated
			artResolver.SetExternalLookup(enabled)
			cfgMu.Unlock()
			poke()
			return nil
		},
		SetAutostart: func(enabled bool) error {
			exePath, err := os.Executable()
			if err != nil {
				return err
			}
			if err := config.SetAutostart(enabled, exePath); err != nil {
				return err
			}
			poke()
			return nil
		},
		StartPairing: func() (string, error) {
			creds, err := crypto.GenerateRoomCredentials()
			if err != nil {
				return "", err
			}
			cfgMu.Lock()
			defer cfgMu.Unlock()

			relayURL := currentCfg.EffectiveRelayURL()
			if relayURL == "" {
				return "", errors.New("configure a relay URL in Advanced / Self-Hosting before pairing Android")
			}
			uri, err := crypto.BuildPairingURI(crypto.PairingPayload{
				RelayURL:       relayURL,
				RoomID:         creds.RoomID,
				PubToken:       creds.PubToken,
				SubHash:        creds.SubHash,
				E2EEKey:        creds.E2EEKey,
				RelayAccessKey: currentCfg.RelayAccessKey,
			})
			if err != nil {
				return "", err
			}

			// Zero-cloud-until-verified: hold new pairing credentials strictly in memory on a
			// temporary relay session until the first valid encrypted Android frame arrives.
			pending := currentCfg
			pending.PhonePaired = true
			pending.RoomID = creds.RoomID
			pending.PubHash = creds.PubHash
			pending.SubscriberToken = creds.SubToken
			pending.E2EEKey = creds.E2EEKey
			pendingPairing = &pending
			restartRelayLocked(pending)
			return uri, nil
		},
		DismissPairing: func() {
			cfgMu.Lock()
			defer cfgMu.Unlock()
			if pendingPairing == nil {
				return
			}
			pendingPairing = nil
			if ctx.Err() != nil {
				relayGen.Add(1)
				if relayCancel != nil {
					relayCancel()
					relayCancel = nil
				}
				relayConnected.Store(false)
				return
			}
			restartRelayLocked(currentCfg)
		},
		UnpairPhone: func() error {
			cfgMu.Lock()
			defer cfgMu.Unlock()

			updated, err := config.UpdateConfig(cfgPath, func(c *config.Config) {
				c.PhonePaired = false
				c.RoomID = ""
				c.PubHash = ""
				c.SubscriberToken = ""
				c.E2EEKey = ""
			})
			if err != nil {
				return err
			}
			pendingPairing = nil
			currentCfg = updated
			restartRelayLocked(currentCfg)
			return nil
		},
		UpdateAdvanced: func(relayURL, relayAccessKey string, clearRelayAccessKey bool, discordAppID string) error {
			trimmedRelay, err := config.ValidateRelayURL(relayURL)
			if err != nil {
				return err
			}
			trimmedKey, err := config.ValidateRelayAccessKey(relayAccessKey)
			if err != nil {
				return err
			}
			trimmedAppID, err := config.ValidateDiscordAppID(discordAppID)
			if err != nil {
				return err
			}

			cfgMu.Lock()
			nextKey := currentCfg.RelayAccessKey
			if clearRelayAccessKey {
				nextKey = ""
			} else if trimmedKey != "" {
				nextKey = trimmedKey
			} else if trimmedRelay == "" {
				nextKey = ""
			}

			updated, err := config.UpdateConfig(cfgPath, func(c *config.Config) {
				c.RelayURL = trimmedRelay
				c.RelayAccessKey = nextKey
				c.DiscordAppID = trimmedAppID
			})
			if err != nil {
				cfgMu.Unlock()
				return err
			}
			currentCfg = updated
			pendingPairing = nil
			restartRelayLocked(currentCfg)
			cfgMu.Unlock()

			discordClient.SetAppID(updated.EffectiveDiscordAppID())
			poke()
			return nil
		},
	})
	defer webServer.Stop()

	openSettings := func() {
		launchURL, err := webServer.EnsureRunning()
		if err != nil {
			if *consoleMode {
				log.Printf("start webui failed: %v", err)
			}
			return
		}
		if err := openURLInBrowser(launchURL); err != nil && *consoleMode {
			log.Printf("open settings URL failed: %v", err)
		}
	}

	cfgMu.Lock()
	restartRelayLocked(currentCfg)
	cfgMu.Unlock()

	var trayApp *tray.Tray
	updateTray := func(active *protocol.TrackState) {
		cfgMu.Lock()
		mode := currentCfg.DisplayMode
		extArt := currentCfg.ExternalArtworkLookup
		cfgMu.Unlock()

		statusLine := ""
		if active != nil {
			prefix := "PC"
			if active.Source == protocol.SourceAndroid {
				prefix = "Phone"
			}
			statusLine = fmt.Sprintf("[%s] %s - %s", prefix, active.Artist, active.Title)
		}
		statusMu.Lock()
		lastStatusLine = statusLine
		statusMu.Unlock()

		if trayApp == nil {
			return
		}
		trayApp.UpdateState(tray.State{
			StatusLine:      statusLine,
			Paused:          arb.IsPausedSharing(),
			ExternalArtwork: extArt,
			Autostart:       config.AutostartEnabled(),
			DisplayMode:     mode,
		})
	}

	trayApp = tray.New(
		tray.State{
			DisplayMode:     currentCfg.DisplayMode,
			ExternalArtwork: currentCfg.ExternalArtworkLookup,
			Autostart:       config.AutostartEnabled(),
		},
		tray.Callbacks{
			OnOpenSettings: openSettings,
			OnTogglePause: func() {
				arb.SetPausedSharing(!arb.IsPausedSharing())
				poke()
			},
			OnToggleExternalArt: func() {
				cfgMu.Lock()
				next := !currentCfg.ExternalArtworkLookup
				updated, err := config.UpdateConfig(cfgPath, func(c *config.Config) {
					c.ExternalArtworkLookup = next
				})
				if err == nil {
					currentCfg = updated
					artResolver.SetExternalLookup(next)
				}
				cfgMu.Unlock()
				poke()
			},
			OnToggleAutostart: func() {
				next := !config.AutostartEnabled()
				exePath, err := os.Executable()
				if err != nil {
					return
				}
				if err := config.SetAutostart(next, exePath); err != nil {
					if *consoleMode {
						log.Printf("toggle autostart failed: %v", err)
					}
					return
				}
				poke()
			},
			OnDisplayMode: func(mode protocol.DisplayMode) {
				cfgMu.Lock()
				updated, err := config.UpdateConfig(cfgPath, func(c *config.Config) {
					c.DisplayMode = mode
				})
				if err == nil {
					currentCfg = updated
				}
				cfgMu.Unlock()
				poke()
			},
			OnQuit: func() {
				cancel()
			},
		},
	)

	syncDone := make(chan struct{})
	go func() {
		defer close(syncDone)
		syncLoop(ctx, arb, artResolver, discordClient, &cfgMu, &currentCfg, notifyCh, updateTray, *consoleMode)
	}()

	if firstRun || *openSettingsOnStart || currentCfg.EffectiveDiscordAppID() == "" {
		go func() {
			time.Sleep(400 * time.Millisecond)
			openSettings()
		}()
	}

	go func() {
		<-ctx.Done()
		trayApp.Close()
	}()

	if err := trayApp.Run(); err != nil && *consoleMode {
		log.Printf("tray loop ended: %v", err)
	}
	cancel()
	<-syncDone
	clearDiscord()
}

func syncLoop(
	ctx context.Context,
	arb *arbiter.Arbiter,
	art *artwork.Resolver,
	dc *discord.Client,
	cfgMu *sync.Mutex,
	cfg *config.Config,
	notifyCh <-chan struct{},
	updateTray func(*protocol.TrackState),
	consoleMode bool,
) {
	var lastFingerprint string
	var discordSynced bool

	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()

	for {
		now := time.Now()
		active, nextWake := arb.Evaluate(now)
		updateTray(active)

		cfgMu.Lock()
		mode := cfg.DisplayMode
		extArt := cfg.ExternalArtworkLookup
		appID := cfg.EffectiveDiscordAppID()
		cfgMu.Unlock()

		if active == nil || appID == "" {
			if lastFingerprint != "" || !discordSynced {
				if err := dc.ClearActivity(); err != nil && consoleMode {
					log.Printf("discord ClearActivity: %v", err)
				}
				lastFingerprint = ""
				discordSynced = true
			}
		} else {
			fp := fmt.Sprintf("%s|%s|%s|%s|%s|%s|%s|%s|%d|%d|%d|%t",
				appID, active.Source, active.Status, active.Title, active.Artist, active.Album,
				active.VideoID, active.ArtworkURL,
				active.DurationMs, active.PositionMs/3000, int(mode), extArt)

			if fp != lastFingerprint || !discordSynced {
				artURL := art.Resolve(ctx, *active)
				if err := dc.SetActivity(*active, artURL, mode, now); err != nil {
					if consoleMode {
						log.Printf("discord SetActivity: %v", err)
					}
					discordSynced = false
					if nextWake <= 0 || nextWake > 5*time.Second {
						nextWake = 5 * time.Second
					}
				} else {
					if consoleMode {
						log.Printf("discord SetActivity ok: source=%s title=%q artLen=%d",
							active.Source, active.Title, len(artURL))
					}
					lastFingerprint = fp
					discordSynced = true
				}
			}
		}

		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		if nextWake > 0 {
			timer.Reset(nextWake)
		}

		select {
		case <-ctx.Done():
			return
		case <-notifyCh:
		case <-timer.C:
		}
	}
}
