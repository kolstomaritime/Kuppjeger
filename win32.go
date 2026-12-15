//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	comctl32 = syscall.NewLazyDLL("comctl32.dll")
	comdlg32 = syscall.NewLazyDLL("comdlg32.dll")
	uxtheme  = syscall.NewLazyDLL("uxtheme.dll")
	advapi32 = syscall.NewLazyDLL("advapi32.dll")
	ole32    = syscall.NewLazyDLL("ole32.dll")
	dwmapi   = syscall.NewLazyDLL("dwmapi.dll")

	pRegisterClassExW      = user32.NewProc("RegisterClassExW")
	pCreateWindowExW       = user32.NewProc("CreateWindowExW")
	pDefWindowProcW        = user32.NewProc("DefWindowProcW")
	pGetMessageW           = user32.NewProc("GetMessageW")
	pTranslateMessage      = user32.NewProc("TranslateMessage")
	pDispatchMessageW      = user32.NewProc("DispatchMessageW")
	pIsDialogMessageW      = user32.NewProc("IsDialogMessageW")
	pPostQuitMessage       = user32.NewProc("PostQuitMessage")
	pShowWindow            = user32.NewProc("ShowWindow")
	pSendMessageW          = user32.NewProc("SendMessageW")
	pPostMessageW          = user32.NewProc("PostMessageW")
	pSetWindowTextW        = user32.NewProc("SetWindowTextW")
	pGetWindowTextW        = user32.NewProc("GetWindowTextW")
	pGetWindowTextLengthW  = user32.NewProc("GetWindowTextLengthW")
	pMoveWindow            = user32.NewProc("MoveWindow")
	pGetClientRect         = user32.NewProc("GetClientRect")
	pDestroyWindow         = user32.NewProc("DestroyWindow")
	pLoadCursorW           = user32.NewProc("LoadCursorW")
	pMessageBoxW           = user32.NewProc("MessageBoxW")
	pEnableWindow          = user32.NewProc("EnableWindow")
	pSetForegroundWindow   = user32.NewProc("SetForegroundWindow")
	pCreatePopupMenu       = user32.NewProc("CreatePopupMenu")
	pAppendMenuW           = user32.NewProc("AppendMenuW")
	pTrackPopupMenu        = user32.NewProc("TrackPopupMenu")
	pDestroyMenu           = user32.NewProc("DestroyMenu")
	pGetCursorPos          = user32.NewProc("GetCursorPos")
	pClientToScreen        = user32.NewProc("ClientToScreen")
	pScreenToClient        = user32.NewProc("ScreenToClient")
	pSetCursor             = user32.NewProc("SetCursor")
	pTrackMouseEvent       = user32.NewProc("TrackMouseEvent")
	pSetTimer              = user32.NewProc("SetTimer")
	pGetDpiForSystem       = user32.NewProc("GetDpiForSystem")
	pSetProcessDpiAwareCtx = user32.NewProc("SetProcessDpiAwarenessContext")
	pSystemParametersInfoW = user32.NewProc("SystemParametersInfoW")
	pCreateIconFromResEx   = user32.NewProc("CreateIconFromResourceEx")
	pIsWindowVisible       = user32.NewProc("IsWindowVisible")
	pFindWindowW           = user32.NewProc("FindWindowW")
	pSetFocus              = user32.NewProc("SetFocus")
	pGetSysColorBrush      = user32.NewProc("GetSysColorBrush")
	pGetSysColor           = user32.NewProc("GetSysColor")
	pIsIconic              = user32.NewProc("IsIconic")
	pGetWindowRect         = user32.NewProc("GetWindowRect")
	pGetSystemMetrics      = user32.NewProc("GetSystemMetrics")
	pBeginPaint            = user32.NewProc("BeginPaint")
	pEndPaint              = user32.NewProc("EndPaint")
	pFillRect              = user32.NewProc("FillRect")
	pInvalidateRect        = user32.NewProc("InvalidateRect")
	pDrawTextW             = user32.NewProc("DrawTextW")

	pCreateFontIndirectW = gdi32.NewProc("CreateFontIndirectW")
	pCreateSolidBrush    = gdi32.NewProc("CreateSolidBrush")
	pSetBkMode           = gdi32.NewProc("SetBkMode")
	pSetBkColor          = gdi32.NewProc("SetBkColor")
	pSetTextColor        = gdi32.NewProc("SetTextColor")
	pSelectObject        = gdi32.NewProc("SelectObject")
	pCreatePen           = gdi32.NewProc("CreatePen")
	pMoveToEx            = gdi32.NewProc("MoveToEx")
	pLineTo              = gdi32.NewProc("LineTo")
	pDeleteObject        = gdi32.NewProc("DeleteObject")
	pEllipse             = gdi32.NewProc("Ellipse")

	pGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")
	pCreateActCtxW    = kernel32.NewProc("CreateActCtxW")
	pActivateActCtx   = kernel32.NewProc("ActivateActCtx")
	pCreateMutexW     = kernel32.NewProc("CreateMutexW")
	pReleaseMutex     = kernel32.NewProc("ReleaseMutex")
	pCloseHandle      = kernel32.NewProc("CloseHandle")
	pWaitForSingleObj = kernel32.NewProc("WaitForSingleObject")

	pShellNotifyIconW                = shell32.NewProc("Shell_NotifyIconW")
	pShellExecuteW                   = shell32.NewProc("ShellExecuteW")
	pSHGetKnownFolderPath            = shell32.NewProc("SHGetKnownFolderPath")
	pSetCurrentProcessAppUserModelID = shell32.NewProc("SetCurrentProcessExplicitAppUserModelID")

	pInitCommonControlsEx = comctl32.NewProc("InitCommonControlsEx")
	pGetOpenFileNameW     = comdlg32.NewProc("GetOpenFileNameW")
	pSetWindowTheme       = uxtheme.NewProc("SetWindowTheme")
	pCoTaskMemFree        = ole32.NewProc("CoTaskMemFree")
	pDwmSetWindowAttr     = dwmapi.NewProc("DwmSetWindowAttribute")

	pRegCreateKeyExW  = advapi32.NewProc("RegCreateKeyExW")
	pRegSetValueExW   = advapi32.NewProc("RegSetValueExW")
	pRegDeleteValueW  = advapi32.NewProc("RegDeleteValueW")
	pRegDeleteKeyW    = advapi32.NewProc("RegDeleteKeyW")
	pRegQueryValueExW = advapi32.NewProc("RegQueryValueExW")
	pRegOpenKeyExW    = advapi32.NewProc("RegOpenKeyExW")
	pRegCloseKey      = advapi32.NewProc("RegCloseKey")
)

