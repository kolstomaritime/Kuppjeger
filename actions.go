//go:build windows

package main

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// ---------------------------------------------------------------- tray

func (a *App) trayData() NOTIFYICONDATA {
	var nd NOTIFYICONDATA
	nd.CbSize = uint32(unsafe.Sizeof(nd))
	nd.Wnd = a.hwnd
	nd.ID = 1
	return nd
}

func (a *App) addTray() {
	nd := a.trayData()
	nd.Flags = NIF_MESSAGE | NIF_ICON | NIF_TIP | NIF_SHOWTIP
	nd.CallbackMessage = msgTray
	nd.Icon = a.icon
	copy(nd.Tip[:], syscall.StringToUTF16("Kuppjeger – watching FINN"))
	r, _, _ := pShellNotifyIconW.Call(NIM_ADD, uintptr(unsafe.Pointer(&nd)))
	if r != 0 {
		nd.Version = 4
		pShellNotifyIconW.Call(NIM_SETVERSION, uintptr(unsafe.Pointer(&nd)))
		a.trayShown = true
	}
}

func (a *App) removeTray() {
	if !a.trayShown {
		return
	}
	nd := a.trayData()
	pShellNotifyIconW.Call(NIM_DELETE, uintptr(unsafe.Pointer(&nd)))
	a.trayShown = false
}

func (a *App) setTrayTip(tip string) {
	if !a.trayShown {
		return
	}
	nd := a.trayData()
	nd.Flags = NIF_TIP | NIF_SHOWTIP
	if len(tip) > 120 {
		tip = tip[:120]
	}
	copy(nd.Tip[:127], syscall.StringToUTF16(tip))
	pShellNotifyIconW.Call(NIM_MODIFY, uintptr(unsafe.Pointer(&nd)))
}

// balloon shows a Windows notification. link: URL to open on click,
// "#deals" for the Good buys tab, "" to just open the window.
func (a *App) balloon(title, text, link string) {
	if !a.trayShown {
		a.addTray()
	}
	a.balloonTo = link
	nd := a.trayData()
	nd.Flags = NIF_INFO
	nd.InfoFlags = NIIF_USER | NIIF_LARGE_ICON
	if a.balloonIcon == 0 {
		a.balloonIcon = loadIcon(int(48 * a.scale))
	}
	nd.BalloonIcon = a.balloonIcon
	tr := func(s string, n int) []uint16 {
		u := syscall.StringToUTF16(s)
		if len(u) > n-1 {
			u = append(u[:n-2], 0)
		}
		return u
	}
	copy(nd.InfoTitle[:], tr(title, 64))
	copy(nd.Info[:], tr(text, 256))
	pShellNotifyIconW.Call(NIM_MODIFY, uintptr(unsafe.Pointer(&nd)))
}

func (a *App) trayMenu() {
	m, _, _ := pCreatePopupMenu.Call()
	defer pDestroyMenu.Call(m)
	add := func(id int, text string, flags uint32) {
		pAppendMenuW.Call(m, uintptr(flags), uintptr(id), uintptr(unsafe.Pointer(u16(text))))
	}
	a.st.mu.Lock()
	paused := a.st.Config.Paused
	nDeals := len(a.st.visibleDeals(time.Now()))
	a.st.mu.Unlock()
	add(1, "Open Kuppjeger", 0)
	add(2, fmt.Sprintf("Good buys (%d)", nDeals), 0)
	add(3, "Check FINN now", 0)
	if paused {
		add(4, "Resume automatic checks", 0)
	} else {
		add(4, "Pause automatic checks", 0)
	}
	add(6, "Open Markedsloggen", 0)
	pAppendMenuW.Call(m, MF_SEPARATOR, 0, 0)
	add(5, "Exit Kuppjeger", 0)
	var pt POINT
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	pSetForegroundWindow.Call(a.hwnd)
	cmd, _, _ := pTrackPopupMenu.Call(m, TPM_RIGHTBUTTON|TPM_RETURNCMD, uintptr(pt.X), uintptr(pt.Y), 0, a.hwnd, 0)
	switch cmd {
	case 1:
		a.bringToFront()
	case 2:
		a.bringToFront()
		a.showPage(pgDeals)
	case 3:
		a.eng.CheckNow()
	case 4:
		a.st.mu.Lock()
		a.st.Config.Paused = !paused
		a.st.Save()
		a.st.mu.Unlock()
		a.refresh()
	case 5:
		a.exit()
	case 6:
		openDataBuilder()
	}
}

