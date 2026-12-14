package tray

import (
	"bytes"
	_ "embed"
	"fmt"
	"image/png"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"nekobeacon/daemon/internal/protocol"
)

//go:embed tray_icon_32.png
var trayIconPNG []byte

const (
	WindowClassName         = "NekoBeaconTrayWindow"
	OpenSettingsMessageName = "NekoBeaconOpenSettings"

	wmNull         = 0x0000
	wmDestroy      = 0x0002
	wmClose        = 0x0010
	wmQueryEndSess = 0x0011
	wmEndSession   = 0x0016
	wmCommand      = 0x0111
	wmLButtonUp    = 0x0202
	wmRButtonUp    = 0x0205
	wmContextMenu  = 0x007B

	wmTrayCallback = 0x0400 + 42
	wmSyncState    = 0x0400 + 43

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString    = 0x00000000
	mfChecked   = 0x00000008
	mfGrayed    = 0x00000001
	mfSeparator = 0x00000800

	tpmRightButton = 0x0002
	tpmBottomAlign = 0x0020

	idiApplication = 32512

	idMenuStatus      = 1001
	idMenuSettings    = 1002
	idMenuToggle      = 1003
	idMenuModeApp     = 1004
	idMenuModeArt     = 1005
	idMenuModeTrk     = 1006
	idMenuQuit        = 1007
	idMenuExternalArt = 1008
	idMenuAutostart   = 1009
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procGetModuleHandleW      = kernel32.NewProc("GetModuleHandleW")
	procRegisterClassExW      = user32.NewProc("RegisterClassExW")
	procUnregisterClassW      = user32.NewProc("UnregisterClassW")
	procRegisterWindowMsgW    = user32.NewProc("RegisterWindowMessageW")
	procFindWindowW           = user32.NewProc("FindWindowW")
	procCreateWindowExW       = user32.NewProc("CreateWindowExW")
	procDestroyWindow         = user32.NewProc("DestroyWindow")
	procDefWindowProcW        = user32.NewProc("DefWindowProcW")
	procGetMessageW           = user32.NewProc("GetMessageW")
	procTranslateMessage      = user32.NewProc("TranslateMessage")
	procDispatchMessageW      = user32.NewProc("DispatchMessageW")
	procPostMessageW          = user32.NewProc("PostMessageW")
	procPostQuitMessage       = user32.NewProc("PostQuitMessage")
	procCreatePopupMenu       = user32.NewProc("CreatePopupMenu")
	procDestroyMenu           = user32.NewProc("DestroyMenu")
	procAppendMenuW           = user32.NewProc("AppendMenuW")
	procSetForegroundWindow   = user32.NewProc("SetForegroundWindow")
	procTrackPopupMenu        = user32.NewProc("TrackPopupMenu")
	procGetCursorPos          = user32.NewProc("GetCursorPos")
	procCreateIcon            = user32.NewProc("CreateIcon")
	procDestroyIcon           = user32.NewProc("DestroyIcon")
	procLoadIconW             = user32.NewProc("LoadIconW")
	procShellNotifyIconW      = shell32.NewProc("Shell_NotifyIconW")
)

func registerWindowMessage(name string) uint32 {
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0
	}
	ret, _, _ := procRegisterWindowMsgW.Call(uintptr(unsafe.Pointer(ptr)))
	return uint32(ret)
}

// SignalExistingInstanceOpenSettings locates the running NekoBeacon tray window
// and posts the registered NekoBeaconOpenSettings message to open Settings in it.
func SignalExistingInstanceOpenSettings() bool {
	msg := registerWindowMessage(OpenSettingsMessageName)
	if msg == 0 {
		return false
	}
	classPtr, err := windows.UTF16PtrFromString(WindowClassName)
	if err != nil {
		return false
	}
	hwnd, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(classPtr)), 0)
	if hwnd == 0 {
		return false
	}
	ok, _, _ := procPostMessageW.Call(hwnd, uintptr(msg), 0, 0)
	return ok != 0
}

type winPoint struct {
	X int32
	Y int32
}

