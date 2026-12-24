package main

import (
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	comctl32 = windows.NewLazySystemDLL("comctl32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	pRegisterClassEx      = user32.NewProc("RegisterClassExW")
	pCreateWindowEx       = user32.NewProc("CreateWindowExW")
	pDefWindowProc        = user32.NewProc("DefWindowProcW")
	pGetMessage           = user32.NewProc("GetMessageW")
	pTranslateMessage     = user32.NewProc("TranslateMessage")
	pDispatchMessage      = user32.NewProc("DispatchMessageW")
	pIsDialogMessage      = user32.NewProc("IsDialogMessageW")
	pPostMessage          = user32.NewProc("PostMessageW")
	pSendMessage          = user32.NewProc("SendMessageW")
	pShowWindow           = user32.NewProc("ShowWindow")
	pSetWindowText        = user32.NewProc("SetWindowTextW")
	pLoadImage            = user32.NewProc("LoadImageW")
	pLoadIcon             = user32.NewProc("LoadIconW")
	pLoadCursor           = user32.NewProc("LoadCursorW")
	pPostQuitMessage      = user32.NewProc("PostQuitMessage")
	pDestroyWindow        = user32.NewProc("DestroyWindow")
	pCreatePopupMenu      = user32.NewProc("CreatePopupMenu")
	pAppendMenu           = user32.NewProc("AppendMenuW")
	pTrackPopupMenu       = user32.NewProc("TrackPopupMenu")
	pDestroyMenu          = user32.NewProc("DestroyMenu")
	pSetForegroundWindow  = user32.NewProc("SetForegroundWindow")
	pGetCursorPos         = user32.NewProc("GetCursorPos")
	pEnableWindow         = user32.NewProc("EnableWindow")
	pAdjustWindowRectEx   = user32.NewProc("AdjustWindowRectEx")
	pGetDpiForSystem      = user32.NewProc("GetDpiForSystem")
	pRegisterWindowMsg    = user32.NewProc("RegisterWindowMessageW")
	pFindWindow           = user32.NewProc("FindWindowW")
	pGetSystemMetrics     = user32.NewProc("GetSystemMetrics")
	pCreateFont           = gdi32.NewProc("CreateFontW")
	pShellNotifyIcon      = shell32.NewProc("Shell_NotifyIconW")
	pInitCommonControlsEx = comctl32.NewProc("InitCommonControlsEx")
	pGetModuleHandle      = kernel32.NewProc("GetModuleHandleW")
	pCoInitializeEx       = windows.NewLazySystemDLL("ole32.dll").NewProc("CoInitializeEx")
)

const (
	wmDestroy     = 0x0002
	wmClose       = 0x0010
	wmSetFont     = 0x0030
	wmCommand     = 0x0111
	wmLButtonUp   = 0x0202
	wmRButtonUp   = 0x0205
	wmLButtonDbl  = 0x0203
	wmApp         = 0x8000
	wmAppUpdate   = wmApp + 1
	wmAppTray     = wmApp + 2
	wmAppShow     = wmApp + 3
	wmUser        = 0x0400
	pbmSetPos     = wmUser + 2
	pbmSetRange32 = wmUser + 6

	wsOverlapped  = 0x00000000
	wsCaption     = 0x00C00000
	wsSysMenu     = 0x00080000
	wsMinimizeBox = 0x00020000
	wsChild       = 0x40000000
	wsVisible     = 0x10000000
	wsTabStop     = 0x00010000
	bsPushButton  = 0x0000
	wsVScroll     = 0x00200000
	wsBorder      = 0x00800000
	esMultiline   = 0x0004
	esAutoVScroll = 0x0040
	esReadOnly    = 0x0800
	ssLeft        = 0x0000
	ssEndEllipsis = 0x00004000

	swHide           = 0
	swShowNormal     = 1
	swShowNoActivate = 4
	swRestore        = 9

	nimAdd      = 0
	nimModify   = 1
	nimDelete   = 2
	nifMessage  = 0x1
	nifIcon     = 0x2
	nifTip      = 0x4
	nifInfo     = 0x10
	niifInfo    = 0x1
	niifWarning = 0x2
	niifNoSound = 0x10

	mfString     = 0x0
	mfSeparator  = 0x800
	mfGrayed     = 0x1
	tpmRightBtn  = 0x2
	tpmReturnCmd = 0x100

	idRestore = 101
	idBackup  = 102
	idLog     = 103
	idQuit    = 104
	idShow    = 105
	idFind    = 106
	idGame    = 107

	className = "ShaderSyncWindow"
)

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   windows.Handle
	Icon       windows.Handle
	Cursor     windows.Handle
	Background windows.Handle
	MenuName   *uint16
	ClassName  *uint16
	IconSm     windows.Handle
}