// openDataBuilder starts (or shows) Markedsloggen.
func openDataBuilder() {
	exec.Command(currentExe()).Start()
}

// openKuppjeger starts (or shows) the Kuppjeger add-on.
func openKuppjeger() {
	exec.Command(currentExe(), "--kuppjeger").Start()
}

func (a *App) notifyEvents(ev []Event) {
	if len(ev) == 1 {
		t, b := eventLine(ev[0])
		a.balloon(t, b+"\nClick to open the ad.", ev[0].Listing.URL)
		return
	}
	var names []string
	for i, e := range ev {
		if i == 3 {
			names = append(names, fmt.Sprintf("…and %d more", len(ev)-3))
			break
		}
		t, _ := eventLine(e)
		names = append(names, t)
	}
	a.balloon(fmt.Sprintf("Kuppjeger: %d new good buys", len(ev)), strings.Join(names, "\n"), "#deals")
}

// ---------------------------------------------------------------- refresh

func short(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 24*time.Hour && t.Day() == time.Now().Day():
		return "today " + t.Format("15:04")
	case d < 48*time.Hour:
		return "yesterday " + t.Format("15:04")
	}
	return t.Format("02.01 15:04")
}

func krs(v float64) string {
	if v <= 0 {
		return ""
	}
	return kr(v)
}

func kmStr(v int) string {
	if v <= 0 {
		return ""
	}
	return strings.TrimSuffix(kr(float64(v)), " kr")
}

func yearStr(y int) string {
	if y < 1900 {
		return ""
	}
	return strconv.Itoa(y)
}

func tnum(t time.Time) float64 {
	if t.IsZero() {
		return 0
	}
	return float64(t.Unix())
}

func marketOf(u string) string {
	switch {
	case strings.Contains(u, "/mobility/search/car"), strings.Contains(u, "/car/"):
		return "Car"
	case strings.Contains(u, "/boat"):
		return "Boat"
	case strings.Contains(u, "/mobility/search/mc"), strings.Contains(u, "/mc"):
		return "MC"
	case strings.Contains(u, "/realestate"):
		return "Property"
	case strings.Contains(u, "/recommerce"), strings.Contains(u, "/bap"):
		return "Torget"
	}
	return "FINN"
}

func (a *App) refresh() {
	if a.b != nil {
		a.refreshBuilder()
		return
	}
	a.updateStatus()
	if v, _, _ := pIsWindowVisible.Call(a.hwnd); v == 0 {
		return
	}
	st := a.st
	now := time.Now()
	st.mu.Lock()
	defer st.mu.Unlock()
	names := map[string]string{}
	for _, s := range st.Searches {
		names[s.ID] = s.Name
	}
	switch a.cur {
	case pgDeals:
		var rows []Row
		for _, l := range st.visibleDeals(now) {
			cut := ""
			if l.DropPct > 0 {
				cut = fmt.Sprintf("−%.0f%% (from %s)", l.DropPct, kr(l.DropFrom))
			}
			below := ""
			if l.Typical > 0 {
				below = fmt.Sprintf("%.0f%%", l.BelowPct)
			}
			bg := a.theme.Drop
			if l.IsDeal {
				bg = a.theme.Deal
			}
			if l.BelowPct >= 60 {
				bg = a.theme.Warn
			}
			title := l.Title
			if l.BelowPct >= 60 {
				title = "⚠ " + title + "  (unusually cheap – check carefully)"
			}
			rows = append(rows, Row{Key: l.Key, Bg: bg,
				Cells: []string{short(dealTime(l)), title, krs(l.Price), krs(l.Typical), below, cut, yearStr(l.Year), kmStr(l.Mileage), l.Location, names[l.SearchID]},
				Sort:  []float64{tnum(dealTime(l)), nan(), l.Price, l.Typical, l.BelowPct, l.DropPct, float64(l.Year), float64(l.Mileage), nan(), nan()}})
		}
		a.deals.SetRows(rows)
		info := fmt.Sprintf("%d good %s right now – green: at least %.0f%% under similar listings · yellow: price cut in the last 3 weeks. Double-click to open the ad.",
			len(rows), plural(len(rows), "buy", "buys"), st.Config.BelowPct)
		if len(st.Searches) == 0 {
			info = "No searches yet. Go to the Searches tab and click “Add search…” to tell Kuppjeger what to watch."
		}
		setTextIfChanged(a.dealsInfo, info)
	case pgSearches:
		var rows []Row
		tracked := map[string]int{}
		for _, l := range st.Listings {
			if l.Active {
				tracked[l.SearchID]++
			}
		}
		for _, s := range st.Searches {
			status := "On"
			if !s.Enabled {
				status = "Paused"
			}
			rng := ""
			if s.MinPrice > 0 || s.MaxPrice > 0 {
				rng = strings.TrimSpace(fmt.Sprintf("%s – %s", krs(s.MinPrice), krs(s.MaxPrice)))
			}
			below := s.BelowPct
			if below == 0 {
				below = st.Config.BelowPct
			}
			total := ""
			if s.LastTotal > 0 {
				total = strconv.Itoa(s.LastTotal)
			}
			rows = append(rows, Row{Key: s.ID, Gray: !s.Enabled,
				Cells: []string{s.Name, marketOf(s.URL), total, strconv.Itoa(tracked[s.ID]), krs(s.Median), fmt.Sprintf("%.0f%%", below), rng, status, short(s.LastRun), s.LastError},
				Sort:  []float64{nan(), nan(), float64(s.LastTotal), float64(tracked[s.ID]), s.Median, below, nan(), nan(), tnum(s.LastRun), nan()}})
			if s.LastError != "" {
				rows[len(rows)-1].Bg = a.theme.Warn
			}
		}
		a.searches.SetRows(rows)
		setTextIfChanged(a.searchInfo, fmt.Sprintf("Each search reads the newest ~%d listings every %d minutes. Paste any FINN search address – with your own filters – when you add a search.",
			st.Config.MaxPages*50, st.Config.IntervalMin))
		a.updatePauseLabelLocked()
	case pgListings:
		a.refreshListingsLocked(names)
	case pgLog:
		lines := st.recentLog()
		if len(lines) != a.logSig {
			a.logSig = len(lines)
			for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
				lines[i], lines[j] = lines[j], lines[i]
			}
			setText(a.logEdit, strings.Join(lines, "\r\n"))
		}
	}
}

