//go:build windows

package main

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"unsafe"
)

type Col struct {
	Title string
	Width int // logical width (scaled by DPI and text size)
	Right bool
}

type Row struct {
	Key   string
	Cells []string
	Sort  []float64 // numeric sort value per column; NaN = sort by text
	Bg    uint32    // 0 = default background
	Gray  bool
}

type ListView struct {
	h        uintptr
	id       string // for saved column settings
	cols     []Col
	rows     []Row
	sortCol  int
	sortDesc bool
	noSort   bool
	sig      string
	imgList  uintptr
	theme    *Theme
}

func (a *App) newListView(page int, id string, cols []Col, sortCol int, desc bool) *ListView {
	return a.newListViewOn(a.hwnd, page, id, cols, sortCol, desc)
}

func (a *App) newListViewOn(parent uintptr, page int, id string, cols []Col, sortCol int, desc bool) *ListView {
	var h uintptr
	if parent == a.hwnd {
		h = a.ctl(page, -1, kList, "SysListView32", "", WS_TABSTOP|LVS_REPORT|LVS_SINGLESEL|LVS_SHOWSELALWAYS, WS_EX_CLIENTEDGE, 0)
	} else {
		h = createChild(parent, "SysListView32", "", WS_VISIBLE|WS_TABSTOP|LVS_REPORT|LVS_SINGLESEL|LVS_SHOWSELALWAYS, WS_EX_CLIENTEDGE, 0, a.font)
	}
	subclassList(h)
	lv := &ListView{h: h, id: id, cols: cols, sortCol: sortCol, sortDesc: desc}
	for i, c := range cols {
		col := LVCOLUMN{Mask: LVCF_TEXT | LVCF_WIDTH | LVCF_FMT, Cx: int32(a.px(c.Width)), Text: u16(c.Title)}
		if c.Right {
			col.Fmt = LVCFMT_RIGHT
		}
		sendMsg(h, LVM_INSERTCOLUMNW, uintptr(i), uintptr(unsafe.Pointer(&col)))
	}
	a.lists = append(a.lists, lv)
	a.styleList(lv)
	return lv
}

// styleList applies grid lines, row spacing, colours and column widths.
func (a *App) styleList(lv *ListView) {
	look := a.look()
	ex := uintptr(LVS_EX_FULLROWSELECT | LVS_EX_DOUBLEBUFFER | LVS_EX_LABELTIP)
	if look.Grid {
		ex |= LVS_EX_GRIDLINES
	}
	sendMsg(lv.h, LVM_SETEXTENDEDLISTVIEWSTYLE, 0xFFFFFFFF, ex)
	fh := a.fontPx()
	rowH := fh + a.px(10)
	switch look.Density {
	case "compact":
		rowH = fh + a.px(4)
	case "roomy":
		rowH = fh + a.px(18)
	}
	il, _, _ := pImageListCreate.Call(1, uintptr(rowH), 0x20, 1, 0)
	sendMsg(lv.h, LVM_SETIMAGELIST, 1 /*LVSIL_SMALL*/, il)
	if lv.imgList != 0 {
		pImageListDestroy.Call(lv.imgList)
	}
	lv.imgList = il
	lv.theme = a.theme
	themeControl(lv.h, kList, a.theme)
	if lv.id != "" {
		for i, c := range lv.cols {
			key := lv.id + ":" + c.Title
			w := a.px(c.Width)
			if lw, ok := look.Widths[key]; ok && lw > 0 {
				w = a.px(lw)
			}
			if look.Hidden[key] {
				w = 0
			}
			sendMsg(lv.h, LVM_SETCOLUMNWIDTH, uintptr(i), uintptr(w))
		}
	}
	pInvalidateRect.Call(lv.h, 0, 1)
}

// rememberWidths stores column widths the user dragged. Call with st.mu held.
func (a *App) rememberWidths(look *Appearance) {
	for _, lv := range a.lists {
		if lv.id == "" {
			continue
		}
		for i, c := range lv.cols {
			key := lv.id + ":" + c.Title
			if look.Hidden[key] {
				continue
			}
			w := int(sendMsg(lv.h, LVM_GETCOLUMNWIDTH, uintptr(i), 0))
			if w > 0 {
				lw := int(math.Round(float64(w) / a.scale))
				if lw != c.Width {
					look.Widths[key] = lw
				} else {
					delete(look.Widths, key)
				}
			}
		}
	}
}

func (lv *ListView) sortRows() {
	if lv.noSort {
		return
	}
	c := lv.sortCol
	sort.SliceStable(lv.rows, func(i, j int) bool {
		a, b := lv.rows[i], lv.rows[j]
		var less bool
		if c < len(a.Sort) && c < len(b.Sort) && !math.IsNaN(a.Sort[c]) && !math.IsNaN(b.Sort[c]) {
			if a.Sort[c] == b.Sort[c] {
				return false
			}
			less = a.Sort[c] < b.Sort[c]
		} else {
			x, y := strings.ToLower(a.Cells[c]), strings.ToLower(b.Cells[c])
			if x == y {
				return false
			}
			less = x < y
		}
		if lv.sortDesc {
			return !less
		}
		return less
	})
}

