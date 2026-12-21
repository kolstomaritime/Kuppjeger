//go:build windows

package main

// The Collect page's three job rows – Scan, Details and Register check – each
// with a bar for how far it has come overall and, while it runs, one for the
// batch it is working on.

import (
	"fmt"
	"strings"
	"time"
)

// jobsView is what the rows show, taken under the lock.
type jobsView struct {
	jobs                     [3]JobNow
	paused, allowed, backoff bool
	backoffUntil             time.Time
	readDetails, hasKey      bool
	refresh                  time.Duration
	pace                     time.Duration
	shards                   []Shard // ticked vehicle categories
	callsToday               int
	fromHour, toHour         int
	regPause                 time.Time
}

func (a *App) jobsSnapshot() jobsView {
	k := a.b.k
	now := time.Now()
	k.mu.Lock()
	defer k.mu.Unlock()
	v := jobsView{jobs: k.Jobs, paused: k.Set.Paused, allowed: k.allowedNow(now), backoffUntil: k.backoff,
		readDetails: k.Set.ReadDetails, hasKey: strings.TrimSpace(k.Set.VegvesenKey) != "",
		refresh: time.Duration(k.Set.RefreshHours) * time.Hour, pace: time.Duration(k.Set.PaceMs) * time.Millisecond,
		callsToday: VegvesenCallsToday(), fromHour: k.Set.FromHour, toHour: k.Set.ToHour, regPause: k.regPauseUntil}
	v.backoff = now.Before(k.backoff)
	if k.fromServer() { // the jobs are the home server's
		serverJobs(&v, k.Remote.Status)
	}
	for _, s := range k.Cat.Shards {
		if !s.hidden() && !k.Set.Off[s.ID] {
			v.shards = append(v.shards, *s)
		}
	}
	return v
}

func pct(n, of int) float64 {
	if of <= 0 {
		return 0
	}
	return float64(n) / float64(of)
}

func g(n int) string { return groupDigits(fmt.Sprint(n), false) }

// minutesLeft says roughly how long the rest takes.
func minutesLeft(d time.Duration) string {
	m := int(d.Minutes() + 0.5)
	switch {
	case m < 1:
		return "under a minute left"
	case m < 90:
		return fmt.Sprintf("about %d min left", m)
	}
	return fmt.Sprintf("about %.1f hours left", d.Hours())
}

func clock(t time.Time) string {
	now := time.Now()
	switch {
	case t.IsZero():
		return "never"
	case t.YearDay() == now.YearDay() && t.Year() == now.Year():
		return t.Format("15:04")
	case now.Sub(t) < 48*time.Hour && now.YearDay()-t.YearDay() == 1:
		return "yesterday " + t.Format("15:04")
	}
	return t.Format("2 Jan 15:04")
}