func setTextIfChanged(h uintptr, s string) bool {
	if getText(h) != s {
		setText(h, s)
		return true
	}
	return false
}

func (a *App) refreshListings() {
	a.st.mu.Lock()
	names := map[string]string{}
	for _, s := range a.st.Searches {
		names[s.ID] = s.Name
	}
	a.refreshListingsLocked(names)
	a.st.mu.Unlock()
}

func (a *App) refreshListingsLocked(names map[string]string) {
	st := a.st
	// keep the search filter list in step with the searches
	var ids []string
	for _, s := range st.Searches {
		ids = append(ids, s.ID)
	}
	if strings.Join(ids, ",") != strings.Join(a.filterIDs, ",") {
		sel := int(int32(sendMsg(a.filter, CB_GETCURSEL, 0, 0)))
		oldID := ""
		if sel > 0 && sel-1 < len(a.filterIDs) {
			oldID = a.filterIDs[sel-1]
		}
		sendMsg(a.filter, CB_RESETCONTENT, 0, 0)
		sendMsg(a.filter, CB_ADDSTRING, 0, uintptr(unsafe.Pointer(u16("All searches"))))
		newSel := 0
		for i, s := range st.Searches {
			sendMsg(a.filter, CB_ADDSTRING, 0, uintptr(unsafe.Pointer(u16(s.Name))))
			if s.ID == oldID {
				newSel = i + 1
			}
		}
		sendMsg(a.filter, CB_SETCURSEL, uintptr(newSel), 0)
		a.filterIDs = ids
	}
	sel := int(int32(sendMsg(a.filter, CB_GETCURSEL, 0, 0)))
	want := ""
	if sel > 0 && sel-1 < len(a.filterIDs) {
		want = a.filterIDs[sel-1]
	}
	gone := isChecked(a.showGone)
	var rows []Row
	active, sold := 0, 0
	for _, l := range st.Listings {
		if want != "" && l.SearchID != want {
			continue
		}
		if l.Active {
			active++
		} else {
			sold++
		}
		if !l.Active && !gone {
			continue
		}
		diff := ""
		if l.Typical > 0 {
			diff = fmt.Sprintf("%+.0f%%", -l.BelowPct)
		}
		status := "For sale"
		if !l.Active {
			days := l.GoneAt.Sub(l.FirstSeen).Hours() / 24
			status = fmt.Sprintf("Gone after %.0f %s", math.Max(days, 0), plural(int(math.Round(days)), "day", "days"))
		} else if l.DropPct > 0 {
			status = fmt.Sprintf("Price cut %.0f%%", l.DropPct)
		}
		r := Row{Key: l.Key, Gray: !l.Active,
			Cells: []string{l.Title, krs(l.Price), krs(l.Typical), diff, yearStr(l.Year), kmStr(l.Mileage), l.Location, l.Seller, short(l.FirstSeen), status},
			Sort:  []float64{nan(), l.Price, l.Typical, l.BelowPct, float64(l.Year), float64(l.Mileage), nan(), nan(), tnum(l.FirstSeen), nan()}}
		if l.Active && l.IsDeal {
			r.Bg = a.theme.Deal
		} else if l.Active && l.DropPct > 0 {
			r.Bg = a.theme.Drop
		}
		rows = append(rows, r)
	}
	a.all.SetRows(rows)
	setTextIfChanged(a.listInfo, fmt.Sprintf("%d for sale, %d sold or removed. Kuppjeger remembers listings that disappear and uses their prices to judge new ones. “Diff” is the price compared with similar listings.", active, sold))
}