type msg struct {
	Hwnd    windows.HWND
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      struct{ X, Y int32 }
	Private uint32
}

type notifyIconData struct {
	Size         uint32
	Wnd          windows.HWND
	ID           uint32
	Flags        uint32
	CallbackMsg  uint32
	Icon         windows.Handle
	Tip          [128]uint16
	State        uint32
	StateMask    uint32
	Info         [256]uint16
	TimeoutOrVer uint32
	InfoTitle    [64]uint16
	InfoFlags    uint32
	GUID         windows.GUID
	BalloonIcon  windows.Handle
}

func u16(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }

func copyU16(dst []uint16, s string) {
	w, _ := windows.UTF16FromString(s)
	if len(w) > len(dst) {
		w = w[:len(dst)]
		w[len(w)-1] = 0
	}
	copy(dst, w)
}

// UI is the small window plus the tray icon. Every field below mu may be set
// from any goroutine; the window thread picks changes up on wmAppUpdate.
type UI struct {
	hwnd         windows.HWND
	icon         windows.Handle
	font         uintptr
	lblGPU       windows.HWND
	lblGame      windows.HWND
	lblVodka     windows.HWND
	lblVodkaSubs windows.HWND
	lblParts     [3]windows.HWND
	inst         uintptr
	dpi          uintptr
	find         findWindow
	lblStatus    windows.HWND
	lblProg      windows.HWND
	editDetails  windows.HWND
	shownDetails string
	bar          windows.HWND
	btns         map[int]windows.HWND
	taskbarMsg   uint32
	hiddenOnce   bool

	OnCommand func(id int)

	mu        sync.Mutex
	gpuText   string
	gameText  string
	vodkaText string
	vodkaSubs string
	status    string
	progText  string
	details   string // per-folder backup summary
	parts     [3]string
	prog      int // 0..1000
	busy      bool
	ready     bool // GPU known: restore/backup allowed
}

// FocusExisting brings up the window of an instance that is already running.
func FocusExisting() {
	h, _, _ := pFindWindow.Call(uintptr(unsafe.Pointer(u16(className))), 0)
	if h != 0 {
		pPostMessage.Call(h, wmAppShow, 0, 0)
	}
}

func (u *UI) scale(dpi uintptr, v int) uintptr { return uintptr(v * int(dpi) / 96) }

