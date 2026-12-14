package main

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// appVersion is set at build time: -ldflags "-X main.appVersion=1.0.0"
var appVersion = "1.0.0"

// Updates must be signed with the private half of this key.
const trustedPublicKey = "eFGTP1l5y2LDkWhvafkA/iMZp8KTyMQPdONZf0mf5+Q="

const updateExt = ".kjup"

type UpdateManifest struct {
	App       string `json:"app"`
	Version   string `json:"version"`
	Notes     string `json:"notes"`
	ExeSHA256 string `json:"exeSha256"`
	Released  string `json:"released"`
}

type UpdatePackage struct {
	Path     string
	Manifest UpdateManifest
	Signed   bool // signature checked against the trusted key
	exe      []byte
}

// compareVersions returns -1, 0 or 1.
func compareVersions(a, b string) int {
	pa, pb := strings.Split(strings.TrimPrefix(a, "v"), "."), strings.Split(strings.TrimPrefix(b, "v"), ".")
	for i := 0; i < 3; i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

// OpenUpdate reads and checks a .kjup update file.
func OpenUpdate(path string) (*UpdatePackage, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, errors.New("not a Kuppjeger update file")
	}
	files := map[string][]byte{}
	for _, f := range zr.File {
		if f.UncompressedSize64 > 200<<20 {
			return nil, errors.New("update file too large")
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return nil, err
		}
		files[f.Name] = b
	}
	mb, exe, sig := files["manifest.json"], files["Kuppjeger.exe"], files["manifest.sig"]
	if mb == nil || exe == nil {
		return nil, errors.New("update file is incomplete")
	}
	p := &UpdatePackage{Path: path, exe: exe}
	if err := json.Unmarshal(mb, &p.Manifest); err != nil || p.Manifest.App != "Kuppjeger" || p.Manifest.Version == "" {
		return nil, errors.New("update file has no valid description")
	}
	sum := sha256.Sum256(exe)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), p.Manifest.ExeSHA256) {
		return nil, errors.New("update file is damaged (checksum mismatch)")
	}
	if sig != nil {
		pub, _ := base64.StdEncoding.DecodeString(trustedPublicKey)
		raw, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sig)))
		p.Signed = len(raw) == ed25519.SignatureSize && ed25519.Verify(pub, mb, raw)
	}
	return p, nil
}

// BuildUpdate creates a signed .kjup (used by the signing tool and tests).
func BuildUpdate(out string, exe []byte, version, notes string, seed []byte) error {
	sum := sha256.Sum256(exe)
	m := UpdateManifest{App: "Kuppjeger", Version: version, Notes: notes, ExeSHA256: hex.EncodeToString(sum[:]), Released: time.Now().Format("2006-01-02")}
	mb, _ := json.MarshalIndent(m, "", "  ")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name string, b []byte) {
		w, _ := zw.Create(name)
		w.Write(b)
	}
	add("manifest.json", mb)
	if seed != nil {
		sig := ed25519.Sign(ed25519.NewKeyFromSeed(seed), mb)
		add("manifest.sig", []byte(base64.StdEncoding.EncodeToString(sig)))
	}
	add("Kuppjeger.exe", exe)
	if err := zw.Close(); err != nil {
		return err
	}
	return os.WriteFile(out, buf.Bytes(), 0o644)
}

// findLocalUpdates looks in the given folders for signed updates newer than this version.
func findLocalUpdates(dirs []string) (*UpdatePackage, []string) {
	var best *UpdatePackage
	var rejected []string
	for _, d := range dirs {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), updateExt) {
				continue
			}
			p, err := OpenUpdate(filepath.Join(d, e.Name()))
			if err != nil {
				rejected = append(rejected, e.Name()+": "+err.Error())
				continue
			}
			if !p.Signed {
				rejected = append(rejected, e.Name()+": not signed by Kuppjeger's key (use Install update from file to override)")
				continue
			}
			if compareVersions(p.Manifest.Version, appVersion) <= 0 {
				continue
			}
			if best == nil || compareVersions(p.Manifest.Version, best.Manifest.Version) > 0 {
				best = p
			}
		}
	}
	return best, rejected
}

// rawBase is where files in the GitHub repository are read from (a variable for tests).
var rawBase = "https://raw.githubusercontent.com/"