func (a *App) updateStatus() {
	if a.b != nil {
		a.updateBuilderStatus()
		return
	}
	st := a.st
	st.mu.Lock()
	running, prog := st.Running, st.Progress
	last, next, paused := st.LastCheck, st.NextCheck, st.Config.Paused
	nDeals := len(st.visibleDeals(time.Now()))
	nSearch := len(st.Searches)
	st.mu.Unlock()
	left := ""
	switch {
	case running:
		left = prog
	case nSearch == 0:
		left = "Add a search to start watching FINN."
	case paused:
		left = "Automatic checks are paused (Settings or tray menu)."
	default:
		left = fmt.Sprintf("Watching %d %s · %d good %s", nSearch, plural(nSearch, "search", "searches"), nDeals, plural(nDeals, "buy", "buys"))
	}
	mid := "Last check: " + orStr(short(last), "not yet")
	if !running && !paused && !next.IsZero() {
		mins := int(math.Ceil(time.Until(next).Minutes()))
		if mins < 1 {
			mid += " · next in under a minute"
		} else {
			mid += fmt.Sprintf(" · next in %d min", mins)
		}
	}
	c1 := setTextIfChanged(a.statusL, left)
	c2 := setTextIfChanged(a.statusM, mid)
	if setTextIfChanged(a.statusR, "Version "+appVersion) || c1 || c2 {
		a.layoutStatus()
	}
	a.setTrayTip(fmt.Sprintf("Kuppjeger – %d good %s", nDeals, plural(nDeals, "buy", "buys")))
}

func (a *App) updatePauseLabel() {
	// This runs from a list notification, which can arrive while the data is
	// already locked by a refresh on this same thread. Never wait for the lock
	// here (that froze version 1.1.0); refresh() updates the label anyway.
	if !a.st.mu.TryLock() {
		return
	}
	a.updatePauseLabelLocked()
	a.st.mu.Unlock()
}

func (a *App) updatePauseLabelLocked() {
	s := a.st.findSearch(a.searches.Selected())
	if s != nil && !s.Enabled {
		setTextIfChanged(a.btnPause, "Resume")
	} else {
		setTextIfChanged(a.btnPause, "Pause")
	}
}

// ---------------------------------------------------------------- actions

func (a *App) listMenu(lv *ListView) {
	key := lv.Selected()
	if key == "" {
		return
	}
	m, _, _ := pCreatePopupMenu.Call()
	defer pDestroyMenu.Call(m)
	add := func(id int, text string) {
		pAppendMenuW.Call(m, 0, uintptr(id), uintptr(unsafe.Pointer(u16(text))))
	}
	if lv == a.searches {
		add(1, "Edit…")
		add(2, "Show listings")
		add(3, "Open on FINN")
		add(4, "Pause / resume")
		add(5, "Delete")
	} else {
		add(11, "Open ad")
		add(12, "Price history")
		add(13, "Hide from Good buys")
	}
	var pt POINT
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	cmd, _, _ := pTrackPopupMenu.Call(m, TPM_RIGHTBUTTON|TPM_RETURNCMD, uintptr(pt.X), uintptr(pt.Y), 0, a.hwnd, 0)
	switch cmd {
	case 1:
		a.openBuilder(key)
	case 2:
		a.showListingsFor(key)
	case 3:
		if s := a.st.findSearch(key); s != nil {
			shellOpen(s.URL)
		}
	case 4:
		a.toggleSearch(key)
	case 5:
		a.deleteSearch(key)
	case 11:
		a.openListing(key)
	case 12:
		a.showHistory(key)
	case 13:
		a.dismiss(key)
	}
}