// Create makes the window and the tray icon. show=false starts in the tray only
// (used when a game is already running, so nothing appears over it).
func (u *UI) Create(show bool) error {
	type iccex struct{ Size, ICC uint32 }
	icc := iccex{8, 0x1 | 0x20 | 0x4000} // ICC_LISTVIEW_CLASSES | ICC_PROGRESS_CLASS | ICC_STANDARD_CLASSES
	pCoInitializeEx.Call(0, 2)           // COINIT_APARTMENTTHREADED, for the folder picker
	pInitCommonControlsEx.Call(uintptr(unsafe.Pointer(&icc)))

	inst, _, _ := pGetModuleHandle.Call(0)
	u.inst = inst
	u.icon = loadAppIcon(inst)
	cursor, _, _ := pLoadCursor.Call(0, 32512)
	wc := wndClassEx{
		WndProc:    syscall.NewCallback(u.wndProc),
		Instance:   windows.Handle(inst),
		Icon:       u.icon,
		IconSm:     u.icon,
		Cursor:     windows.Handle(cursor),
		Background: windows.Handle(15 + 1), // COLOR_BTNFACE
		ClassName:  u16(className),
	}
	wc.Size = uint32(unsafe.Sizeof(wc))
	if r, _, err := pRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		return err
	}
	r, _, _ := pRegisterWindowMsg.Call(uintptr(unsafe.Pointer(u16("TaskbarCreated"))))
	u.taskbarMsg = uint32(r)

	dpi := uintptr(96)
	if pGetDpiForSystem.Find() == nil {
		dpi, _, _ = pGetDpiForSystem.Call()
	}
	u.dpi = dpi
	style := uintptr(wsOverlapped | wsCaption | wsSysMenu | wsMinimizeBox)
	rc := struct{ L, T, R, B int32 }{0, 0, int32(u.scale(dpi, 652)), int32(u.scale(dpi, 406))}
	pAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&rc)), style, 0, 0)
	w, h := rc.R-rc.L, rc.B-rc.T
	sw, _, _ := pGetSystemMetrics.Call(0)
	sh, _, _ := pGetSystemMetrics.Call(1)
	hwnd, _, err := pCreateWindowEx.Call(0, uintptr(unsafe.Pointer(u16(className))), uintptr(unsafe.Pointer(u16("ShaderSync"))), style,
		uintptr((int32(sw)-w)/2), uintptr((int32(sh)-h)/2), uintptr(w), uintptr(h), 0, 0, inst, 0)
	if hwnd == 0 {
		return err
	}
	u.hwnd = windows.HWND(hwnd)
	u.font, _, _ = pCreateFont.Call(uintptr(-int(u.scale(dpi, 15))), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(u16("Segoe UI"))))

	child := func(class, text string, style uintptr, id, x, y, cw, ch int) windows.HWND {
		h, _, _ := pCreateWindowEx.Call(0, uintptr(unsafe.Pointer(u16(class))), uintptr(unsafe.Pointer(u16(text))), wsChild|wsVisible|style,
			u.scale(dpi, x), u.scale(dpi, y), u.scale(dpi, cw), u.scale(dpi, ch), hwnd, uintptr(id), inst, 0)
		pSendMessage.Call(h, wmSetFont, u.font, 1)
		return windows.HWND(h)
	}
	const W = 628
	u.lblGPU = child("STATIC", "", ssLeft|ssEndEllipsis, 0, 12, 10, W, 20)
	u.lblGame = child("STATIC", "", ssLeft|ssEndEllipsis, 0, 12, 32, W, 20)
	u.lblVodka = child("STATIC", "", ssLeft|ssEndEllipsis, 0, 12, 54, W, 20)
	u.lblVodkaSubs = child("STATIC", "", ssLeft|ssEndEllipsis, 0, 12, 74, W, 20)
	u.lblStatus = child("STATIC", "", ssLeft, 0, 12, 96, W, 38)
	u.bar = child("msctls_progress32", "", 0, 0, 12, 136, W, 16)
	pSendMessage.Call(uintptr(u.bar), pbmSetRange32, 0, 1000)
	u.lblProg = child("STATIC", "", ssLeft|ssEndEllipsis, 0, 12, 156, W, 20)
	// read-only, scrollable, selectable so the summary can be copied or screenshotted
	for i := range u.lblParts {
		u.lblParts[i] = child("STATIC", "", ssLeft|ssEndEllipsis, 0, 12, 178+i*20, W, 20)
	}
	u.editDetails = child("EDIT", "", esMultiline|esReadOnly|esAutoVScroll|wsVScroll|wsBorder, 0, 12, 242, W, 112)
	mono, _, _ := pCreateFont.Call(uintptr(-int(u.scale(dpi, 13))), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(u16("Consolas"))))
	pSendMessage.Call(uintptr(u.editDetails), wmSetFont, mono, 1) // columns line up
	u.btns = map[int]windows.HWND{}
	for i, b := range []struct {
		id   int
		text string
	}{{idRestore, "Restore now"}, {idBackup, "Back up now"}, {idFind, "Find caches..."}, {idGame, "Game..."}, {idLog, "Open log"}, {idQuit, "Quit"}} {
		u.btns[b.id] = child("BUTTON", b.text, bsPushButton|wsTabStop, b.id, 12+i*106, 364, 98, 30)
	}

	u.trayAdd()
	u.apply()
	if show {
		pShowWindow.Call(hwnd, swShowNormal)
	}
	return nil
}

