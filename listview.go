//go:build windows

package main

import (
	"math"
	"sort"
	"strings"
	"unsafe"
)

type Col struct {
	Title string
	Width int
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
	cols     []Col
	rows     []Row
	sortCol  int
	sortDesc bool
	sig      string
	defCol   int
	defDesc  bool
}

func (a *App) newListView(page int, cols []Col, sortCol int, desc bool) *ListView {
	h := a.ctl(page, "SysListView32", "", WS_TABSTOP|LVS_REPORT|LVS_SINGLESEL|LVS_SHOWSELALWAYS, WS_EX_CLIENTEDGE, 0)
	pSetWindowTheme.Call(h, uintptr(unsafe.Pointer(u16("Explorer"))), 0)
	sendMsg(h, LVM_SETEXTENDEDLISTVIEWSTYLE, 0, LVS_EX_FULLROWSELECT|LVS_EX_DOUBLEBUFFER|LVS_EX_LABELTIP)
	lv := &ListView{h: h, cols: cols, sortCol: sortCol, sortDesc: desc, defCol: sortCol, defDesc: desc}
	for i, c := range cols {
		col := LVCOLUMN{Mask: LVCF_TEXT | LVCF_WIDTH | LVCF_FMT, Cx: int32(a.px(c.Width)), Text: u16(c.Title)}
		if c.Right {
			col.Fmt = LVCFMT_RIGHT
		}
		sendMsg(h, LVM_INSERTCOLUMNW, uintptr(i), uintptr(unsafe.Pointer(&col)))
	}
	a.lists = append(a.lists, lv)
	return lv
}

func (lv *ListView) sortRows() {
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
		sb.WriteByte(byte(r.Bg))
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
	selKey := ""
	if r := lv.selectedRowRaw(); r != nil {
		selKey = r.Key
	}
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
	sel := -1
	for i, r := range lv.rows {
		if selKey != "" && r.Key == selKey {
			sel = i
		}
	}
	if sel >= 0 {
		st := LVITEM{StateMask: LVIS_SELECTED | LVIS_FOCUSED, State: LVIS_SELECTED | LVIS_FOCUSED}
		sendMsg(lv.h, LVM_SETITEMSTATE, uintptr(sel), uintptr(unsafe.Pointer(&st)))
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

func (lv *ListView) selectedRowRaw() *Row {
	i := int(int32(sendMsg(lv.h, LVM_GETNEXTITEM, ^uintptr(0), LVNI_SELECTED)))
	if i < 0 || i >= len(lv.rows) {
		return nil
	}
	return &lv.rows[i]
}

func (lv *ListView) Selected() string {
	if r := lv.selectedRowRaw(); r != nil {
		return r.Key
	}
	return ""
}

func (lv *ListView) onColumnClick(col int) {
	if col == lv.sortCol {
		lv.sortDesc = !lv.sortDesc
	} else {
		lv.sortCol = col
		lv.sortDesc = col < len(lv.rows) && false
		// numbers and dates read best biggest/newest first
		if len(lv.rows) > 0 && col < len(lv.rows[0].Sort) && !math.IsNaN(lv.rows[0].Sort[col]) {
			lv.sortDesc = true
		}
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
			if r.Gray {
				cd.ClrText = rgb(128, 128, 128)
			}
			return CDRF_NEWFONT
		}
	}
	return CDRF_DODEFAULT
}

func nan() float64 { return math.NaN() }