// SetRows replaces the contents, keeping the sort order, selection and scroll position.
func (lv *ListView) SetRows(rows []Row) {
	lv.rows = rows
	lv.sortRows()
	var sb strings.Builder
	for _, r := range lv.rows {
		sb.WriteString(r.Key)
		sb.WriteString(strings.Join(r.Cells, "\x1f"))
		sb.WriteString(strconv.FormatUint(uint64(r.Bg), 16))
		if r.Gray {
			sb.WriteByte('g')
		}
		sb.WriteByte('\x1e')
	}
	sig := sb.String()
	if sig == lv.sig {
		return
	}
	lv.sig = sig
	selKey := lv.Selected()
	top := int(sendMsg(lv.h, LVM_GETTOPINDEX, 0, 0))
	sendMsg(lv.h, 0x000B /*WM_SETREDRAW*/, 0, 0)
	sendMsg(lv.h, LVM_DELETEALLITEMS, 0, 0)
	for i, r := range lv.rows {
		it := LVITEM{Mask: LVIF_TEXT | LVIF_PARAM, Item: int32(i), Text: u16(r.Cells[0]), LParam: uintptr(i)}
		sendMsg(lv.h, LVM_INSERTITEMW, 0, uintptr(unsafe.Pointer(&it)))
		for c := 1; c < len(r.Cells); c++ {
			sub := LVITEM{SubItem: int32(c), Text: u16(r.Cells[c])}
			sendMsg(lv.h, LVM_SETITEMTEXTW, uintptr(i), uintptr(unsafe.Pointer(&sub)))
		}
	}
	for i, r := range lv.rows {
		if selKey != "" && r.Key == selKey {
			st := LVITEM{StateMask: LVIS_SELECTED | LVIS_FOCUSED, State: LVIS_SELECTED | LVIS_FOCUSED}
			sendMsg(lv.h, LVM_SETITEMSTATE, uintptr(i), uintptr(unsafe.Pointer(&st)))
		}
	}
	if top > 0 && len(lv.rows) > 0 {
		per := int(sendMsg(lv.h, LVM_GETCOUNTPERPAGE, 0, 0))
		last := top + per - 1
		if last >= len(lv.rows) {
			last = len(lv.rows) - 1
		}
		sendMsg(lv.h, LVM_ENSUREVISIBLE, uintptr(last), 0)
	}
	sendMsg(lv.h, 0x000B, 1, 0)
	pInvalidateRect.Call(lv.h, 0, 1)
}

func (lv *ListView) selIndex() int {
	return int(int32(sendMsg(lv.h, LVM_GETNEXTITEM, ^uintptr(0), LVNI_SELECTED)))
}

func (lv *ListView) Selected() string {
	if i := lv.selIndex(); i >= 0 && i < len(lv.rows) {
		return lv.rows[i].Key
	}
	return ""
}

func (lv *ListView) Select(key string) {
	for i, r := range lv.rows {
		if r.Key == key {
			st := LVITEM{StateMask: LVIS_SELECTED | LVIS_FOCUSED, State: LVIS_SELECTED | LVIS_FOCUSED}
			sendMsg(lv.h, LVM_SETITEMSTATE, uintptr(i), uintptr(unsafe.Pointer(&st)))
			sendMsg(lv.h, LVM_ENSUREVISIBLE, uintptr(i), 0)
		}
	}
}

func (lv *ListView) onColumnClick(col int) {
	if lv.noSort {
		return
	}
	if col == lv.sortCol {
		lv.sortDesc = !lv.sortDesc
	} else {
		lv.sortCol = col
		lv.sortDesc = len(lv.rows) > 0 && col < len(lv.rows[0].Sort) && !math.IsNaN(lv.rows[0].Sort[col])
	}
	lv.sig = ""
	lv.SetRows(lv.rows)
}

// customDraw colours rows; returns the value for WM_NOTIFY.
func (lv *ListView) customDraw(cd *NMLVCUSTOMDRAW) uintptr {
	switch cd.DrawStage {
	case CDDS_PREPAINT:
		return CDRF_NOTIFYITEMDRAW
	case CDDS_ITEMPREPAINT:
		i := int(cd.ItemSpec)
		if i >= 0 && i < len(lv.rows) {
			r := lv.rows[i]
			if r.Bg != 0 {
				cd.ClrTextBk = r.Bg
			}
			if r.Gray && lv.theme != nil {
				cd.ClrText = lv.theme.Muted
			} else if lv.theme != nil {
				cd.ClrText = lv.theme.Text
			}
			return CDRF_NEWFONT
		}
	}
	return CDRF_DODEFAULT
}

func nan() float64 { return math.NaN() }

// createChild makes a control inside another window (used by dialogs).
func createChild(parent uintptr, class, text string, style, ex uint32, id uint16, font uintptr) uintptr {
	if class == "STATIC" {
		style |= SS_NOPREFIX
	}
	h, _, _ := pCreateWindowExW.Call(uintptr(ex), uintptr(unsafe.Pointer(u16(class))), uintptr(unsafe.Pointer(u16(text))),
		uintptr(WS_CHILD|style), 0, 0, 10, 10, parent, uintptr(id), hInstance, 0)
	sendMsg(h, WM_SETFONT, font, 1)
	return h
}