func (a *App) openListing(key string) {
	a.st.mu.Lock()
	l := a.st.Listings[key]
	a.st.mu.Unlock()
	if l != nil && l.URL != "" {
		shellOpen(l.URL)
	}
}

func (a *App) showHistory(key string) {
	a.st.mu.Lock()
	l := a.st.Listings[key]
	if l == nil {
		a.st.mu.Unlock()
		return
	}
	c := *l
	hist := append([]PricePoint(nil), l.History...)
	a.st.mu.Unlock()
	var b strings.Builder
	b.WriteString(c.Title + "\n")
	if c.Location != "" {
		b.WriteString(c.Location)
		if c.Seller != "" {
			b.WriteString(" · " + c.Seller)
		}
		b.WriteString("\n")
	}
	b.WriteString("\nPrice history:\n")
	for _, p := range hist {
		b.WriteString(fmt.Sprintf("   %s    %s\n", p.T.Format("02.01.2006 15:04"), kr(p.P)))
	}
	if c.Typical > 0 {
		b.WriteString(fmt.Sprintf("\nTypical price: %s, from %d similar listings (%s).\n", kr(c.Typical), c.PeerCount, c.PeerNote))
		if c.BelowPct >= 0 {
			b.WriteString(fmt.Sprintf("This one is %.0f%% below that.\n", c.BelowPct))
		} else {
			b.WriteString(fmt.Sprintf("This one is %.0f%% above that.\n", -c.BelowPct))
		}
	} else if c.PeerNote != "" {
		b.WriteString("\nTypical price: " + c.PeerNote + ".\n")
	}
	b.WriteString(fmt.Sprintf("\nFirst seen %s", c.FirstSeen.Format("02.01.2006 15:04")))
	if !c.Active && !c.GoneAt.IsZero() {
		b.WriteString(fmt.Sprintf(", gone %s", c.GoneAt.Format("02.01.2006 15:04")))
	}
	b.WriteString(".\n\nOpen the ad on FINN?")
	if msgBox(a.hwnd, b.String(), "Price history", MB_YESNO|MB_ICONINFO) == IDYES {
		shellOpen(c.URL)
	}
}

func (a *App) dismiss(key string) {
	if key == "" {
		return
	}
	a.st.mu.Lock()
	if l := a.st.Listings[key]; l != nil {
		l.Dismissed = true
	}
	a.st.Save()
	a.st.mu.Unlock()
	a.refresh()
}

func (a *App) undismissAll() {
	a.st.mu.Lock()
	for _, l := range a.st.Listings {
		l.Dismissed = false
	}
	a.st.Save()
	a.st.mu.Unlock()
	a.refresh()
}

func (a *App) toggleSearch(id string) {
	a.st.mu.Lock()
	if s := a.st.findSearch(id); s != nil {
		s.Enabled = !s.Enabled
		a.st.Save()
	}
	a.st.mu.Unlock()
	a.refresh()
}

func (a *App) deleteSearch(id string) {
	a.st.mu.Lock()
	s := a.st.findSearch(id)
	a.st.mu.Unlock()
	if s == nil {
		return
	}
	if msgBox(a.hwnd, "Delete the search “"+s.Name+"” and its price history?", "Delete search", MB_YESNO|MB_ICONQUESTION) != IDYES {
		return
	}
	a.st.mu.Lock()
	for i, x := range a.st.Searches {
		if x.ID == id {
			a.st.Searches = append(a.st.Searches[:i], a.st.Searches[i+1:]...)
			break
		}
	}
	for k, l := range a.st.Listings {
		if l.SearchID == id {
			delete(a.st.Listings, k)
		}
	}
	a.st.Save()
	a.st.mu.Unlock()
	a.st.logf("Deleted search \"%s\"", s.Name)
	a.refresh()
}

func (a *App) showListingsFor(id string) {
	a.showPage(pgListings)
	a.st.mu.Lock()
	for i, s := range a.st.Searches {
		if s.ID == id {
			sendMsg(a.filter, CB_SETCURSEL, uintptr(i+1), 0)
		}
	}
	a.st.mu.Unlock()
	a.refreshListings()
}

