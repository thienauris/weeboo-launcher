package main

import (
	"fmt"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	comdlg32             = windows.NewLazySystemDLL("comdlg32.dll")
	pGetOpenFileName     = comdlg32.NewProc("GetOpenFileNameW")
	pSHBrowseForFolder   = shell32.NewProc("SHBrowseForFolderW")
	pSHGetPathFromIDList = shell32.NewProc("SHGetPathFromIDListW")
	pCoTaskMemFree       = windows.NewLazySystemDLL("ole32.dll").NewProc("CoTaskMemFree")
)

const (
	findClass = "ShaderSyncFindWindow"

	lvmFirst            = 0x1000
	lvmGetItemCount     = lvmFirst + 4
	lvmDeleteAllItems   = lvmFirst + 9
	lvmSetItemState     = lvmFirst + 43
	lvmGetItemState     = lvmFirst + 44
	lvmSetExtendedStyle = lvmFirst + 54
	lvmInsertItemW      = lvmFirst + 77
	lvmInsertColumnW    = lvmFirst + 97
	lvmSetItemTextW     = lvmFirst + 116
	lvsReport           = 0x1
	lvsSingleSel        = 0x4
	lvsShowSelAlways    = 0x8
	lvsExCheckboxes     = 0x4
	lvsExFullRowSelect  = 0x20
	lvsExDoubleBuffer   = 0x10000
	lvisStateImageMask  = 0xF000

	idFindAdd    = 201
	idFindRescan = 202
	idFindSave   = 203
	idFindClose  = 204

	mfPopup = 0x10
)

type lvColumn struct {
	Mask    uint32
	Fmt     int32
	Cx      int32
	Text    *uint16
	TextMax int32
	SubItem int32
	Image   int32
	Order   int32
	CxMin   int32
	CxDef   int32
	CxIdeal int32
}

type lvItem struct {
	Mask      uint32
	Item      int32
	SubItem   int32
	State     uint32
	StateMask uint32
	Text      *uint16
	TextMax   int32
	Image     int32
	LParam    uintptr
	Indent    int32
	GroupID   int32
	Columns   uint32
	PuColumns uintptr
	PiColFmt  uintptr
	Group     int32
}

// FindRow is one line of the "Find caches" list.
type FindRow struct {
	Candidate
	Checked bool
	Info    bool // shown for information, never added to the extra folders
}

// findWindow is the "Find caches" window. Rows and status may be set from any
// goroutine with SetFind; the window redraws on wmAppUpdate.
type findWindow struct {
	hwnd, list, lbl windows.HWND
	btns            map[int]windows.HWND
	registered      bool

	OnCommand func(id int, checked []FindRow)

	mu      sync.Mutex
	rows    []FindRow
	status  string
	scanned bool // rows changed since the last redraw
	busy    bool
}

// SetFind updates the "Find caches" rows (nil keeps them) and status line.
func (u *UI) SetFind(rows []FindRow, status string, busy bool) {
	f := &u.find
	f.mu.Lock()
	if rows != nil {
		f.rows, f.scanned = rows, true
	}
	f.status, f.busy = status, busy
	h := f.hwnd
	f.mu.Unlock()
	if h != 0 {
		pPostMessage.Call(uintptr(h), wmAppUpdate, 0, 0)
	}
}