type winMsg struct {
	hwnd    windows.Handle
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      winPoint
}

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     windows.Handle
	hIcon         windows.Handle
	hCursor       windows.Handle
	hbrBackground windows.Handle
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       windows.Handle
}

type notifyIconDataW struct {
	cbSize           uint32
	hWnd             windows.Handle
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            windows.Handle
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         windows.GUID
	hBalloonIcon     windows.Handle
}

type State struct {
	StatusLine      string
	Paused          bool
	ExternalArtwork bool
	Autostart       bool
	DisplayMode     protocol.DisplayMode
}

type Callbacks struct {
	OnOpenSettings      func()
	OnTogglePause       func()
	OnToggleExternalArt func()
	OnToggleAutostart   func()
	OnDisplayMode       func(protocol.DisplayMode)
	OnQuit              func()
}

type Tray struct {
	mu                sync.Mutex
	hwnd              windows.Handle
	hIcon             windows.Handle
	ownIcon           bool
	msgOpenSettings   uint32
	msgTaskbarCreated uint32
	state             State
	callbacks         Callbacks
	quitOnce          sync.Once
}

var (
	activeTrayMu sync.Mutex
	activeTray   *Tray
)

func New(initial State, cb Callbacks) *Tray {
	return &Tray{
		state:     initial,
		callbacks: cb,
	}
}

func (t *Tray) triggerQuit() {
	t.quitOnce.Do(func() {
		if t.callbacks.OnQuit != nil {
			t.callbacks.OnQuit()
		}
	})
}

func (t *Tray) UpdateState(s State) {
	t.mu.Lock()
	t.state = s
	hwnd := t.hwnd
	t.mu.Unlock()

	if hwnd != 0 {
		procPostMessageW.Call(uintptr(hwnd), wmSyncState, 0, 0)
	}
}

func (t *Tray) Close() {
	t.mu.Lock()
	hwnd := t.hwnd
	t.mu.Unlock()
	if hwnd != 0 {
		procPostMessageW.Call(uintptr(hwnd), wmClose, 0, 0)
	}
}

func (t *Tray) Run() error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	activeTrayMu.Lock()
	activeTray = t
	activeTrayMu.Unlock()

	t.mu.Lock()
	t.msgOpenSettings = registerWindowMessage(OpenSettingsMessageName)
	t.msgTaskbarCreated = registerWindowMessage("TaskbarCreated")
	t.mu.Unlock()

	hInst, _, _ := procGetModuleHandleW.Call(0)
	className, _ := windows.UTF16PtrFromString(WindowClassName)

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   syscall.NewCallback(wndProc),
		hInstance:     windows.Handle(hInst),
		lpszClassName: className,
	}
	atom, _, regErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		return fmt.Errorf("RegisterClassExW: %w", regErr)
	}
	defer procUnregisterClassW.Call(uintptr(unsafe.Pointer(className)), hInst)

	hwnd, _, winErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(className)),
		0,
		0, 0, 0, 0,
		0, 0,
		hInst,
		0,
	)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowExW: %w", winErr)
	}

	hIcon, own := createBrandIcon(windows.Handle(hInst))

	t.mu.Lock()
	t.hwnd = windows.Handle(hwnd)
	t.hIcon = hIcon
	t.ownIcon = own
	tip := formatTooltip(t.state)
	t.mu.Unlock()

	t.shellIcon(nimAdd, tip)

	var msg winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		r := int32(ret)
		if r <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}

	t.shellIcon(nimDelete, "")
	t.mu.Lock()
	t.hwnd = 0
	t.mu.Unlock()

	if own && hIcon != 0 {
		procDestroyIcon.Call(uintptr(hIcon))
	}
	return nil
}

func (t *Tray) shellIcon(msgType uint32, tip string) {
	t.mu.Lock()
	hwnd := t.hwnd
	hIcon := t.hIcon
	t.mu.Unlock()
	if hwnd == 0 {
		return
	}

	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = hwnd
	nid.uID = 1
	nid.uFlags = nifMessage | nifIcon | nifTip
	nid.uCallbackMessage = wmTrayCallback
	nid.hIcon = hIcon
	copyUTF16(nid.szTip[:], tip)

	procShellNotifyIconW.Call(uintptr(msgType), uintptr(unsafe.Pointer(&nid)))
}