const (
	WS_OVERLAPPEDWINDOW = 0x00CF0000
	WS_POPUP            = 0x80000000
	WS_CAPTION          = 0x00C00000
	WS_SYSMENU          = 0x00080000
	WS_CHILD            = 0x40000000
	WS_VISIBLE          = 0x10000000
	WS_TABSTOP          = 0x00010000
	WS_GROUP            = 0x00020000
	WS_BORDER           = 0x00800000
	WS_VSCROLL          = 0x00200000
	WS_CLIPCHILDREN     = 0x02000000
	WS_CLIPSIBLINGS     = 0x04000000
	WS_EX_CLIENTEDGE    = 0x00000200
	WS_EX_DLGMODALFRAME = 0x00000001
	WS_EX_CONTROLPARENT = 0x00010000

	CW_USEDEFAULT = 0x80000000

	WM_CREATE          = 0x0001
	WM_DESTROY         = 0x0002
	WM_SIZE            = 0x0005
	WM_SETFOCUS        = 0x0007
	WM_PAINT           = 0x000F
	WM_CLOSE           = 0x0010
	WM_QUERYENDSESSION = 0x0011
	WM_ERASEBKGND      = 0x0014
	WM_GETMINMAXINFO   = 0x0024
	WM_SETFONT         = 0x0030
	WM_NOTIFY          = 0x004E
	WM_CONTEXTMENU     = 0x007B
	WM_COMMAND         = 0x0111
	WM_TIMER           = 0x0113
	WM_CTLCOLOREDIT    = 0x0133
	WM_CTLCOLORLISTBOX = 0x0134
	WM_CTLCOLORBTN     = 0x0135
	WM_CTLCOLORSTATIC  = 0x0138
	WM_LBUTTONUP       = 0x0202
	WM_SETCURSOR       = 0x0020
	WM_MOUSEMOVE       = 0x0200
	WM_MOUSELEAVE      = 0x02A3
	WM_LBUTTONDBLCLK   = 0x0203
	WM_RBUTTONUP       = 0x0205
	WM_USER            = 0x0400
	WM_APP             = 0x8000

	SW_HIDE            = 0
	SW_SHOWNORMAL      = 1
	SW_SHOW            = 5
	SW_RESTORE         = 9
	SW_SHOWMINNOACTIVE = 7

	BS_PUSHBUTTON    = 0x0
	BS_DEFPUSHBUTTON = 0x1
	BS_AUTOCHECKBOX  = 0x3
	BS_GROUPBOX      = 0x7
	BN_CLICKED       = 0
	BM_GETCHECK      = 0x00F0
	BM_SETCHECK      = 0x00F1

	ES_LEFT            = 0x0
	ES_MULTILINE       = 0x4
	ES_AUTOVSCROLL     = 0x40
	ES_AUTOHSCROLL     = 0x80
	ES_PASSWORD        = 0x20
	EM_SETPASSWORDCHAR = 0x00CC
	EM_GETPASSWORDCHAR = 0x00D2
	ES_READONLY        = 0x800
	ES_NUMBER          = 0x2000
	ES_UPPERCASE       = 0x0008
	CB_GETCOUNT        = 0x0146
	EM_SETCUEBANNER    = 0x1501
	EM_SETSEL          = 0x00B1
	EM_SCROLLCARET     = 0x00B7

	CB_SHOWDROPDOWN    = 0x14F
	CB_SETDROPPEDWIDTH = 0x160
	SS_NOPREFIX        = 0x80
	SS_LEFT            = 0x0
	SS_NOTIFY          = 0x100
	SS_ENDELLIPSIS     = 0x4000

	CBS_DROPDOWNLIST = 0x3
	CB_ADDSTRING     = 0x0143
	CB_GETCURSEL     = 0x0147
	CB_SETCURSEL     = 0x014E
	CB_RESETCONTENT  = 0x014B
	CBN_SELCHANGE    = 1

	MB_OK           = 0x0
	MB_OKCANCEL     = 0x1
	MB_YESNO        = 0x4
	MB_ICONERROR    = 0x10
	MB_ICONQUESTION = 0x20
	MB_ICONWARNING  = 0x30
	MB_ICONINFO     = 0x40
	IDOK            = 1
	IDYES           = 6

	MF_STRING       = 0x0
	MF_SEPARATOR    = 0x800
	MF_GRAYED       = 0x1
	TPM_RIGHTBUTTON = 0x2
	TPM_RETURNCMD   = 0x100

	// list view
	LVS_REPORT                   = 0x1
	LVS_SINGLESEL                = 0x4
	LVS_SHOWSELALWAYS            = 0x8
	LVM_FIRST                    = 0x1000
	LVM_DELETEALLITEMS           = LVM_FIRST + 9
	LVM_GETNEXTITEM              = LVM_FIRST + 12
	LVM_SETCOLUMNWIDTH           = LVM_FIRST + 30
	LVM_SETEXTENDEDLISTVIEWSTYLE = LVM_FIRST + 54
	LVM_INSERTITEMW              = LVM_FIRST + 77
	LVM_SETITEMTEXTW             = LVM_FIRST + 116
	LVM_INSERTCOLUMNW            = LVM_FIRST + 97
	LVM_GETITEMCOUNT             = LVM_FIRST + 4
	LVM_SETITEMSTATE             = LVM_FIRST + 43
	LVM_ENSUREVISIBLE            = LVM_FIRST + 19
	LVM_GETTOPINDEX              = LVM_FIRST + 39
	LVM_GETCOUNTPERPAGE          = LVM_FIRST + 40
	LVS_EX_GRIDLINES             = 0x1
	LVS_EX_FULLROWSELECT         = 0x20
	LVS_EX_DOUBLEBUFFER          = 0x10000
	LVS_EX_LABELTIP              = 0x4000
	LVCF_FMT                     = 0x1
	LVCF_WIDTH                   = 0x2
	LVCF_TEXT                    = 0x4
	LVCFMT_LEFT                  = 0
	LVCFMT_RIGHT                 = 1
	LVIF_TEXT                    = 0x1
	LVIF_PARAM                   = 0x4
	LVIF_STATE                   = 0x8
	LVIS_SELECTED                = 0x2
	LVIS_FOCUSED                 = 0x1
	LVNI_SELECTED                = 0x2
	NM_CLICK                     = -2
	NM_DBLCLK                    = -3
	NM_RCLICK                    = -5
	NM_CUSTOMDRAW                = -12
	LVN_COLUMNCLICK              = -108
	LVN_ITEMCHANGED              = -101
	CDDS_PREPAINT                = 0x1
	CDDS_ITEMPREPAINT            = 0x10001
	CDRF_DODEFAULT               = 0x0
	CDRF_NEWFONT                 = 0x2
	CDRF_NOTIFYITEMDRAW          = 0x20

	// tab control
	TCM_FIRST       = 0x1300
	TCM_INSERTITEMW = TCM_FIRST + 62
	TCM_GETCURSEL   = TCM_FIRST + 11
	TCM_SETCURSEL   = TCM_FIRST + 12
	TCIF_TEXT       = 0x1
	TCN_SELCHANGE   = -551

	// status bar
	SB_SETTEXTW    = WM_USER + 11
	SB_SETPARTS    = WM_USER + 4
	SBARS_SIZEGRIP = 0x100

	// tray
	NIM_ADD              = 0
	NIM_MODIFY           = 1
	NIM_DELETE           = 2
	NIM_SETVERSION       = 4
	NIF_MESSAGE          = 0x1
	NIF_ICON             = 0x2
	NIF_TIP              = 0x4
	NIF_INFO             = 0x10
	NIF_SHOWTIP          = 0x80
	NIIF_INFO            = 0x1
	NIIF_USER            = 0x4
	NIIF_LARGE_ICON      = 0x20
	NIN_SELECT           = WM_USER + 0
	NIN_BALLOONUSERCLICK = WM_USER + 5
	NIN_KEYSELECT        = WM_USER + 1

	COLOR_WINDOW            = 5
	COLOR_BTNFACE           = 15
	COLOR_GRAYTEXT          = 17
	TRANSPARENT             = 1
	SPI_GETNONCLIENTMETRICS = 0x29
	DT_LEFT                 = 0
	DT_WORDBREAK            = 0x10
	DT_NOPREFIX             = 0x800
)

