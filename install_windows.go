//go:build windows

package main

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

const (
	runKey       = `Software\Microsoft\Windows\CurrentVersion\Run`
	uninstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\Kuppjeger`
	appKey       = `Software\Kuppjeger`
)

func installDir() string {
	base := knownFolder(folderLocalApp)
	if base == "" {
		base = os.Getenv("LOCALAPPDATA")
	}
	return filepath.Join(base, "Programs", "Kuppjeger")
}

func installedExe() string { return filepath.Join(installDir(), "Kuppjeger.exe") }

func currentExe() string {
	p, _ := os.Executable()
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return p
}

func isInstalledCopy() bool {
	return strings.EqualFold(filepath.Clean(currentExe()), filepath.Clean(installedExe()))
}

func dataDirWin() string {
	if uiTestDir != "" {
		d := filepath.Join(uiTestDir, "data")
		os.MkdirAll(d, 0o755)
		return d
	}
	docs := knownFolder(folderDocuments)
	if docs == "" {
		home, _ := os.UserHomeDir()
		docs = home
	}
	d := filepath.Join(docs, "Kuppjeger")
	if previewMode {
		// A preview works on its own copy of the real data.
		p := filepath.Join(docs, "Kuppjeger-preview")
		marker := filepath.Join(p, "preview-of.txt")
		old, _ := os.ReadFile(marker)
		if !fileExists(filepath.Join(p, "settings.json")) || strings.TrimSpace(string(old)) != appVersion {
			// fresh copy of the real data for each new preview version
			defer os.WriteFile(marker, []byte(appVersion), 0o644)
			os.MkdirAll(p, 0o755)
			for _, f := range []string{"settings.json", "searches.json", "listings.json", "state.json", "stats.json", "sweeps.json"} {
				if fileExists(filepath.Join(d, f)) {
					copyFile(filepath.Join(d, f), filepath.Join(p, f))
				}
			}
		}
		return p
	}
	os.MkdirAll(d, 0o755)
	return d
}

func hiddenCmd(name string, args ...string) *exec.Cmd {
	c := exec.Command(name, args...)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	return c
}

func runPowerShell(script string) error {
	u := utf16.Encode([]rune(script))
	b := make([]byte, len(u)*2)
	for i, v := range u {
		b[i*2], b[i*2+1] = byte(v), byte(v>>8)
	}
	return hiddenCmd("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-EncodedCommand", base64.StdEncoding.EncodeToString(b)).Run()
}

func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func makeShortcut(lnk, target, args, icon string) error {
	os.MkdirAll(filepath.Dir(lnk), 0o755)
	script := `$s = (New-Object -ComObject WScript.Shell).CreateShortcut(` + psQuote(lnk) + `)
$s.TargetPath = ` + psQuote(target) + `
$s.Arguments = ` + psQuote(args) + `
$s.WorkingDirectory = ` + psQuote(filepath.Dir(target)) + `
$s.IconLocation = ` + psQuote(icon) + `
$s.Description = 'Markedsloggen - the vehicle market on FINN'
$s.Save()`
	return runPowerShell(script)
}

func startMenuShortcut() string { return filepath.Join(knownFolder(folderPrograms), "Markedsloggen.lnk") }
func desktopShortcut() string   { return filepath.Join(knownFolder(folderDesktop), "Markedsloggen.lnk") }
func addonShortcut() string     { return filepath.Join(knownFolder(folderPrograms), "Kuppjeger.lnk") }

// shortcuts from before the rename (Kuppjeger was the main program then)
func oldShortcuts() (desktop, builder string) {
	return filepath.Join(knownFolder(folderDesktop), "Kuppjeger.lnk"), filepath.Join(knownFolder(folderPrograms), "Kuppjeger Data Builder.lnk")
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst + ".tmp")
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	os.Remove(dst)
	return os.Rename(dst+".tmp", dst)
}

func writeIconFile() string {
	p := filepath.Join(installDir(), "Kuppjeger.ico")
	os.MkdirAll(installDir(), 0o755)
	os.WriteFile(p, iconFile(), 0o644)
	return p
}

// registerApp writes the Apps & features entry and shortcuts for the installed copy.
func registerApp(desktop bool) {
	exe := installedExe()
	ico := writeIconFile()
	oldDesk, oldBuilder := oldShortcuts()
	if fileExists(oldDesk) { // the old desktop shortcut becomes a Markedsloggen one
		os.Remove(oldDesk)
		desktop = true
	}
	os.Remove(oldBuilder)
	makeShortcut(startMenuShortcut(), exe, "", ico)
	makeShortcut(addonShortcut(), exe, "--kuppjeger", ico)
	if desktop || fileExists(desktopShortcut()) {
		makeShortcut(desktopShortcut(), exe, "", ico)
	}
	regSetString(uninstallKey, "DisplayName", "Markedsloggen – the vehicle market on FINN")
	regSetString(uninstallKey, "DisplayVersion", appVersion)
	regSetString(uninstallKey, "Publisher", "Markedsloggen")
	regSetString(uninstallKey, "DisplayIcon", ico)
	regSetString(uninstallKey, "InstallLocation", installDir())
	regSetString(uninstallKey, "UninstallString", `"`+exe+`" --uninstall`)
	regSetDWORD(uninstallKey, "NoModify", 1)
	regSetDWORD(uninstallKey, "NoRepair", 1)
	regSetString(appKey, "Version", appVersion)
}

// install copies the running program into the install folder.
func install(desktop, autostart bool) error {
	if previewMode {
		return errors.New("a preview copy can't be installed; use the normal Kuppjeger.exe")
	}
	if err := os.MkdirAll(installDir(), 0o755); err != nil {
		return err
	}
	if err := copyFile(currentExe(), installedExe()); err != nil {
		return fmt.Errorf("could not copy the program: %v", err)
	}
	registerApp(desktop)
	setBuilderAutostart(autostart)
	return nil
}

func autostartEnabled() bool { return regGetString(runKey, "Kuppjeger") != "" }

func setAutostart(on bool) error {
	if previewMode {
		return errors.New("not changed from a preview copy")
	}
	if !on {
		regDeleteValue(runKey, "Kuppjeger")
		return nil
	}
	exe := currentExe()
	if fileExists(installedExe()) {
		exe = installedExe()
	}
	return regSetString(runKey, "Kuppjeger", `"`+exe+`" --kuppjeger --background`)
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// uninstall removes the program, shortcuts and registry entries. The data
// folder (searches and history) is kept unless removeData is true.
func uninstall(removeData bool, dataDir string) {
	if previewMode {
		return
	}
	regDeleteValue(runKey, "Kuppjeger")
	regDeleteValue(runKey, "KuppjegerDataBuilder")
	oldDesk, oldBuilder := oldShortcuts()
	os.Remove(oldDesk)
	os.Remove(oldBuilder)
	os.Remove(addonShortcut())
	regDeleteKey(uninstallKey)
	regDeleteKey(appKey)
	os.Remove(startMenuShortcut())
	os.Remove(desktopShortcut())
	dir := installDir()
	// The program folder is deleted a few seconds after this process exits.
	cmd := `ping 127.0.0.1 -n 5 >nul & rmdir /s /q "` + dir + `"`
	if removeData && dataDir != "" {
		cmd += ` & rmdir /s /q "` + dataDir + `"`
	}
	hiddenCmd("cmd.exe", "/c", cmd).Start()
}

// applyUpdate swaps in the new program and starts it. The old version is kept
// as Kuppjeger.previous.exe so it can be rolled back.
func applyUpdate(p *UpdatePackage) error {
	if previewMode {
		return errors.New("a preview copy is never updated")
	}
	exe := currentExe()
	dir := filepath.Dir(exe)
	newPath := filepath.Join(dir, "Kuppjeger.new.exe")
	prev := filepath.Join(dir, "Kuppjeger.previous.exe")
	if err := os.WriteFile(newPath, p.exe, 0o755); err != nil {
		return fmt.Errorf("could not write the new version: %v", err)
	}
	if err := os.Remove(prev); err != nil && fileExists(prev) {
		// still in use (e.g. Markedsloggen runs it): move it out of the way
		os.Rename(prev, filepath.Join(dir, fmt.Sprintf("Kuppjeger.old-%d.exe", time.Now().Unix())))
	}
	if olds, _ := filepath.Glob(filepath.Join(dir, "Kuppjeger.old-*.exe")); len(olds) > 0 {
		for _, o := range olds {
			os.Remove(o) // best effort; files still in use stay until next time
		}
	}
	if err := os.Rename(exe, prev); err != nil {
		os.Remove(newPath)
		return fmt.Errorf("could not move the old version aside: %v", err)
	}
	if err := os.Rename(newPath, exe); err != nil {
		os.Rename(prev, exe)
		return fmt.Errorf("could not put the new version in place: %v", err)
	}
	if err := exec.Command(exe, "--after-update", appVersion).Start(); err != nil {
		os.Rename(exe, newPath)
		os.Rename(prev, exe)
		return fmt.Errorf("could not start the new version: %v", err)
	}
	return nil
}

// rollback restores Kuppjeger.previous.exe.
func rollback() error {
	exe := currentExe()
	prev := filepath.Join(filepath.Dir(exe), "Kuppjeger.previous.exe")
	if !fileExists(prev) {
		return errors.New("there is no previous version to go back to")
	}
	bad := filepath.Join(filepath.Dir(exe), "Kuppjeger.rolledback.exe")
	os.Remove(bad)
	if err := os.Rename(exe, bad); err != nil {
		return err
	}
	if err := os.Rename(prev, exe); err != nil {
		os.Rename(bad, exe)
		return err
	}
	return exec.Command(exe, "--after-update", appVersion).Start()
}

// Single instance --------------------------------------------------------

var instanceMutex uintptr

// acquireInstance returns true if this is the only running Kuppjeger.
// waitFor lets a freshly updated copy wait for the old one to exit.
func acquireInstance(waitFor time.Duration) bool {
	name := "Local\\Kuppjeger.SingleInstance"
	if previewMode {
		name = "Local\\Kuppjeger.Preview"
	}
	if appMode == modeBuilder {
		name = "Local\\Kuppjeger.DataBuilder" // one builder at a time, preview or not
	}
	h, _, err := pCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(u16(name))))
	if h == 0 {
		return true
	}
	instanceMutex = h
	if errno, ok := err.(syscall.Errno); !ok || errno != 183 /*ERROR_ALREADY_EXISTS*/ {
		pWaitForSingleObj.Call(h, 0)
		return true
	}
	r, _, _ := pWaitForSingleObj.Call(h, uintptr(waitFor/time.Millisecond))
	return r == 0 || r == 0x80 // signalled or abandoned
}

func releaseInstance() {
	if instanceMutex != 0 {
		pReleaseMutex.Call(instanceMutex)
		pCloseHandle.Call(instanceMutex)
		instanceMutex = 0
	}
}