// ---------------------------------------------------------------- settings

func (a *App) loadSettings() {
	a.st.mu.Lock()
	c := a.st.Config
	dir := a.st.dir
	a.st.mu.Unlock()
	s := a.set
	setText(s["interval"], strconv.Itoa(c.IntervalMin))
	setText(s["pages"], strconv.Itoa(c.MaxPages))
	setText(s["below"], strconv.Itoa(int(c.BelowPct)))
	setText(s["drop"], strconv.Itoa(int(c.DropPct)))
	setText(s["samples"], strconv.Itoa(c.MinSamples))
	setChecked(s["paused"], c.Paused)
	setChecked(s["popups"], c.Popups)
	setChecked(s["email"], c.Email.Enabled)
	setText(s["to"], c.Email.To)
	setText(s["from"], c.Email.From)
	setText(s["host"], c.Email.Host)
	setText(s["port"], strconv.Itoa(c.Email.Port))
	setText(s["user"], c.Email.User)
	setText(s["pass"], "")
	if c.Email.Pass != "" {
		a.cue(s["pass"], "(saved – leave empty to keep)")
	} else {
		a.cue(s["pass"], "app password")
	}
	setChecked(s["autostart"], autostartEnabled())
	setChecked(s["autoinst"], c.Update.AutoInstall)
	setChecked(s["watchdl"], c.Update.WatchDownload)
	setText(s["repo"], c.Update.GitHubRepo)
	setText(s["version"], "This is version "+appVersion)
	if isInstalledCopy() {
		setText(s["installinfo"], "Installed in "+installDir()+". Start menu shortcut and Apps & features entry are in place.")
		enableWin(s["installbtn"], false)
	} else {
		setText(s["installinfo"], "Running from "+filepath.Dir(currentExe())+" (not installed). Install it to get shortcuts and smooth updates.")
		enableWin(s["installbtn"], true)
	}
	setText(s["datadir"], "Searches, settings and price history are plain files in:\n"+dir)
	setText(s["savemsg"], "")
	a.loadLook()
}

func (a *App) saveSettings() bool {
	s := a.set
	n := func(k string, def int) int {
		v, err := strconv.Atoi(strings.TrimSpace(getText(s[k])))
		if err != nil {
			return def
		}
		return v
	}
	a.st.mu.Lock()
	c := a.st.Config
	c.IntervalMin = n("interval", c.IntervalMin)
	c.MaxPages = n("pages", c.MaxPages)
	c.BelowPct = float64(n("below", int(c.BelowPct)))
	c.DropPct = float64(n("drop", int(c.DropPct)))
	c.MinSamples = n("samples", c.MinSamples)
	c.Paused = isChecked(s["paused"])
	c.Popups = isChecked(s["popups"])
	c.Email.Enabled = isChecked(s["email"])
	c.Email.To = strings.TrimSpace(getText(s["to"]))
	c.Email.From = strings.TrimSpace(getText(s["from"]))
	c.Email.Host = strings.TrimSpace(getText(s["host"]))
	c.Email.Port = n("port", 587)
	c.Email.User = strings.TrimSpace(getText(s["user"]))
	if p := getText(s["pass"]); p != "" {
		c.Email.Pass = p
	}
	c.Update.AutoInstall = isChecked(s["autoinst"])
	c.Update.WatchDownload = isChecked(s["watchdl"])
	repo := strings.TrimSpace(getText(s["repo"]))
	if repo != c.Update.GitHubRepo {
		c.Update.LastGitHub = time.Time{}
	}
	c.Update.GitHubRepo = repo
	oldInterval := a.st.Config.IntervalMin
	a.st.Config = c
	a.st.sanitize()
	if a.st.Config.IntervalMin != oldInterval && !a.st.LastCheck.IsZero() {
		a.st.NextCheck = a.st.LastCheck.Add(time.Duration(a.st.Config.IntervalMin) * time.Minute)
	}
	a.st.Save()
	emailOn := c.Email.Enabled
	a.st.mu.Unlock()
	if want := isChecked(s["autostart"]); want != autostartEnabled() {
		if err := setAutostart(want); err != nil {
			msgBox(a.hwnd, "Could not change the start-with-Windows setting: "+err.Error(), "Kuppjeger", MB_ICONWARNING)
		}
	}
	a.loadSettings()
	msg := "Settings saved."
	if emailOn && c.Email.To == "" {
		msg = "Saved – but email needs a “Send to” address."
	}
	setText(s["savemsg"], msg)
	if repo != "" {
		a.eng.CheckUpdatesNow()
	}
	a.refresh()
	return true
}