type WNDCLASSEX struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type POINT struct{ X, Y int32 }
type RECT struct{ Left, Top, Right, Bottom int32 }

type MSG struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      POINT
	_       uint32
}

type NMHDR struct {
	HwndFrom uintptr
	IdFrom   uintptr
	Code     int32
}

type NMITEMACTIVATE struct {
	Hdr      NMHDR
	Item     int32
	SubItem  int32
	NewState uint32
	OldState uint32
	Changed  uint32
	Action   POINT
	LParam   uintptr
	KeyFlags uint32
}

type NMLISTVIEW struct {
	Hdr      NMHDR
	Item     int32
	SubItem  int32
	NewState uint32
	OldState uint32
	Changed  uint32
	Action   POINT
	LParam   uintptr
}

type NMLVCUSTOMDRAW struct {
	Hdr        NMHDR
	DrawStage  uint32
	Hdc        uintptr
	Rc         RECT
	ItemSpec   uintptr
	ItemState  uint32
	ItemLParam uintptr
	ClrText    uint32
	ClrTextBk  uint32
	SubItem    int32
}

type LVCOLUMN struct {
	Mask      uint32
	Fmt       int32
	Cx        int32
	Text      *uint16
	TextMax   int32
	SubItem   int32
	Image     int32
	Order     int32
	CxMin     int32
	CxDefault int32
	CxIdeal   int32
}

