//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unsafe"
)

func main() {
	args := os.Args[1:]
	has := func(f string) bool {
		for _, a := range args {
			if a == f {
				return true
			}
		}
		return false
	}
	afterUpdate := ""
	for i, a := range args {
		if a == "--after-update" && i+1 < len(args) {
			afterUpdate = args[i+1]
		}
	}
	for i, a := range args {
		if a == "--ui-test" && i+1 < len(args) {
			uiTestDir = args[i+1]
			os.MkdirAll(uiTestDir, 0o755)
		}
	}
	exeName := strings.ToLower(filepath.Base(currentExe()))
	previewMode = has("--preview") || strings.Contains(exeName, "preview") || uiTestDir != ""
	if has("--databuilder") || strings.Contains(exeName, "databuilder") || strings.Contains(exeName, "data builder") || strings.Contains(exeName, "data-builder") {
		appMode = modeBuilder
	}
	if previewMode {
		mainClass, dlgClass, canvasClass = "KuppjegerPreviewMain", "KuppjegerPreviewDialog", "KuppjegerPreviewCanvas"
	}
	if appMode == modeBuilder {
		mainClass, dlgClass, canvasClass = "KuppjegerBuilderMain", "KuppjegerBuilderDialog", "KuppjegerBuilderCanvas"
	}
	initUI()
	if appMode == modeBuilder {
		runBuilder(has("--background"), afterUpdate)
		return
	}

	if has("--uninstall") {
		dir := dataDirWin()
		if msgBox(0, "Remove Kuppjeger from this PC?\n\nYour searches and price history in "+dir+" are kept.", "Uninstall Kuppjeger", MB_YESNO|MB_ICONQUESTION) != IDYES {
			return
		}
		askRunningToQuit()
		msgBox(0, "Kuppjeger will now be removed. Your data folder is kept.", "Kuppjeger", MB_ICONINFO)
		uninstall(false, dir)
		return
	}

	// First run from a download: offer to install.
	if !previewMode && !isInstalledCopy() && !has("--background") && !has("--portable") && afterUpdate == "" {
		msg := "Install Kuppjeger on this PC?\n\n" +
			"• Installed just for you (no admin rights needed)\n" +
			"• Start menu and desktop shortcuts, listed in Settings → Apps\n" +
			"• Starts with Windows and sits in the tray, so it keeps watching FINN\n" +
			"• Updates install themselves from then on\n\n" +
			"Yes = install (recommended)    No = just run it from here this time"
		if fileExists(installedExe()) {
			msg = "Kuppjeger is already installed on this PC.\n\nReplace the installed copy with this one (" + appVersion + ")?\n\nYes = replace and start it    No = just run this copy"
		}
		switch msgBox(0, msg, "Kuppjeger "+appVersion, 0x3 /*MB_YESNOCANCEL*/ |MB_ICONQUESTION) {
		case IDYES:
			askRunningToQuit()
			if err := install(true, true); err != nil {
				msgBox(0, "Installation failed:\n"+err.Error()+"\n\nKuppjeger will run from here instead.", "Kuppjeger", MB_ICONWARNING)
				break
			}
			importOldData(filepath.Dir(currentExe()), dataDirWin())
			exec.Command(installedExe()).Start()
			return
		case 2: // Cancel
			return
		}
	}

	wait := time.Duration(0)
	if afterUpdate != "" {
		wait = 30 * time.Second
	}
	if !acquireInstance(wait) {
		// Already running: bring the other window forward.
		if !has("--background") {
			if h, _, _ := pFindWindowW.Call(uintptr(unsafe.Pointer(u16(mainClass))), 0); h != 0 {
				postMsg(h, msgShow, 0, 0)
			}
		}
		return
	}
	defer releaseInstance()

	dir := dataDirWin()
	exeDir := filepath.Dir(currentExe())
	prevCrash := setupCrashLog(exeDir, dir)
	if uiTestDir != "" {
		crashDirs = []string{uiTestDir}
		setupCrashLog(uiTestDir)
	} else {
		os.WriteFile(filepath.Join(exeDir, "datadir.txt"), []byte(dir+"\r\n"), 0o644)
	}
	defer func() {
		if r := recover(); r != nil {
			reportPanic("main", r)
		}
	}()
	trace("start %s (args %v)", appVersion, os.Args[1:])
	importOldData(exeDir, dir)
	st := newStore(dir)
	st.Load()
	crashLogger = func(s string) { st.logf("%s", s) }
	if prevCrash != "" {
		st.logf("Kuppjeger stopped unexpectedly last time: %s (full report in crash.log)", prevCrash)
	}
	st.mu.Lock()
	st.Save()
	st.mu.Unlock()
	if afterUpdate != "" {
		st.logf("Kuppjeger %s started after updating from %s", appVersion, afterUpdate)
		if isInstalledCopy() {
			registerApp(false)
		}
		// Keep the start-with-Windows entry pointing at the right file.
		if autostartEnabled() {
			setAutostart(true)
		}
	} else {
		st.logf("Kuppjeger %s started", appVersion)
	}
	os.Remove(filepath.Join(filepath.Dir(currentExe()), "Kuppjeger.rolledback.exe"))
	eng := newEngine(st, knownFolder(folderDownloads))
	eng.KDBRoot = KDBRoot(dir)
	if previewMode {
		eng.NoUpdates, eng.NoEmail = true, true
		st.logf("Running as a PREVIEW copy on %s (no updates, no emails, no changes to the real Kuppjeger)", dir)
	}
	if uiTestDir != "" {
		seedMainStore(st)
		st.mu.Lock()
		st.Save()
		st.mu.Unlock()
	}
	runApp(st, eng, nil, has("--background"), afterUpdate)
	if uiTestDir != "" {
		finishUITest()
	}
}