func loadAppIcon(inst uintptr) windows.Handle {
	// RT_GROUP_ICON "APP" comes from winres/winres.json (rsrc_windows_amd64.syso)
	h, _, _ := pLoadImage.Call(inst, uintptr(unsafe.Pointer(u16("APP"))), 1, 0, 0, 0x40) // IMAGE_ICON, LR_DEFAULTSIZE
	if h == 0 {
		h, _, _ = pLoadIcon.Call(0, 32512) // IDI_APPLICATION
	}
	return windows.Handle(h)
}

func (u *UI) nid() notifyIconData {
	var n notifyIconData
	n.Size = uint32(unsafe.Sizeof(n))
	n.Wnd = u.hwnd
	n.ID = 1
	return n
}

func (u *UI) trayAdd() {
	n := u.nid()
	n.Flags = nifMessage | nifIcon | nifTip
	n.CallbackMsg = wmAppTray
	n.Icon = u.icon
	copyU16(n.Tip[:], "ShaderSync")
	pShellNotifyIcon.Call(nimAdd, uintptr(unsafe.Pointer(&n)))
}

// Notify shows a tray notification. It never takes focus, and Windows holds it
// back while a fullscreen game runs.
func (u *UI) Notify(title, text string, warn bool) {
	n := u.nid()
	n.Flags = nifInfo
	copyU16(n.InfoTitle[:], title)
	copyU16(n.Info[:], text)
	n.InfoFlags = niifInfo | niifNoSound
	if warn {
		n.InfoFlags = niifWarning | niifNoSound
	}
	pShellNotifyIcon.Call(nimModify, uintptr(unsafe.Pointer(&n)))
}

// Set changes the window text from any goroutine. Empty values are kept.
func (u *UI) Set(fn func(u *UI)) {
	u.mu.Lock()
	fn(u)
	u.mu.Unlock()
	if u.hwnd != 0 {
		pPostMessage.Call(uintptr(u.hwnd), wmAppUpdate, 0, 0)
	}
}

func (u *UI) SetStatus(s string) { u.Set(func(u *UI) { u.status = s }) }

func (u *UI) apply() {
	u.mu.Lock()
	gpu, status, pt, prog, busy, ready, details, game := u.gpuText, u.status, u.progText, u.prog, u.busy, u.ready, u.details, u.gameText
	vodka, subs, parts := u.vodkaText, u.vodkaSubs, u.parts
	u.mu.Unlock()
	for i, h := range u.lblParts {
		pSetWindowText.Call(uintptr(h), uintptr(unsafe.Pointer(u16(parts[i]))))
	}
	pSetWindowText.Call(uintptr(u.lblVodka), uintptr(unsafe.Pointer(u16(vodka))))
	pSetWindowText.Call(uintptr(u.lblVodkaSubs), uintptr(unsafe.Pointer(u16(subs))))
	pSetWindowText.Call(uintptr(u.lblGame), uintptr(unsafe.Pointer(u16(game))))
	if details != u.shownDetails { // only on change, so scrolling the box is not reset
		u.shownDetails = details
		pSetWindowText.Call(uintptr(u.editDetails), uintptr(unsafe.Pointer(u16(details))))
	}
	pSetWindowText.Call(uintptr(u.lblGPU), uintptr(unsafe.Pointer(u16(gpu))))
	pSetWindowText.Call(uintptr(u.lblStatus), uintptr(unsafe.Pointer(u16(status))))
	pSetWindowText.Call(uintptr(u.lblProg), uintptr(unsafe.Pointer(u16(pt))))
	pSendMessage.Call(uintptr(u.bar), pbmSetPos, uintptr(prog), 0)
	en := uintptr(0)
	if !busy && ready {
		en = 1
	}
	pEnableWindow.Call(uintptr(u.btns[idRestore]), en)
	pEnableWindow.Call(uintptr(u.btns[idBackup]), en)
	pEnableWindow.Call(uintptr(u.btns[idFind]), en)
	pEnableWindow.Call(uintptr(u.btns[idGame]), en)
	tip := "ShaderSync"
	if pt != "" {
		tip += " - " + pt
	} else if status != "" {
		tip += " - " + status
	}
	n := u.nid()
	n.Flags = nifTip
	copyU16(n.Tip[:], tip)
	pShellNotifyIcon.Call(nimModify, uintptr(unsafe.Pointer(&n)))
}

