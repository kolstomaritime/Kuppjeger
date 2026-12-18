package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Crash logging.
//
// crash.log  – fatal crashes (written by the Go runtime) and errors that were
//              caught and survived, each with a stack trace and recent actions.
// activity.log – the last few hundred things the user did, so a crash can be
//              reproduced.
//
// Both live next to the program (the folder Claude can be given access to)
// and are copied into the data folder.

var (
	crashDirs   []string // where crash files are written (program folder first)
	crashMu     sync.Mutex
	trail       []string
	crashFile   *os.File
	crashLogger func(string) // also writes to the Kuppjeger log
)

func crashPath(dir string) string { return filepath.Join(dir, "crash.log") }

// setupCrashLog starts writing fatal crash output to crash.log. It returns
// a short description of a crash from the previous run, if there was one.
func setupCrashLog(dirs ...string) (previous string) {
	for _, d := range dirs {
		if d != "" {
			if err := os.MkdirAll(d, 0o755); err == nil {
				crashDirs = append(crashDirs, d)
			}
		}
	}
	if len(crashDirs) == 0 {
		return ""
	}
	main := crashPath(crashDirs[0])
	// Did the last run end in a crash? (A crash leaves text after the last "started" line.)
	if b, err := os.ReadFile(main); err == nil {
		s := string(b)
		if i := strings.LastIndex(s, "=== Kuppjeger "); i >= 0 {
			tail := s[i:]
			if j := strings.Index(tail, "\n"); j >= 0 && strings.TrimSpace(tail[j:]) != "" {
				previous = firstLines(strings.TrimSpace(tail[j:]), 3)
			}
		}
		if len(b) > 2<<20 { // keep it small
			os.WriteFile(main, b[len(b)-(1<<20):], 0o644)
		}
	}
	f, err := os.OpenFile(main, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return previous
	}
	crashFile = f
	fmt.Fprintf(f, "\r\n=== Kuppjeger %s started %s ===\r\n", appVersion, time.Now().Format("2006-01-02 15:04:05"))
	debug.SetCrashOutput(f, debug.CrashOptions{})
	// copy to the other folders so the report is easy to find
	for _, d := range crashDirs[1:] {
		if b, err := os.ReadFile(main); err == nil {
			os.WriteFile(crashPath(d), b, 0o644)
		}
	}
	return previous
}

func firstLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.TrimSpace(strings.Join(lines, " "))
}

// trace records a user action for crash reports.
func trace(format string, a ...any) {
	line := time.Now().Format("15:04:05") + "  " + fmt.Sprintf(format, a...)
	crashMu.Lock()
	trail = append(trail, line)
	if len(trail) > 300 {
		trail = trail[len(trail)-300:]
	}
	crashMu.Unlock()
	if len(crashDirs) > 0 {
		p := filepath.Join(crashDirs[0], "activity.log")
		if st, err := os.Stat(p); err == nil && st.Size() > 256<<10 {
			os.Rename(p, p+".old")
		}
		if f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			f.WriteString(time.Now().Format("2006-01-02 ") + line + "\r\n")
			f.Close()
		}
	}
}

// caughtErrors counts reportPanic calls (the window test fails if any).
var caughtErrors atomic.Int32

// reportPanic writes a caught error with its stack and recent actions.
func reportPanic(where string, r any) {
	caughtErrors.Add(1)
	stack := string(debug.Stack())
	crashMu.Lock()
	recent := append([]string(nil), trail...)
	crashMu.Unlock()
	if len(recent) > 25 {
		recent = recent[len(recent)-25:]
	}
	report := fmt.Sprintf("\r\n--- %s  CAUGHT ERROR in %s (version %s): %v\r\n%s\r\nRecent actions:\r\n%s\r\n",
		time.Now().Format("2006-01-02 15:04:05"), where, appVersion, r, strings.ReplaceAll(stack, "\n", "\r\n"), strings.Join(recent, "\r\n"))
	for _, d := range crashDirs {
		if f, err := os.OpenFile(crashPath(d), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			f.WriteString(report)
			f.Close()
		}
	}
	if crashLogger != nil {
		crashLogger(fmt.Sprintf("Error caught in %s: %v (details in crash.log)", where, r))
	}
}

// safeGo runs fn in a goroutine; a panic is logged instead of killing the program.
func safeGo(where string, fn func()) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				reportPanic(where, r)
			}
		}()
		fn()
	}()
}

// ---------------------------------------------------------------- freeze watchdog

var uiBeat atomic.Int64

// heartbeat is called by the window's timer; the watchdog notices when it stops.
func heartbeat() { uiBeat.Store(time.Now().UnixNano()) }

// startWatchdog writes all goroutine stacks to crash.log if the window stops
// responding for 20 seconds, so freezes can be diagnosed too.
func startWatchdog() {
	heartbeat()
	go func() {
		reported := false
		last := time.Now()
		for {
			time.Sleep(5 * time.Second)
			if gap := time.Since(last).Round(0); gap > time.Minute {
				// the computer slept (lid closed, sleep mode): that is not the window hanging
				heartbeat()
			}
			last = time.Now()
			stuck := time.Since(time.Unix(0, uiBeat.Load()))
			if stuck > 20*time.Second && !reported {
				reported = true
				buf := make([]byte, 1<<20)
				n := runtime.Stack(buf, true)
				crashMu.Lock()
				recent := append([]string(nil), trail...)
				crashMu.Unlock()
				if len(recent) > 25 {
					recent = recent[len(recent)-25:]
				}
				report := fmt.Sprintf("\r\n--- %s  WINDOW NOT RESPONDING for %s (version %s)\r\nRecent actions:\r\n%s\r\nAll goroutines:\r\n%s\r\n",
					time.Now().Format("2006-01-02 15:04:05"), stuck.Round(time.Second), appVersion, strings.Join(recent, "\r\n"), strings.ReplaceAll(string(buf[:n]), "\n", "\r\n"))
				for _, d := range crashDirs {
					if f, err := os.OpenFile(crashPath(d), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
						f.WriteString(report)
						f.Close()
					}
				}
			}
			if stuck < 10*time.Second {
				reported = false
			}
		}
	}()
}