func (a *App) testEmail() {
	a.saveSettings()
	a.st.mu.Lock()
	c := a.st.Config.Email
	a.st.mu.Unlock()
	setText(a.set["savemsg"], "Sending test email…")
	safeGo("test email", func() {
		err := sendEmail(c, "Kuppjeger test email", `<p style="font-family:Segoe UI,Arial">This is a test from Kuppjeger. Email alerts are working.</p>`)
		if err != nil {
			a.st.logf("Test email failed: %v", err)
			postResult(a.hwnd, func() {
				setText(a.set["savemsg"], "Test email failed – see below.")
				msgBox(a.hwnd, "The test email could not be sent:\n\n"+err.Error(), "Kuppjeger", MB_ICONWARNING)
			})
		} else {
			a.st.logf("Test email sent to %s", c.To)
			postResult(a.hwnd, func() { setText(a.set["savemsg"], "Test email sent to "+c.To+".") })
		}
	})
}

// postResult runs fn on the window thread.
var (
	uiQueue   = make(chan func(), 64)
	msgRunFns = uint32(WM_APP + 7)
)

func postResult(h uintptr, fn func()) {
	uiQueue <- fn
	postMsg(h, msgRunFns, 0, 0)
}

// ---------------------------------------------------------------- install / update

func (a *App) onUpdateReady() {
	a.st.mu.Lock()
	p := a.pendingUp
	auto := a.st.Config.Update.AutoInstall
	a.st.mu.Unlock()
	if p == nil {
		return
	}
	if b := a.b; b != nil { // Markedsloggen: don't break off a collection
		b.k.mu.Lock()
		running := b.k.Running
		if running != "" {
			b.k.Hold = true
		}
		name := running
		if s := b.k.shardByID(running); s != nil {
			name = shardTitle(*s)
		}
		b.k.mu.Unlock()
		if running != "" {
			if b.updWait == nil || b.updWait.Manifest.Version != p.Manifest.Version {
				b.k.logf("Update %s is ready – it installs when %s is collected (or choose “Install update now” in the tray menu)", p.Manifest.Version, name)
			}
			b.updWait = p
			return
		}
	}
	notes := strings.TrimSpace(p.Manifest.Notes)
	if notes == "" {
		notes = "(no notes)"
	}
	visible, _, _ := pIsWindowVisible.Call(a.hwnd)
	if auto && (visible == 0 || !a.dialogOpen()) {
		a.st.logf("Installing update %s automatically", p.Manifest.Version)
		a.doUpdate(p)
		return
	}
	if msgBox(a.hwnd, fmt.Sprintf("Kuppjeger %s is ready to install (you have %s).\n\nWhat's new:\n%s\n\nInstall now? Kuppjeger restarts in a few seconds and keeps all your searches and data.",
		p.Manifest.Version, appVersion, notes), "Update available", MB_YESNO|MB_ICONQUESTION) == IDYES {
		a.doUpdate(p)
	}
}

func (a *App) dialogOpen() bool { return activeBuilder != nil }

func (a *App) doUpdate(p *UpdatePackage) {
	a.st.mu.Lock()
	a.st.Save()
	a.st.mu.Unlock()
	if err := applyUpdate(p); err != nil {
		a.st.logf("Update failed: %v", err)
		msgBox(a.hwnd, "The update could not be installed:\n\n"+err.Error()+"\n\nKuppjeger keeps running the current version.", "Kuppjeger", MB_ICONWARNING)
		return
	}
	// Move the used update file out of Downloads into the data folder.
	done := filepath.Join(a.st.dir, "updates", "installed")
	os.MkdirAll(done, 0o755)
	if err := os.Rename(p.Path, filepath.Join(done, filepath.Base(p.Path))); err != nil {
		os.Remove(p.Path)
	}
	a.st.logf("Updated from %s to %s; restarting", appVersion, p.Manifest.Version)
	releaseInstance()
	a.exit()
}