// runBuilder starts Kuppjeger Data Builder.
func runBuilder(background bool, afterUpdate string) {
	wait := time.Duration(0)
	if afterUpdate != "" {
		wait = 60 * time.Second
	}
	if !acquireInstance(wait) {
		if !background {
			if h, _, _ := pFindWindowW.Call(uintptr(unsafe.Pointer(u16(mainClass))), 0); h != 0 {
				postMsg(h, msgShow, 0, 0)
			}
		}
		return
	}
	defer releaseInstance()
	appData := dataDirWin()
	root := KDBRoot(appData)
	if uiTestDir != "" {
		root = filepath.Join(uiTestDir, "kdb")
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		// C:\ not writable here: keep the database in the user's own app data instead
		root = filepath.Join(knownFolder(folderLocalApp), "KuppjegerData")
		os.MkdirAll(root, 0o755)
		os.WriteFile(filepath.Join(appData, "database-location.txt"), []byte(root), 0o644)
	}
	exeDir := filepath.Dir(currentExe())
	prevCrash := setupCrashLog(exeDir, root)
	if uiTestDir != "" {
		crashDirs = nil
		setupCrashLog(uiTestDir)
	}
	defer func() {
		if r := recover(); r != nil {
			reportPanic("data builder main", r)
		}
	}()
	trace("start data builder %s (args %v)", appVersion, os.Args[1:])
	st := newStore(filepath.Join(root, "app"))
	os.MkdirAll(st.dir, 0o755)
	firstRun := !fileExists(filepath.Join(root, "builder.json"))
	st.Load()
	crashLogger = func(s string) { st.logf("%s", s) }
	if prevCrash != "" {
		st.logf("The Data Builder stopped unexpectedly last time: %s (full report in crash.log)", prevCrash)
	}
	k, err := OpenKDB(root, st.logf)
	if err != nil {
		msgBox(0, "The Data Builder can't use its database folder "+root+":\n\n"+err.Error(), "Kuppjeger Data Builder", MB_ICONERROR)
		return
	}
	st.mu.Lock()
	st.Save()
	st.mu.Unlock()
	if uiTestDir != "" {
		seedKDB(k)
	} else if firstRun {
		k.mu.Lock()
		k.Save()
		k.mu.Unlock()
		if err := setBuilderAutostart(true); err == nil {
			st.logf("The Data Builder will start with Windows (change this under Settings → Program)")
		}
	} else if builderAutostartEnabled() {
		setBuilderAutostart(true) // keep it pointing at the right program file
	}
	st.logf("Kuppjeger Data Builder %s started – database in %s", appVersion, root)
	runApp(st, nil, k, background, afterUpdate)
	if uiTestDir != "" {
		finishUITest()
	}
}

// askRunningToQuit closes a running Kuppjeger (e.g. before reinstalling).
func askRunningToQuit() {
	h, _, _ := pFindWindowW.Call(uintptr(unsafe.Pointer(u16(mainClass))), 0)
	if h == 0 {
		return
	}
	postMsg(h, msgQuitForUpd, 0, 0)
	for i := 0; i < 50; i++ {
		time.Sleep(200 * time.Millisecond)
		if h2, _, _ := pFindWindowW.Call(uintptr(unsafe.Pointer(u16(mainClass))), 0); h2 == 0 {
			break
		}
	}
	time.Sleep(500 * time.Millisecond)
}

// importOldData brings over searches from the first, browser-based Kuppjeger
// (which kept its files in a KuppjegerData folder next to the program).
func importOldData(fromDir, dataDir string) {
	old := filepath.Join(fromDir, "KuppjegerData")
	if !fileExists(filepath.Join(old, "searches.json")) || fileExists(filepath.Join(dataDir, "searches.json")) {
		return
	}
	for _, f := range []string{"settings.json", "searches.json", "listings.json", "log.txt"} {
		if fileExists(filepath.Join(old, f)) {
			copyFile(filepath.Join(old, f), filepath.Join(dataDir, f))
		}
	}
}