// ShowFind opens (or raises) the "Find caches" window. Call on the window thread.
func (u *UI) ShowFind() {
	f := &u.find
	if f.hwnd != 0 {
		pShowWindow.Call(uintptr(f.hwnd), swRestore)
		pSetForegroundWindow.Call(uintptr(f.hwnd))
		return
	}
	if !f.registered {
		cursor, _, _ := pLoadCursor.Call(0, 32512)
		wc := wndClassEx{WndProc: syscall.NewCallback(u.findProc), Instance: windows.Handle(u.inst), Icon: u.icon, IconSm: u.icon,
			Cursor: windows.Handle(cursor), Background: windows.Handle(15 + 1), ClassName: u16(findClass)}
		wc.Size = uint32(unsafe.Sizeof(wc))
		pRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc)))
		f.registered = true
	}
	dpi := u.dpi
	style := uintptr(wsOverlapped | wsCaption | wsSysMenu | wsMinimizeBox)
	rc := struct{ L, T, R, B int32 }{0, 0, int32(u.scale(dpi, 760)), int32(u.scale(dpi, 470))}
	pAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&rc)), style, 0, 0)
	w, h := rc.R-rc.L, rc.B-rc.T
	sw, _, _ := pGetSystemMetrics.Call(0)
	sh, _, _ := pGetSystemMetrics.Call(1)
	hwnd, _, _ := pCreateWindowEx.Call(0, uintptr(unsafe.Pointer(u16(findClass))), uintptr(unsafe.Pointer(u16("ShaderSync - Find caches"))), style,
		uintptr((int32(sw)-w)/2), uintptr((int32(sh)-h)/2), uintptr(w), uintptr(h), uintptr(u.hwnd), 0, u.inst, 0)
	if hwnd == 0 {
		return
	}
	f.hwnd = windows.HWND(hwnd)
	child := func(class, text string, style uintptr, id, x, y, cw, ch int) windows.HWND {
		h, _, _ := pCreateWindowEx.Call(0, uintptr(unsafe.Pointer(u16(class))), uintptr(unsafe.Pointer(u16(text))), wsChild|wsVisible|style,
			u.scale(dpi, x), u.scale(dpi, y), u.scale(dpi, cw), u.scale(dpi, ch), hwnd, uintptr(id), u.inst, 0)
		pSendMessage.Call(h, wmSetFont, u.font, 1)
		return windows.HWND(h)
	}
	f.lbl = child("STATIC", "", ssLeft, 0, 12, 8, 736, 54)
	f.list = child("SysListView32", "", lvsReport|lvsShowSelAlways|lvsSingleSel|wsBorder|wsTabStop, 0, 12, 66, 736, 352)
	pSendMessage.Call(uintptr(f.list), lvmSetExtendedStyle, 0, lvsExCheckboxes|lvsExFullRowSelect|lvsExDoubleBuffer)
	for i, c := range []struct {
		name string
		w    int
	}{{"Modified", 130}, {"Size", 80}, {"Files", 55}, {"Folder", 446}} {
		col := lvColumn{Mask: 0x2 | 0x4 | 0x8, Cx: int32(u.scale(dpi, c.w)), Text: u16(c.name), SubItem: int32(i)}
		if i == 1 || i == 2 {
			col.Mask |= 0x1 // LVCF_FMT
			col.Fmt = 1     // LVCFMT_RIGHT
		}
		pSendMessage.Call(uintptr(f.list), lvmInsertColumnW, uintptr(i), uintptr(unsafe.Pointer(&col)))
	}
	f.btns = map[int]windows.HWND{}
	for i, b := range []struct {
		id   int
		text string
	}{{idFindAdd, "Add game folder..."}, {idFindRescan, "Rescan"}, {idFindSave, "Save ticked folders"}, {idFindClose, "Close"}} {
		f.btns[b.id] = child("BUTTON", b.text, bsPushButton|wsTabStop, b.id, 12+i*186, 428, 178, 30)
	}
	f.mu.Lock()
	f.scanned = true
	f.mu.Unlock()
	u.findApply()
	pShowWindow.Call(hwnd, swShowNormal)
}

func (u *UI) findApply() {
	f := &u.find
	f.mu.Lock()
	rows, status, redraw, busy := append([]FindRow(nil), f.rows...), f.status, f.scanned, f.busy
	f.scanned = false
	f.mu.Unlock()
	pSetWindowText.Call(uintptr(f.lbl), uintptr(unsafe.Pointer(u16(status))))
	en := uintptr(1)
	if busy {
		en = 0
	}
	for _, id := range []int{idFindAdd, idFindRescan, idFindSave} {
		pEnableWindow.Call(uintptr(f.btns[id]), en)
	}
	if !redraw {
		return
	}
	pSendMessage.Call(uintptr(f.list), lvmDeleteAllItems, 0, 0)
	for i, r := range rows {
		mod := ""
		if !r.Newest.IsZero() {
			mod = r.Newest.Local().Format("2006-01-02 15:04")
		}
		it := lvItem{Mask: 0x1, Item: int32(i), Text: u16(mod)} // LVIF_TEXT
		pSendMessage.Call(uintptr(f.list), lvmInsertItemW, 0, uintptr(unsafe.Pointer(&it)))
		for col, text := range []string{humanBytes(r.Size), fmt.Sprint(r.Files), r.Portable} {
			sub := lvItem{SubItem: int32(col + 1), Text: u16(text)}
			pSendMessage.Call(uintptr(f.list), lvmSetItemTextW, uintptr(i), uintptr(unsafe.Pointer(&sub)))
		}
		state := uint32(1 << 12) // unchecked
		if r.Checked {
			state = 2 << 12
		}
		st := lvItem{State: state, StateMask: lvisStateImageMask}
		pSendMessage.Call(uintptr(f.list), lvmSetItemState, uintptr(i), uintptr(unsafe.Pointer(&st)))
	}
}

// findChecked reads the ticks back from the list.
func (u *UI) findChecked() []FindRow {
	f := &u.find
	f.mu.Lock()
	rows := append([]FindRow(nil), f.rows...)
	f.mu.Unlock()
	n, _, _ := pSendMessage.Call(uintptr(f.list), lvmGetItemCount, 0, 0)
	for i := 0; i < int(n) && i < len(rows); i++ {
		st, _, _ := pSendMessage.Call(uintptr(f.list), lvmGetItemState, uintptr(i), lvisStateImageMask)
		rows[i].Checked = (st&lvisStateImageMask)>>12 == 2
	}
	return rows
}