// checkGitHub looks for a newer version in the repository's "updates" folder
// (updates/latest.json + the .kjup it names), then in its latest release.
// A newer update is downloaded into dir. Returns the saved path or "".
func checkGitHub(repo, dir string) (string, string, error) {
	repo = strings.Trim(strings.TrimPrefix(strings.TrimSpace(repo), "https://github.com/"), "/")
	path, ver, err := checkGitHubFolder(repo, dir)
	if path != "" || (err == nil && ver != "") {
		return path, ver, err
	}
	p2, v2, err2 := checkGitHubRelease(repo, dir)
	if p2 != "" || err2 == nil {
		return p2, v2, nil
	}
	if err != nil {
		return "", "", err
	}
	return "", "", err2
}

func checkGitHubFolder(repo, dir string) (string, string, error) {
	if strings.Count(repo, "/") != 1 {
		return "", "", errors.New("GitHub repository should look like owner/name")
	}
	get := func(name string) (*http.Response, error) {
		req, _ := http.NewRequest("GET", rawBase+repo+"/HEAD/updates/"+name, nil)
		req.Header.Set("User-Agent", "Kuppjeger/"+appVersion)
		return (&http.Client{Timeout: 10 * time.Minute}).Do(req)
	}
	resp, err := get("latest.json")
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return "", "", errors.New("no updates folder in " + repo)
	}
	if resp.StatusCode != 200 {
		return "", "", fmt.Errorf("GitHub answered %d", resp.StatusCode)
	}
	var latest struct {
		Version string `json:"version"`
		File    string `json:"file"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&latest); err != nil || latest.Version == "" || latest.File == "" {
		return "", "", errors.New("updates/latest.json is not valid")
	}
	if compareVersions(latest.Version, appVersion) <= 0 {
		return "", latest.Version, nil
	}
	name := filepath.Base(latest.File)
	if !strings.HasSuffix(strings.ToLower(name), updateExt) {
		return "", latest.Version, errors.New("updates/latest.json does not name a " + updateExt + " file")
	}
	dst := filepath.Join(dir, name)
	if _, err := os.Stat(dst); err == nil {
		return dst, latest.Version, nil
	}
	dl, err := get(name)
	if err != nil {
		return "", latest.Version, err
	}
	defer dl.Body.Close()
	if dl.StatusCode != 200 {
		return "", latest.Version, fmt.Errorf("download answered %d", dl.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(dl.Body, 200<<20))
	if err != nil {
		return "", latest.Version, err
	}
	if err := os.WriteFile(dst+".part", b, 0o644); err != nil {
		return "", latest.Version, err
	}
	return dst, latest.Version, os.Rename(dst+".part", dst)
}

// checkGitHubRelease downloads the newest .kjup attached to the repository's latest release.
func checkGitHubRelease(repo, dir string) (string, string, error) {
	if strings.Count(repo, "/") != 1 {
		return "", "", errors.New("GitHub repository should look like owner/name")
	}
	req, _ := http.NewRequest("GET", "https://api.github.com/repos/"+repo+"/releases/latest", nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Kuppjeger/"+appVersion)
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return "", "", errors.New("no releases found in " + repo)
	}
	if resp.StatusCode != 200 {
		return "", "", fmt.Errorf("GitHub answered %d", resp.StatusCode)
	}
	var rel struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
			Size int64  `json:"size"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return "", "", err
	}
	if compareVersions(rel.TagName, appVersion) <= 0 {
		return "", rel.TagName, nil
	}
	for _, a := range rel.Assets {
		if !strings.HasSuffix(strings.ToLower(a.Name), updateExt) {
			continue
		}
		dst := filepath.Join(dir, a.Name)
		if st, err := os.Stat(dst); err == nil && st.Size() == a.Size {
			return dst, rel.TagName, nil
		}
		r2, _ := http.NewRequest("GET", a.URL, nil)
		r2.Header.Set("User-Agent", "Kuppjeger/"+appVersion)
		dl, err := (&http.Client{Timeout: 10 * time.Minute}).Do(r2)
		if err != nil {
			return "", rel.TagName, err
		}
		defer dl.Body.Close()
		if dl.StatusCode != 200 {
			return "", rel.TagName, fmt.Errorf("download answered %d", dl.StatusCode)
		}
		b, err := io.ReadAll(io.LimitReader(dl.Body, 200<<20))
		if err != nil {
			return "", rel.TagName, err
		}
		if err := os.WriteFile(dst+".part", b, 0o644); err != nil {
			return "", rel.TagName, err
		}
		return dst, rel.TagName, os.Rename(dst+".part", dst)
	}
	return "", rel.TagName, errors.New("the latest release has no " + updateExt + " file")
}