type LVITEM struct {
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
	GroupId   int32
	Columns   uint32
	PuColumns uintptr
	PiColFmt  uintptr
	Group     int32
}

type TCITEM struct {
	Mask      uint32
	State     uint32
	StateMask uint32
	Text      *uint16
	TextMax   int32
	Image     int32
	LParam    uintptr
}

type NOTIFYICONDATA struct {
	CbSize          uint32
	Wnd             uintptr
	ID              uint32
	Flags           uint32
	CallbackMessage uint32
	Icon            uintptr
	Tip             [128]uint16
	State           uint32
	StateMask       uint32
	Info            [256]uint16
	Version         uint32
	InfoTitle       [64]uint16
	InfoFlags       uint32
	GuidItem        [16]byte
	BalloonIcon     uintptr
}

type LOGFONT struct {
	Height         int32
	Width          int32
	Escapement     int32
	Orientation    int32
	Weight         int32
	Italic         byte
	Underline      byte
	StrikeOut      byte
	CharSet        byte
	OutPrecision   byte
	ClipPrecision  byte
	Quality        byte
	PitchAndFamily byte
	FaceName       [32]uint16
}

type NONCLIENTMETRICS struct {
	CbSize            uint32
	BorderWidth       int32
	ScrollWidth       int32
	ScrollHeight      int32
	CaptionWidth      int32
	CaptionHeight     int32
	CaptionFont       LOGFONT
	SmCaptionWidth    int32
	SmCaptionHeight   int32
	SmCaptionFont     LOGFONT
	MenuWidth         int32
	MenuHeight        int32
	MenuFont          LOGFONT
	StatusFont        LOGFONT
	MessageFont       LOGFONT
	PaddedBorderWidth int32
}