func (a *App) installFromFile() {
	buf := make([]uint16, 1024)
	ofn := OPENFILENAME{Owner: a.hwnd, Filter: &utf16Filter[0], File: &buf[0], MaxFile: uint32(len(buf)),
		Title: u16("Choose a Kuppjeger update file"), Flags: 0x00001000 | 0x00000800 /*FILEMUSTEXIST|PATHMUSTEXIST*/}
	ofn.StructSize = uint32(unsafe.Sizeof(ofn))
	if dl := knownFolder(folderDownloads); dl != "" {
		ofn.InitialDir = u16(dl)
	}
	if r, _, _ := pGetOpenFileNameW.Call(uintptr(unsafe.Pointer(&ofn))); r == 0 {
		return
	}
	path := syscall.UTF16ToString(buf)
	p, err := OpenUpdate(path)
	if err != nil {
		msgBox(a.hwnd, "This file can't be used:\n\n"+err.Error(), "Kuppjeger", MB_ICONWARNING)
		return
	}
	msg := fmt.Sprintf("Install Kuppjeger %s? (You have %s.)\n\n%s", p.Manifest.Version, appVersion, p.Manifest.Notes)
	flags := uint32(MB_YESNO | MB_ICONQUESTION)
	if !p.Signed {
		msg = fmt.Sprintf("WARNING: this update file is NOT signed with Kuppjeger's key, so it can't be confirmed to be genuine.\n\nOnly continue if you made it yourself or got it directly from Claude in your own chat.\n\nInstall Kuppjeger %s anyway?", p.Manifest.Version)
		flags = MB_YESNO | MB_ICONWARNING
	} else if compareVersions(p.Manifest.Version, appVersion) <= 0 {
		msg = fmt.Sprintf("This file contains version %s, which is not newer than the one you have (%s). Install it anyway?", p.Manifest.Version, appVersion)
	}
	if msgBox(a.hwnd, msg, "Install update", flags) == IDYES {
		a.doUpdate(p)
	}
}

var utf16Filter = utf16z("Kuppjeger update (*.kjup)\x00*.kjup\x00All files\x00*.*\x00\x00")

func utf16z(s string) []uint16 {
	r := make([]uint16, 0, len(s))
	for _, c := range s {
		r = append(r, uint16(c))
	}
	return r
}

func (a *App) rollback() {
	prev := filepath.Join(filepath.Dir(currentExe()), "Kuppjeger.previous.exe")
	if !fileExists(prev) {
		msgBox(a.hwnd, "There is no earlier version saved on this PC yet. One is kept automatically after the first update.", "Roll back", MB_ICONINFO)
		return
	}
	if msgBox(a.hwnd, "Go back to the version you had before the last update? Your data is kept.", "Roll back", MB_YESNO|MB_ICONQUESTION) != IDYES {
		return
	}
	a.st.mu.Lock()
	a.st.Save()
	a.st.mu.Unlock()
	if err := rollback(); err != nil {
		msgBox(a.hwnd, "Could not roll back: "+err.Error(), "Kuppjeger", MB_ICONWARNING)
		return
	}
	releaseInstance()
	a.exit()
}

func (a *App) installHere() {
	if msgBox(a.hwnd, "Install Kuppjeger on this PC?\n\n• Installed just for you in "+installDir()+" (no admin rights needed)\n• Start menu and desktop shortcuts\n• Listed in Settings → Apps, so it can be uninstalled normally\n• Starts with Windows so it keeps watching FINN\n\nYour searches and data stay where they are.",
		"Install Kuppjeger", MB_YESNO|MB_ICONQUESTION) != IDYES {
		return
	}
	if err := install(true, true); err != nil {
		msgBox(a.hwnd, "Installation failed: "+err.Error(), "Kuppjeger", MB_ICONERROR)
		return
	}
	a.st.logf("Installed to %s", installDir())
	a.st.mu.Lock()
	a.st.Save()
	a.st.mu.Unlock()
	releaseInstance()
	exec.Command(installedExe()).Start()
	a.exit()
}

func (a *App) uninstallAsk() {
	r := msgBox(a.hwnd, "Uninstall Kuppjeger?\n\nThe program, shortcuts and start-with-Windows entry are removed. Your searches and price history in "+a.st.dir+" are kept, so you can pick up where you left off if you install it again.",
		"Uninstall Kuppjeger", MB_YESNO|MB_ICONQUESTION)
	if r != IDYES {
		return
	}
	msgBox(a.hwnd, "Kuppjeger will now be removed. Your data folder is kept:\n"+a.st.dir, "Kuppjeger", MB_ICONINFO)
	uninstall(false, a.st.dir)
	a.exit()
}

// sortedSearches returns searches by name (for menus).
func sortedSearches(st *Store) []*Search {
	out := append([]*Search(nil), st.Searches...)
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}