func (a *App) paintJobs(hdc uintptr, W, H int) {
	t, px := a.theme, a.px
	fillRect(hdc, RECT{0, 0, int32(W), int32(H)}, t.Bg)
	pSetBkMode.Call(hdc, TRANSPARENT)
	p := newPainter(hdc)
	d := &drawCtx{a: a, t: t, hdc: hdc, p: p}
	v := a.jobsSnapshot()
	now := time.Now()

	waitReason := ""
	switch {
	case v.paused:
		waitReason = "Paused"
	case !v.allowed:
		waitReason = fmt.Sprintf("Waiting for the allowed hours (%02d:00–%02d:00)", v.fromHour, v.toHour)
	case v.backoff:
		waitReason = "FINN asked us to slow down – resting until " + v.backoffUntil.Format("15:04")
	}

	rowH, gap := px(jobRowH), px(jobGap)
	y := 0
	// row draws one job: name, what it does, the overall bar (segments) and,
	// when busy, the batch bar.
	type seg struct {
		frac  float64
		color uint32
		key   string // shown with a colour square after the bar label ("" = none)
	}
	row := func(name string, busy bool, state string, segs []seg, barLabel string, batch float64, batchLabel, foot string) {
		fillRect(hdc, RECT{0, int32(y), int32(W), int32(y + rowH)}, t.Line)
		fillRect(hdc, RECT{1, int32(y + 1), int32(W - 1), int32(y + rowH - 1)}, t.Panel)
		x0, w := px(14), W-px(28)
		// a dot: lit while the job runs
		dot := mix(t.Panel, t.Muted, 0.6)
		if busy {
			dot = t.Accent
		}
		p.dot(x0+px(5), y+px(19), px(5), dot)
		d.text(name, x0+px(18), y+px(8), px(150), px(22), t.Text, a.bold, DT_SINGLELINE)
		sc := t.Muted
		if busy {
			sc = t.Text
		}
		d.text(state, x0+px(170), y+px(8), w-px(170), px(22), sc, a.font, DT_SINGLELINE|DT_END_ELLIPSIS)
		// overall bar
		by, bh := y+px(36), px(14)
		fillRect(hdc, RECT{int32(x0), int32(by), int32(x0 + w), int32(by + bh)}, mix(t.Panel, t.Line, 0.9))
		bx := x0
		for _, s := range segs {
			sw := int(float64(w)*s.frac + 0.5)
			if sw > 0 {
				fillRect(hdc, RECT{int32(bx), int32(by), int32(min(bx+sw, x0+w)), int32(by + bh)}, s.color)
				bx += sw
			}
		}
		d.text(barLabel, x0, by+bh+px(2), w, px(20), t.Text, a.font, DT_SINGLELINE|DT_END_ELLIPSIS)
		lx := x0 + a.textW(barLabel, a.font) + px(16)
		for _, s := range segs { // a colour key, when the bar has parts
			if s.key == "" {
				continue
			}
			kw := a.textW(s.key, a.font)
			if lx+px(16)+kw > x0+w {
				break
			}
			fillRect(hdc, RECT{int32(lx), int32(by + bh + px(7)), int32(lx + px(10)), int32(by + bh + px(17))}, s.color)
			d.text(s.key, lx+px(14), by+bh+px(2), kw+px(4), px(20), t.Muted, a.font, DT_SINGLELINE)
			lx += px(14) + kw + px(14)
		}
		fy := by + bh + px(24)
		if busy && batch >= 0 { // the batch it is working on: a thin bar with its own label
			lw := min(w/2, a.textW(batchLabel, a.font)+px(16))
			bw := w - lw
			fillRect(hdc, RECT{int32(x0), int32(fy + px(5)), int32(x0 + bw - px(10)), int32(fy + px(11))}, mix(t.Panel, t.Line, 0.9))
			fillRect(hdc, RECT{int32(x0), int32(fy + px(5)), int32(x0 + int(float64(bw-px(10))*min(1, batch))), int32(fy + px(11))}, mix(t.Accent, t.Panel, 0.25))
			d.text(batchLabel, x0+bw, fy, lw, px(18), t.Accent, a.font, DT_SINGLELINE|DT_END_ELLIPSIS)
		} else {
			d.text(foot, x0, fy, w, px(18), t.Muted, a.font, DT_SINGLELINE|DT_END_ELLIPSIS)
		}
		y += rowH + gap
	}

	// ---- Scan: FINN's search pages, a whole category at a time
	{
		j := v.jobs[jobScan]
		fresh := 0
		var next *Shard
		var nextAt time.Time
		var parts []string
		for i := range v.shards {
			s := &v.shards[i]
			due := s.LastSweep.Add(v.refresh)
			if !s.LastSweep.IsZero() && now.Before(due) {
				fresh++
			}
			if next == nil || due.Before(nextAt) {
				next, nextAt = s, due
			}
			parts = append(parts, s.Name+" "+clock(s.LastSweep))
		}
		state := "Up to date"
		switch {
		case j.Cat != "" && j.Text != "":
			state = "Scanning " + j.Cat + " – " + j.Text
		case j.Cat != "":
			state = "Scanning " + j.Cat
		case waitReason != "":
			state = waitReason
		case next != nil && !nextAt.After(now):
			state = "Due now: " + next.Name
		case next != nil:
			state = "Up to date – next: " + next.Name + " at " + clock(nextAt)
		}
		label := fmt.Sprintf("%d of %d categories scanned in the last %s", fresh, len(v.shards), refreshWords(v.refresh))
		batch, bl := -1.0, ""
		if j.Cat != "" && j.Of > 0 {
			batch = pct(j.Done, j.Of)
			bl = fmt.Sprintf("Now: %s of %s listings · %s", g(j.Done), g(j.Of), minutesLeft(time.Duration(max(j.Of-j.Done, 0)/50)*v.pace))
		}
		row("Scan", j.Cat != "", state, []seg{{pct(fresh, len(v.shards)), t.Accent, ""}}, label, batch, bl, "Last scanned: "+strings.Join(parts, " · "))
	}

	// ---- Details: each used listing's ad page, once
	{
		j := v.jobs[jobDetails]
		var tot DetCover
		var parts []string
		for _, s := range v.shards {
			if s.Det != nil {
				tot.Read += s.Det.Read
				tot.Left += s.Det.Left
				if s.Det.Left > 0 {
					parts = append(parts, fmt.Sprintf("%s %s left", s.Name, g(s.Det.Left)))
				} else {
					parts = append(parts, s.Name+" done")
				}
			}
		}
		all := tot.Read + tot.Left
		state := "Waiting – runs after each scan and whenever nothing else is due"
		switch {
		case j.Cat != "":
			state = "Reading ad pages: " + j.Cat
		case !v.readDetails:
			state = "Switched off (tick “Details” below)"
		case waitReason != "":
			state = waitReason
		case all > 0 && tot.Left == 0:
			state = "Done – every ad page is read"
		case all == 0:
			state = "Counted after the next scan"
		}
		label := fmt.Sprintf("%s of %s ad pages read (%.0f %%)", g(tot.Read), g(all), 100*pct(tot.Read, all))
		if tot.Left > 0 {
			label += " · all done in " + strings.TrimSuffix(minutesLeft(time.Duration(tot.Left)*v.pace), " left")
		}
		batch, bl := -1.0, ""
		if j.Cat != "" && j.Of > 0 {
			batch = pct(j.Done, j.Of)
			bl = fmt.Sprintf("Now: %s of %s · %s", g(j.Done), g(j.Of), minutesLeft(time.Duration(j.Of-j.Done)*v.pace))
		}
		foot := strings.Join(parts, " · ")
		if foot == "" {
			foot = "Owners, EU-kontroll and the plate number come from the ad page."
		}
		row("Details", j.Cat != "", state, []seg{{pct(tot.Read, all), t.Accent, ""}}, label, batch, bl, foot)
	}

	// ---- Register check: Statens vegvesen
	{
		j := v.jobs[jobRegister]
		var tot RegCover
		var parts []string
		for _, s := range v.shards {
			if s.Reg != nil {
				for i := range tot.N {
					tot.N[i] += s.Reg.N[i]
				}
				if s.Reg.Checkable() > 0 {
					parts = append(parts, fmt.Sprintf("%s %.0f %%", s.Name, 100*pct(s.Reg.Checked(), s.Reg.Checkable())))
				}
			}
		}
		all := tot.Checkable()
		left := vegvesenDaily - v.callsToday
		state := "Waiting for new plates – runs beside the scans and details"
		switch {
		case j.Cat != "":
			state = "Looking up plates: " + j.Cat
		case !v.hasKey:
			state = "No API key – add it under Settings › Vehicle register"
		case left <= 0:
			state = "Today's limit is used – carries on after midnight"
		case now.Before(v.regPause):
			state = "Resting until " + v.regPause.Format("15:04") + " (see the Log for why)"
		case v.paused:
			state = "Paused"
		case all > 0 && tot.N[regWaiting] == 0 && tot.N[regNoAdYet] == 0:
			state = "Done – every plate found so far is checked"
		case all == 0:
			state = "Counted after the next scan"
		}
		label := fmt.Sprintf("%s of %s checked (%.0f %%)", g(tot.Checked()), g(all), 100*pct(tot.Checked(), all))
		batch, bl := -1.0, ""
		if j.Cat != "" && j.Of > 0 {
			batch = pct(j.Done, j.Of)
			bl = fmt.Sprintf("Now: %s of %s · %s", g(j.Done), g(j.Of), minutesLeft(time.Duration(j.Of-j.Done)*450*time.Millisecond))
		}
		foot := fmt.Sprintf("Today: %s of %s lookups", g(v.callsToday), g(vegvesenDaily))
		if n := tot.N[regNoAdYet]; n > 0 {
			foot += fmt.Sprintf(" · %s need their ad page first", g(n))
		}
		if len(parts) > 0 {
			foot += " · " + strings.Join(parts, " · ")
		}
		row("Register check", j.Cat != "", state, []seg{
			{pct(tot.N[regFound], all), t.Accent, "found " + g(tot.N[regFound])},
			{pct(tot.N[regNotFound], all), t.Warn, "not in register " + g(tot.N[regNotFound])},
			{pct(tot.N[regWaiting], all), mix(t.Accent, t.Panel, 0.6), "plate waiting " + g(tot.N[regWaiting])},
		}, label, batch, bl, foot)
	}
	p.close()
	for _, f := range d.texts {
		f()
	}
}

func refreshWords(d time.Duration) string {
	switch h := int(d.Hours()); {
	case h == 24:
		return "day"
	case h%24 == 0:
		return fmt.Sprintf("%d days", h/24)
	default:
		return fmt.Sprintf("%d hours", h)
	}
}

// the size of the job rows (also used to lay out the Collect page)
const jobRowH, jobGap = 94, 8