type ACTCTX struct {
	CbSize                uint32
	Flags                 uint32
	Source                *uint16
	ProcessorArchitecture uint16
	LangId                uint16
	AssemblyDirectory     *uint16
	ResourceName          *uint16
	ApplicationName       *uint16
	Module                uintptr
}

type OPENFILENAME struct {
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
	FnHook        uintptr
	TemplateName  *uint16
	PvReserved    uintptr
	DwReserved    uint32
	FlagsEx       uint32
}

type PAINTSTRUCT struct {
	Hdc         uintptr
	Erase       int32
	RcPaint     RECT
	Restore     int32
	IncUpdate   int32
	RgbReserved [32]byte
}

type MINMAXINFO struct {
	Reserved     POINT
	MaxSize      POINT
	MaxPosition  POINT
	MinTrackSize POINT
	MaxTrackSize POINT
}

func u16(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func sendMsg(h uintptr, msg uint32, w, l uintptr) uintptr {
	r, _, _ := pSendMessageW.Call(h, uintptr(msg), w, l)
	return r
}

func postMsg(h uintptr, msg uint32, w, l uintptr) {
	pPostMessageW.Call(h, uintptr(msg), w, l)
}

func setText(h uintptr, s string) { pSetWindowTextW.Call(h, uintptr(unsafe.Pointer(u16(s)))) }

func getText(h uintptr) string {
	n, _, _ := pGetWindowTextLengthW.Call(h)
	buf := make([]uint16, n+1)
	pGetWindowTextW.Call(h, uintptr(unsafe.Pointer(&buf[0])), n+1)
	return syscall.UTF16ToString(buf)
}

func moveWin(h uintptr, x, y, w, hgt int) {
	pMoveWindow.Call(h, uintptr(x), uintptr(y), uintptr(w), uintptr(hgt), 1)
}

func showWin(h uintptr, cmd int) { pShowWindow.Call(h, uintptr(cmd)) }

func enableWin(h uintptr, on bool) {
	v := uintptr(0)
	if on {
		v = 1
	}
	pEnableWindow.Call(h, v)
}

func isChecked(h uintptr) bool { return sendMsg(h, BM_GETCHECK, 0, 0) == 1 }
func setChecked(h uintptr, on bool) {
	v := uintptr(0)
	if on {
		v = 1
	}
	sendMsg(h, BM_SETCHECK, v, 0)
}

func msgBox(owner uintptr, text, title string, flags uint32) int {
	r, _, _ := pMessageBoxW.Call(owner, uintptr(unsafe.Pointer(u16(text))), uintptr(unsafe.Pointer(u16(title))), uintptr(flags))
	return int(r)
}

func shellOpen(target string) {
	pShellExecuteW.Call(0, uintptr(unsafe.Pointer(u16("open"))), uintptr(unsafe.Pointer(u16(target))), 0, 0, SW_SHOWNORMAL)
}

func clientRect(h uintptr) RECT {
	var r RECT
	pGetClientRect.Call(h, uintptr(unsafe.Pointer(&r)))
	return r
}

func rgb(r, g, b byte) uint32 { return uint32(r) | uint32(g)<<8 | uint32(b)<<16 }

// knownFolder returns a Windows known folder path (Documents, Downloads, ...).
func knownFolder(guid [16]byte) string {
	var p *uint16
	r, _, _ := pSHGetKnownFolderPath.Call(uintptr(unsafe.Pointer(&guid[0])), 0, 0, uintptr(unsafe.Pointer(&p)))
	if r != 0 || p == nil {
		return ""
	}
	defer pCoTaskMemFree.Call(uintptr(unsafe.Pointer(p)))
	return utf16PtrToString(p)
}

func utf16PtrToString(p *uint16) string {
	if p == nil {
		return ""
	}
	var s []uint16
	for ptr := unsafe.Pointer(p); ; ptr = unsafe.Add(ptr, 2) {
		c := *(*uint16)(ptr)
		if c == 0 {
			break
		}
		s = append(s, c)
	}
	return syscall.UTF16ToString(s)
}

func guid(d1 uint32, d2, d3 uint16, d4 [8]byte) [16]byte {
	var g [16]byte
	g[0], g[1], g[2], g[3] = byte(d1), byte(d1>>8), byte(d1>>16), byte(d1>>24)
	g[4], g[5] = byte(d2), byte(d2>>8)
	g[6], g[7] = byte(d3), byte(d3>>8)
	copy(g[8:], d4[:])
	return g
}

var (
	folderDocuments = guid(0xFDD39AD0, 0x238F, 0x46AF, [8]byte{0xAD, 0xB4, 0x6C, 0x85, 0x48, 0x03, 0x69, 0xC7})
	folderDownloads = guid(0x374DE290, 0x123F, 0x4565, [8]byte{0x91, 0x64, 0x39, 0xC4, 0x92, 0x5E, 0x46, 0x7B})
	folderLocalApp  = guid(0xF1B32785, 0x6FBA, 0x4FCF, [8]byte{0x9D, 0x55, 0x7B, 0x8E, 0x7F, 0x15, 0x70, 0x91})
	folderPrograms  = guid(0xA77F5D77, 0x2E2B, 0x44C3, [8]byte{0xA6, 0xA2, 0xAB, 0xA6, 0x01, 0x05, 0x4A, 0x51})
	folderDesktop   = guid(0xB4BFCC3A, 0xDB2C, 0x424C, [8]byte{0xB0, 0x29, 0x7F, 0xE9, 0x9A, 0x87, 0xC6, 0x41})
)

// Registry (HKEY_CURRENT_USER only; no admin rights needed)
const hkcu = 0x80000001

func regSetString(path, name, value string) error {
	var key uintptr
	r, _, _ := pRegCreateKeyExW.Call(hkcu, uintptr(unsafe.Pointer(u16(path))), 0, 0, 0, 0x20006 /*KEY_WRITE*/, 0, uintptr(unsafe.Pointer(&key)), 0)
	if r != 0 {
		return syscall.Errno(r)
	}
	defer pRegCloseKey.Call(key)
	v, _ := syscall.UTF16FromString(value)
	r, _, _ = pRegSetValueExW.Call(key, uintptr(unsafe.Pointer(u16(name))), 0, 1 /*REG_SZ*/, uintptr(unsafe.Pointer(&v[0])), uintptr(len(v)*2))
	if r != 0 {
		return syscall.Errno(r)
	}
	return nil
}

func regSetDWORD(path, name string, value uint32) error {
	var key uintptr
	r, _, _ := pRegCreateKeyExW.Call(hkcu, uintptr(unsafe.Pointer(u16(path))), 0, 0, 0, 0x20006, 0, uintptr(unsafe.Pointer(&key)), 0)
	if r != 0 {
		return syscall.Errno(r)
	}
	defer pRegCloseKey.Call(key)
	r, _, _ = pRegSetValueExW.Call(key, uintptr(unsafe.Pointer(u16(name))), 0, 4 /*REG_DWORD*/, uintptr(unsafe.Pointer(&value)), 4)
	if r != 0 {
		return syscall.Errno(r)
	}
	return nil
}

func regGetString(path, name string) string {
	var key uintptr
	if r, _, _ := pRegOpenKeyExW.Call(hkcu, uintptr(unsafe.Pointer(u16(path))), 0, 0x20019 /*KEY_READ*/, uintptr(unsafe.Pointer(&key))); r != 0 {
		return ""
	}
	defer pRegCloseKey.Call(key)
	buf := make([]uint16, 2048)
	size := uint32(len(buf) * 2)
	var typ uint32
	if r, _, _ := pRegQueryValueExW.Call(key, uintptr(unsafe.Pointer(u16(name))), 0, uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))); r != 0 {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

func regDeleteValue(path, name string) {
	var key uintptr
	if r, _, _ := pRegOpenKeyExW.Call(hkcu, uintptr(unsafe.Pointer(u16(path))), 0, 0x20006, uintptr(unsafe.Pointer(&key))); r != 0 {
		return
	}
	defer pRegCloseKey.Call(key)
	pRegDeleteValueW.Call(key, uintptr(unsafe.Pointer(u16(name))))
}

func regDeleteKey(path string) { pRegDeleteKeyW.Call(hkcu, uintptr(unsafe.Pointer(u16(path)))) }

var (
	gdiplus = syscall.NewLazyDLL("gdiplus.dll")

	pSetWindowLongPtrW   = user32.NewProc("SetWindowLongPtrW")
	pGetWindowLongPtrW   = user32.NewProc("GetWindowLongPtrW")
	pOpenClipboard       = user32.NewProc("OpenClipboard")
	pCloseClipboard      = user32.NewProc("CloseClipboard")
	pGetClipboardData    = user32.NewProc("GetClipboardData")
	pKillTimer           = user32.NewProc("KillTimer")
	pRedrawWindow        = user32.NewProc("RedrawWindow")
	pGetDlgCtrlID        = user32.NewProc("GetDlgCtrlID")
	pFrameRect           = user32.NewProc("FrameRect")
	pCreateCompatibleDC  = gdi32.NewProc("CreateCompatibleDC")
	pCreateCompatibleBmp = gdi32.NewProc("CreateCompatibleBitmap")
	pBitBlt              = gdi32.NewProc("BitBlt")
	pDeleteDC            = gdi32.NewProc("DeleteDC")
	pGetTextExtentW      = gdi32.NewProc("GetTextExtentPoint32W")
	pGlobalLock          = kernel32.NewProc("GlobalLock")
	pGlobalUnlock        = kernel32.NewProc("GlobalUnlock")
	pGetProcAddress      = kernel32.NewProc("GetProcAddress")
	pImageListCreate     = comctl32.NewProc("ImageList_Create")
	pImageListDestroy    = comctl32.NewProc("ImageList_Destroy")
	pChooseColorW        = comdlg32.NewProc("ChooseColorW")

	pGdiplusStartup      = gdiplus.NewProc("GdiplusStartup")
	pGdipCreateFromHDC   = gdiplus.NewProc("GdipCreateFromHDC")
	pGdipDeleteGraphics  = gdiplus.NewProc("GdipDeleteGraphics")
	pGdipSetSmoothing    = gdiplus.NewProc("GdipSetSmoothingMode")
	pGdipCreatePen1      = gdiplus.NewProc("GdipCreatePen1")
	pGdipDeletePen       = gdiplus.NewProc("GdipDeletePen")
	pGdipDrawLinesI      = gdiplus.NewProc("GdipDrawLinesI")
	pGdipCreateSolidFill = gdiplus.NewProc("GdipCreateSolidFill")
	pGdipDeleteBrush     = gdiplus.NewProc("GdipDeleteBrush")
	pGdipFillRectI       = gdiplus.NewProc("GdipFillRectangleI")
	pGdipFillEllipseI    = gdiplus.NewProc("GdipFillEllipseI")
	pGdipFillPolygonI    = gdiplus.NewProc("GdipFillPolygonI")
	pGdipFillPieI        = gdiplus.NewProc("GdipFillPieI")
)

const (
	WM_DRAWITEM        = 0x002B
	WM_THEMECHANGED    = 0x031A
	WM_SETTINGCHANGE   = 0x001A
	WM_VSCROLL         = 0x0115
	BS_OWNERDRAW       = 0xB
	EN_CHANGE          = 0x0300
	STN_CLICKED        = 0
	SS_CENTERIMAGE     = 0x200
	SS_RIGHT           = 0x2
	GWL_STYLE          = -16
	ODS_SELECTED       = 0x1
	ODS_FOCUS          = 0x10
	LVM_SETBKCOLOR     = LVM_FIRST + 1
	LVM_SETIMAGELIST   = LVM_FIRST + 3
	LVM_GETHEADER      = LVM_FIRST + 31
	LVM_GETCOLUMNWIDTH = LVM_FIRST + 29
	LVM_SETTEXTCOLOR   = LVM_FIRST + 36
	LVM_SETTEXTBKCOLOR = LVM_FIRST + 38
	MF_CHECKED         = 0x8
	DT_CENTER          = 0x1
	DT_RIGHT           = 0x2
	DT_VCENTER         = 0x4
	DT_SINGLELINE      = 0x20
	DT_END_ELLIPSIS    = 0x8000

	TV_FIRST             = 0x1100
	TVM_INSERTITEMW      = TV_FIRST + 50
	TVM_DELETEITEM       = TV_FIRST + 1
	TVM_EXPAND           = TV_FIRST + 2
	TVM_GETITEMSTATE     = TV_FIRST + 39
	TVM_SETBKCOLOR       = TV_FIRST + 29
	TVM_SETTEXTCOLOR     = TV_FIRST + 30
	TVM_SETLINECOLOR     = TV_FIRST + 40
	TVM_SETEXTENDEDSTYLE = TV_FIRST + 44
	TVS_HASBUTTONS       = 0x1
	TVS_HASLINES         = 0x2
	TVS_LINESATROOT      = 0x4
	TVS_SHOWSELALWAYS    = 0x20
	TVS_CHECKBOXES       = 0x100
	TVS_FULLROWSELECT    = 0x1000
	TVIF_TEXT            = 0x1
	TVIF_PARAM           = 0x4
	TVIF_STATE           = 0x8
	TVIS_STATEIMAGEMASK  = 0xF000
	TVN_ITEMCHANGEDW     = -419
	TVE_EXPAND           = 2
	TVS_EX_DOUBLEBUFFER  = 0x4
)

var tviRoot = ^uintptr(0xFFFF) // TVI_ROOT = (HTREEITEM)-0x10000
var tviLast = ^uintptr(0xFFFD) // TVI_LAST = (HTREEITEM)-0xFFFE

type TVITEMEX struct {
	Mask          uint32
	HItem         uintptr
	State         uint32
	StateMask     uint32
	Text          *uint16
	TextMax       int32
	Image         int32
	SelectedImage int32
	Children      int32
	LParam        uintptr
	Integral      int32
	StateEx       uint32
	Hwnd          uintptr
	ExpandedImage int32
	Reserved      int32
}

type TVINSERTSTRUCT struct {
	Parent      uintptr
	InsertAfter uintptr
	Item        TVITEMEX
}

type NMTVITEMCHANGE struct {
	Hdr      NMHDR
	Changed  uint32
	HItem    uintptr
	StateNew uint32
	StateOld uint32
	LParam   uintptr
}

type DRAWITEMSTRUCT struct {
	CtlType    uint32
	CtlID      uint32
	ItemID     uint32
	ItemAction uint32
	ItemState  uint32
	HwndItem   uintptr
	Hdc        uintptr
	RcItem     RECT
	ItemData   uintptr
}

type CHOOSECOLOR struct {
	StructSize   uint32
	Owner        uintptr
	Instance     uintptr
	Result       uint32
	CustColors   *[16]uint32
	Flags        uint32
	CustData     uintptr
	Hook         uintptr
	TemplateName *uint16
}

func regGetDWORD(path, name string) (uint32, bool) {
	var key uintptr
	if r, _, _ := pRegOpenKeyExW.Call(hkcu, uintptr(unsafe.Pointer(u16(path))), 0, 0x20019, uintptr(unsafe.Pointer(&key))); r != 0 {
		return 0, false
	}
	defer pRegCloseKey.Call(key)
	var v, typ uint32
	size := uint32(4)
	if r, _, _ := pRegQueryValueExW.Call(key, uintptr(unsafe.Pointer(u16(name))), 0, uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&v)), uintptr(unsafe.Pointer(&size))); r != 0 {
		return 0, false
	}
	return v, true
}

func clipboardText() string {
	if r, _, _ := pOpenClipboard.Call(0); r == 0 {
		return ""
	}
	defer pCloseClipboard.Call()
	h, _, _ := pGetClipboardData.Call(13) // CF_UNICODETEXT
	if h == 0 {
		return ""
	}
	p, _, _ := pGlobalLock.Call(h)
	if p == 0 {
		return ""
	}
	defer pGlobalUnlock.Call(h)
	return utf16PtrToString((*uint16)(unsafe.Pointer(p)))
}

func textWidth(hdc uintptr, s string) int {
	u, _ := syscall.UTF16FromString(s)
	var sz struct{ CX, CY int32 }
	pGetTextExtentW.Call(hdc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&sz)))
	return int(sz.CX)
}

func drawText(hdc uintptr, s string, r RECT, flags uint32) {
	u, _ := syscall.UTF16FromString(s)
	pDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&r)), uintptr(flags|DT_NOPREFIX))
}

func fillRect(hdc uintptr, r RECT, color uint32) {
	b, _, _ := pCreateSolidBrush.Call(uintptr(color))
	pFillRect.Call(hdc, uintptr(unsafe.Pointer(&r)), b)
	pDeleteObject.Call(b)
}