func (u *UI) findProc(hwnd, m, wp, lp uintptr) uintptr {
	f := &u.find
	switch uint32(m) {
	case wmAppUpdate:
		if f.hwnd != 0 {
			u.findApply()
		}
		return 0
	case wmCommand:
		id := int(wp & 0xffff)
		if id == idFindClose {
			pDestroyWindow.Call(hwnd)
			return 0
		}
		if f.OnCommand != nil && (id == idFindAdd || id == idFindRescan || id == idFindSave) {
			f.OnCommand(id, u.findChecked())
		}
		return 0
	case wmDestroy:
		f.hwnd = 0
		return 0
	}
	r, _, _ := pDefWindowProc.Call(hwnd, m, wp, lp)
	return r
}

// PickFile shows the native "Open" dialog for an exe. "" if cancelled.
func (u *UI) PickFile(owner windows.HWND, title string) string {
	filter := utf16Multi("Programs (*.exe)", "*.exe", "All files", "*.*")
	buf := make([]uint16, 1024)
	type openFileName struct {
		StructSize    uint32
		Owner         uintptr
		Instance      uintptr
		Filter        *uint16
		CustomFilter  *uint16
		MaxCustFilter uint32
		FilterIndex   uint32
		File          *uint16
		MaxFile       uint32
		FileTitle     *uint16
		MaxFileTitle  uint32
		InitialDir    *uint16
		Title         *uint16
		Flags         uint32
		FileOffset    uint16
		FileExtension uint16
		DefExt        *uint16
		CustData      uintptr
		Hook          uintptr
		TemplateName  *uint16
		Reserved      uintptr
		Reserved2     uint32
		FlagsEx       uint32
	}
	ofn := openFileName{Owner: uintptr(owner), Filter: &filter[0], FilterIndex: 1, File: &buf[0], MaxFile: uint32(len(buf)),
		Title: u16(title), Flags: 0x1000 | 0x800 | 0x8 | 0x80000} // FILEMUSTEXIST | PATHMUSTEXIST | NOCHANGEDIR | EXPLORER
	ofn.StructSize = uint32(unsafe.Sizeof(ofn))
	if r, _, _ := pGetOpenFileName.Call(uintptr(unsafe.Pointer(&ofn))); r == 0 {
		return ""
	}
	return windows.UTF16ToString(buf)
}

// PickFolder shows the native folder picker. "" if cancelled.
func (u *UI) PickFolder(owner windows.HWND, title string) string {
	type browseInfo struct {
		Owner       uintptr
		Root        uintptr
		DisplayName *uint16
		Title       *uint16
		Flags       uint32
		Fn          uintptr
		LParam      uintptr
		Image       int32
	}
	name := make([]uint16, windows.MAX_PATH)
	bi := browseInfo{Owner: uintptr(owner), DisplayName: &name[0], Title: u16(title), Flags: 0x1 | 0x40 | 0x200} // RETURNONLYFSDIRS | NEWDIALOGSTYLE | NONEWFOLDERBUTTON
	pidl, _, _ := pSHBrowseForFolder.Call(uintptr(unsafe.Pointer(&bi)))
	if pidl == 0 {
		return ""
	}
	defer pCoTaskMemFree.Call(pidl)
	path := make([]uint16, windows.MAX_LONG_PATH)
	if r, _, _ := pSHGetPathFromIDList.Call(pidl, uintptr(unsafe.Pointer(&path[0]))); r == 0 {
		return ""
	}
	return windows.UTF16ToString(path)
}

// MenuItem is one entry of PopupMenu; Sub makes a submenu, ID 0 a separator.
type MenuItem struct {
	ID       int
	Text     string
	Disabled bool
	Sub      []MenuItem
}

// PopupMenu shows a menu at the mouse and returns the chosen ID (0 if none).
func (u *UI) PopupMenu(items []MenuItem) int {
	var build func([]MenuItem) uintptr
	build = func(items []MenuItem) uintptr {
		m, _, _ := pCreatePopupMenu.Call()
		for _, it := range items {
			switch {
			case it.Sub != nil:
				pAppendMenu.Call(m, mfString|mfPopup, build(it.Sub), uintptr(unsafe.Pointer(u16(it.Text))))
			case it.ID == 0 && it.Text == "":
				pAppendMenu.Call(m, mfSeparator, 0, 0)
			default:
				fl := uintptr(mfString)
				if it.Disabled {
					fl |= mfGrayed
				}
				pAppendMenu.Call(m, fl, uintptr(it.ID), uintptr(unsafe.Pointer(u16(it.Text))))
			}
		}
		return m
	}
	m := build(items)
	defer pDestroyMenu.Call(m) // destroys submenus too
	var pt struct{ X, Y int32 }
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	pSetForegroundWindow.Call(uintptr(u.hwnd))
	cmd, _, _ := pTrackPopupMenu.Call(m, tpmRightBtn|tpmReturnCmd, uintptr(pt.X), uintptr(pt.Y), 0, uintptr(u.hwnd), 0)
	return int(cmd)
}

func utf16Multi(parts ...string) []uint16 {
	var out []uint16
	for _, p := range parts {
		w, _ := windows.UTF16FromString(strings.ReplaceAll(p, "\x00", ""))
		out = append(out, w...) // includes the NUL
	}
	return append(out, 0)
}