func (u *UI) show() {
	pShowWindow.Call(uintptr(u.hwnd), swRestore)
	pSetForegroundWindow.Call(uintptr(u.hwnd)) // only on a user click
}

func (u *UI) trayMenu() {
	m, _, _ := pCreatePopupMenu.Call()
	u.mu.Lock()
	gray := uintptr(0)
	if u.busy || !u.ready {
		gray = mfGrayed
	}
	u.mu.Unlock()
	pAppendMenu.Call(m, mfString, idShow, uintptr(unsafe.Pointer(u16("Show window"))))
	pAppendMenu.Call(m, mfString|gray, idRestore, uintptr(unsafe.Pointer(u16("Restore now"))))
	pAppendMenu.Call(m, mfString|gray, idBackup, uintptr(unsafe.Pointer(u16("Back up now"))))
	pAppendMenu.Call(m, mfString, idLog, uintptr(unsafe.Pointer(u16("Open log"))))
	pAppendMenu.Call(m, mfSeparator, 0, 0)
	pAppendMenu.Call(m, mfString, idQuit, uintptr(unsafe.Pointer(u16("Quit"))))
	var pt struct{ X, Y int32 }
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	pSetForegroundWindow.Call(uintptr(u.hwnd)) // required for the menu to close on an outside click
	cmd, _, _ := pTrackPopupMenu.Call(m, tpmRightBtn|tpmReturnCmd, uintptr(pt.X), uintptr(pt.Y), 0, uintptr(u.hwnd), 0)
	pDestroyMenu.Call(m)
	if cmd != 0 {
		u.command(int(cmd))
	}
}

func (u *UI) command(id int) {
	switch id {
	case idShow:
		u.show()
	case idQuit:
		pDestroyWindow.Call(uintptr(u.hwnd))
	default:
		if u.OnCommand != nil {
			u.OnCommand(id)
		}
	}
}

func (u *UI) wndProc(hwnd, m, wp, lp uintptr) uintptr {
	switch uint32(m) {
	case wmAppUpdate:
		u.apply()
		return 0
	case wmAppShow:
		u.show()
		return 0
	case wmAppTray:
		switch uint32(lp) {
		case wmLButtonUp, wmLButtonDbl:
			u.show()
		case wmRButtonUp:
			u.trayMenu()
		}
		return 0
	case wmCommand:
		u.command(int(wp & 0xffff))
		return 0
	case wmClose: // the X button hides to the tray; Quit really quits
		pShowWindow.Call(hwnd, swHide)
		if !u.hiddenOnce {
			u.hiddenOnce = true
			u.Notify("ShaderSync is still running", "It stays in the tray to back up the shader cache after the game closes. Right-click the tray icon to quit.", false)
		}
		return 0
	case wmDestroy:
		n := u.nid()
		pShellNotifyIcon.Call(nimDelete, uintptr(unsafe.Pointer(&n)))
		pPostQuitMessage.Call(0)
		return 0
	}
	if u.taskbarMsg != 0 && uint32(m) == u.taskbarMsg { // Explorer restarted
		u.trayAdd()
		return 0
	}
	r, _, _ := pDefWindowProc.Call(hwnd, m, wp, lp)
	return r
}

// Run pumps messages until Quit. Call it on the thread that called Create.
func (u *UI) Run() {
	var m msg
	for {
		r, _, _ := pGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		if d, _, _ := pIsDialogMessage.Call(uintptr(u.hwnd), uintptr(unsafe.Pointer(&m))); d != 0 {
			continue
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
}