func (t *Tray) showMenu() {
	t.mu.Lock()
	hwnd := t.hwnd
	state := t.state
	t.mu.Unlock()

	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)

	statusText := state.StatusLine
	if statusText == "" {
		statusText = "Idle"
	}
	appendMenuString(menu, mfString|mfGrayed, idMenuStatus, statusText)
	procAppendMenuW.Call(menu, mfSeparator, 0, 0)

	appendMenuString(menu, mfString, idMenuSettings, "Settings & Pair Phone...")
	procAppendMenuW.Call(menu, mfSeparator, 0, 0)

	pauseLabel := "Pause Sharing"
	pauseFlags := uintptr(mfString)
	if state.Paused {
		pauseLabel = "Resume Sharing (Paused)"
		pauseFlags |= mfChecked
	}
	appendMenuString(menu, pauseFlags, idMenuToggle, pauseLabel)
	appendMenuString(menu, menuCheckFlags(state.ExternalArtwork), idMenuExternalArt, "External Cover Art (Apple iTunes)")
	appendMenuString(menu, menuCheckFlags(state.Autostart), idMenuAutostart, "Start with Windows")
	procAppendMenuW.Call(menu, mfSeparator, 0, 0)

	appendMenuString(menu, menuCheckFlags(state.DisplayMode == protocol.DisplayModeArtist), idMenuModeArt, "Display: Artist")
	appendMenuString(menu, menuCheckFlags(state.DisplayMode == protocol.DisplayModeTrack), idMenuModeTrk, "Display: Track")
	appendMenuString(menu, menuCheckFlags(state.DisplayMode == protocol.DisplayModeApp), idMenuModeApp, "Display: App Name (NekoBeacon)")
	procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	appendMenuString(menu, mfString, idMenuQuit, "Quit")

	var pt winPoint
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(uintptr(hwnd))
	procTrackPopupMenu.Call(
		menu,
		tpmRightButton|tpmBottomAlign,
		uintptr(pt.X),
		uintptr(pt.Y),
		0,
		uintptr(hwnd),
		0,
	)
	procPostMessageW.Call(uintptr(hwnd), wmNull, 0, 0)
}

func wndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	activeTrayMu.Lock()
	t := activeTray
	activeTrayMu.Unlock()

	if t == nil {
		ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
		return ret
	}

	t.mu.Lock()
	openMsg := t.msgOpenSettings
	taskbarMsg := t.msgTaskbarCreated
	t.mu.Unlock()

	if openMsg != 0 && msg == openMsg {
		if t.callbacks.OnOpenSettings != nil {
			go t.callbacks.OnOpenSettings()
		}
		return 0
	}
	if taskbarMsg != 0 && msg == taskbarMsg {
		t.mu.Lock()
		tip := formatTooltip(t.state)
		t.mu.Unlock()
		t.shellIcon(nimAdd, tip)
		return 0
	}

	switch msg {
	case wmTrayCallback:
		switch uint32(lParam & 0xFFFF) {
		case wmLButtonUp:
			if t.callbacks.OnOpenSettings != nil {
				go t.callbacks.OnOpenSettings()
			}
		case wmRButtonUp, wmContextMenu:
			t.showMenu()
		}
		return 0
	case wmSyncState:
		t.mu.Lock()
		tip := formatTooltip(t.state)
		t.mu.Unlock()
		t.shellIcon(nimModify, tip)
		return 0
	case wmCommand:
		cmd := int(wParam & 0xFFFF)
		switch cmd {
		case idMenuSettings:
			if t.callbacks.OnOpenSettings != nil {
				go t.callbacks.OnOpenSettings()
			}
		case idMenuToggle:
			if t.callbacks.OnTogglePause != nil {
				go t.callbacks.OnTogglePause()
			}
		case idMenuExternalArt:
			if t.callbacks.OnToggleExternalArt != nil {
				go t.callbacks.OnToggleExternalArt()
			}
		case idMenuAutostart:
			if t.callbacks.OnToggleAutostart != nil {
				go t.callbacks.OnToggleAutostart()
			}
		case idMenuModeApp:
			if t.callbacks.OnDisplayMode != nil {
				go t.callbacks.OnDisplayMode(protocol.DisplayModeApp)
			}
		case idMenuModeArt:
			if t.callbacks.OnDisplayMode != nil {
				go t.callbacks.OnDisplayMode(protocol.DisplayModeArtist)
			}
		case idMenuModeTrk:
			if t.callbacks.OnDisplayMode != nil {
				go t.callbacks.OnDisplayMode(protocol.DisplayModeTrack)
			}
		case idMenuQuit:
			procPostMessageW.Call(hwnd, wmClose, 0, 0)
		}
		return 0
	case wmQueryEndSess:
		return 1
	case wmEndSession:
		if wParam != 0 {
			t.triggerQuit()
			t.shellIcon(nimDelete, "")
			procDestroyWindow.Call(hwnd)
		}
		return 0
	case wmClose:
		t.triggerQuit()
		procDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		t.shellIcon(nimDelete, "")
		procPostQuitMessage.Call(0)
		return 0
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

func escapeMenuText(text string) string {
	return strings.ReplaceAll(text, "&", "&&")
}

func appendMenuString(menu uintptr, flags uintptr, id uintptr, text string) {
	escaped := escapeMenuText(text)
	ptr, err := windows.UTF16PtrFromString(escaped)
	if err != nil {
		return
	}
	procAppendMenuW.Call(menu, flags, id, uintptr(unsafe.Pointer(ptr)))
}

func menuCheckFlags(checked bool) uintptr {
	if checked {
		return mfString | mfChecked
	}
	return mfString
}

func copyUTF16(dst []uint16, s string) {
	u, err := windows.UTF16FromString(s)
	if err != nil {
		return
	}
	n := len(u)
	if n > len(dst) {
		n = len(dst)
		u[n-1] = 0
	}
	copy(dst, u[:n])
}

func formatTooltip(s State) string {
	if s.Paused {
		return "NekoBeacon (Paused)"
	}
	if s.StatusLine != "" {
		tip := "NekoBeacon: " + s.StatusLine
		runes := []rune(tip)
		if len(runes) > 120 {
			return string(runes[:120])
		}
		return tip
	}
	return "NekoBeacon (Idle)"
}

func iconMaskRowBytes(width int) int {
	return ((width + 15) / 16) * 2
}

func createBrandIcon(hInst windows.Handle) (windows.Handle, bool) {
	if img, err := png.Decode(bytes.NewReader(trayIconPNG)); err == nil {
		b := img.Bounds()
		w, h := b.Dx(), b.Dy()
		if w > 0 && h > 0 {
			maskRowBytes := iconMaskRowBytes(w)
			andMask := make([]byte, h*maskRowBytes)
			xorPixels := make([]byte, w*h*4)

			for y := 0; y < h; y++ {
				for x := 0; x < w; x++ {
					r16, g16, b16, a16 := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
					idx := (y*w + x) * 4
					xorPixels[idx+0] = byte(b16 >> 8)
					xorPixels[idx+1] = byte(g16 >> 8)
					xorPixels[idx+2] = byte(r16 >> 8)
					xorPixels[idx+3] = byte(a16 >> 8)
					if (a16 >> 8) < 128 {
						andMask[y*maskRowBytes+x/8] |= byte(0x80 >> (x % 8))
					}
				}
			}

			iconHandle, _, _ := procCreateIcon.Call(
				uintptr(hInst),
				uintptr(w),
				uintptr(h),
				1,
				32,
				uintptr(unsafe.Pointer(&andMask[0])),
				uintptr(unsafe.Pointer(&xorPixels[0])),
			)
			if iconHandle != 0 {
				return windows.Handle(iconHandle), true
			}
		}
	}

	fallback, _, _ := procLoadIconW.Call(0, idiApplication)
	return windows.Handle(fallback), false
}
