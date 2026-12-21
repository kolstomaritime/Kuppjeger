package main

// The home server shares its market database with the Windows program:
//
//	GET /v1/files          → the files that may be copied (path, size, time)
//	GET /v1/files/<path>   → one of them (Range works, for files that only grow)
//
// Only data files are shared. builder.json (which holds the Statens vegvesen
// key), unfinished passes, backups and anything else in the folder are not.
//
// syncFromServer is the Windows side: it fetches what changed since the last
// time into the local database folder, so statistics, tools and the dashboard
// keep working from local files – also when the server can't be reached.

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

type RemoteFile struct {
	Path string `json:"path"` // with forward slashes, relative to the data folder
	Size int64  `json:"size"`
	Mod  int64  `json:"mod"` // modification time, unix nanoseconds
}

type RemoteList struct {
	Version string       `json:"version"`
	Now     time.Time    `json:"now"`
	Files   []RemoteFile `json:"files"`
}

var remoteFileRe = regexp.MustCompile(`^(catalog\.json|openstats\.json|ofv-owner-changes\.json|summary/[a-z0-9.\-]+\.json|shards/[a-z0-9.\-]+\.(json\.gz|plates\.json|register\.jsonl|outcome\.jsonl))$`)

// sharedPath says whether a data file may be copied from the server.
func sharedPath(p string) bool {
	return remoteFileRe.MatchString(p) && !strings.Contains(p, "..") && !strings.Contains(p, ".partial.")
}

// appendOnly files only ever grow, so a copy can fetch just the new end.
func appendOnly(p string) bool { return strings.HasSuffix(p, ".jsonl") }

func listSharedFiles(root string) []RemoteFile {
	var out []RemoteFile
	for _, dir := range []string{"", "summary", "shards"} {
		ents, _ := os.ReadDir(filepath.Join(root, dir))
		for _, e := range ents {
			if e.IsDir() {
				continue
			}
			p := e.Name()
			if dir != "" {
				p = dir + "/" + p
			}
			if !sharedPath(p) {
				continue
			}
			if st, err := e.Info(); err == nil {
				out = append(out, RemoteFile{Path: p, Size: st.Size(), Mod: st.ModTime().UnixNano()})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// remoteFileRoutes adds /v1/files to the engine's web port.
func remoteFileRoutes(mux *http.ServeMux, root, version string) {
	mux.HandleFunc("/v1/files", func(w http.ResponseWriter, r *http.Request) {
		writeJSON200(w, 200, RemoteList{Version: version, Now: time.Now(), Files: listSharedFiles(root)})
	})
	mux.HandleFunc("/v1/files/", func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/v1/files/")
		if !sharedPath(p) {
			http.NotFound(w, r)
			return
		}
		f, err := os.Open(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || st.IsDir() {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(w, r, "", st.ModTime(), f)
	})
}

// ---------------------------------------------------------------- the Windows side

// syncState remembers what each local copy was when it was fetched.
type syncState struct {
	Server  string                `json:"server"`
	Version string                `json:"version"`
	Last    time.Time             `json:"last"` // the last fetch that worked
	Files   map[string]RemoteFile `json:"files"`
}

func syncStatePath(root string) string { return filepath.Join(root, "server-sync.json") }

func loadSyncState(root string) syncState {
	var s syncState
	readJSON(syncStatePath(root), &s)
	if s.Files == nil {
		s.Files = map[string]RemoteFile{}
	}
	return s
}

type SyncResult struct {
	Version string
	Changed []string // paths fetched (whole or the new end)
	Bytes   int64
	Took    time.Duration
}

// normServer turns what the user typed into a base address.
func normServer(addr string) string {
	a := strings.TrimRight(strings.TrimSpace(addr), "/")
	if a == "" {
		return ""
	}
	if !strings.Contains(a, "://") {
		a = "http://" + a
	}
	if i := strings.Index(a, "://"); i >= 0 && strings.HasPrefix(a, "http://") && !strings.Contains(a[i+3:], ":") && !strings.Contains(a[i+3:], "/") {
		a += ":8080"
	}
	return a
}

// syncFromServer copies the changed data files from the server into root.
// A file is replaced only once it has arrived whole.
func syncFromServer(root, server string, hc *http.Client, cancel <-chan struct{}) (SyncResult, error) {
	start := time.Now()
	base := normServer(server)
	var res SyncResult
	if base == "" {
		return res, fmt.Errorf("no server address")
	}
	resp, err := hc.Get(base + "/v1/files")
	if err != nil {
		return res, err
	}
	var list RemoteList
	if resp.StatusCode != 200 {
		resp.Body.Close()
		if resp.StatusCode == 404 {
			return res, fmt.Errorf("the server's engine is too old to share its data (no /v1/files) – it updates itself within minutes")
		}
		return res, fmt.Errorf("the server answered %s", resp.Status)
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&list)
	resp.Body.Close()
	if err != nil {
		return res, fmt.Errorf("the server's file list: %v", err)
	}
	res.Version = list.Version
	st := loadSyncState(root)
	if st.Server != base { // another server: start afresh
		st.Files = map[string]RemoteFile{}
	}
	st.Server, st.Version = base, list.Version
	save := func() { writeJSON(syncStatePath(root), st) }
	for _, f := range list.Files {
		select {
		case <-cancel:
			save()
			return res, fmt.Errorf("stopped")
		default:
		}
		if !sharedPath(f.Path) {
			continue
		}
		local := filepath.Join(root, filepath.FromSlash(f.Path))
		had, ok := st.Files[f.Path]
		lst, lerr := os.Stat(local)
		if ok && had.Size == f.Size && had.Mod == f.Mod && lerr == nil && lst.Size() == f.Size {
			continue // unchanged
		}
		var n int64
		if ok && appendOnly(f.Path) && lerr == nil && lst.Size() == had.Size && f.Size > had.Size {
			n, err = fetchTail(hc, base, f.Path, local, had.Size)
			if err != nil { // fall back to the whole file
				n, err = fetchWhole(hc, base, f.Path, local)
			}
		} else {
			n, err = fetchWhole(hc, base, f.Path, local)
		}
		if err != nil {
			if strings.Contains(err.Error(), "404") { // replaced on the server just then: next time
				continue
			}
			save()
			return res, fmt.Errorf("%s: %v", f.Path, err)
		}
		// what arrived is what the copy is now
		if nst, err := os.Stat(local); err == nil {
			f.Size = nst.Size()
		}
		st.Files[f.Path] = f
		res.Changed = append(res.Changed, f.Path)
		res.Bytes += n
	}
	st.Last = time.Now()
	save()
	res.Took = time.Since(start)
	return res, nil
}

func fetchWhole(hc *http.Client, base, p, local string) (int64, error) {
	resp, err := hc.Get(base + "/v1/files/" + p)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return 0, fmt.Errorf("server answered %d", resp.StatusCode)
	}
	os.MkdirAll(filepath.Dir(local), 0o755)
	tmp := local + ".dl"
	out, err := os.Create(tmp)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, resp.Body)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && resp.ContentLength >= 0 && n != resp.ContentLength {
		err = fmt.Errorf("cut off after %d of %d bytes", n, resp.ContentLength)
	}
	if err != nil {
		os.Remove(tmp)
		return n, err
	}
	// Rename replaces the old copy in one step (also on Windows), so a reader
	// never finds it missing; a reader holding it open can delay it a moment.
	for try := 0; ; try++ {
		if err = os.Rename(tmp, local); err == nil || try == 10 {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return n, err
}

// fetchTail fetches only what was added to a file that only grows.
func fetchTail(hc *http.Client, base, p, local string, from int64) (int64, error) {
	req, _ := http.NewRequest("GET", base+"/v1/files/"+p, nil)
	req.Header.Set("Range", "bytes="+strconv.FormatInt(from, 10)+"-")
	resp, err := hc.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || !strings.HasPrefix(resp.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", from)) {
		return 0, fmt.Errorf("no partial answer (%d)", resp.StatusCode)
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, err
	}
	f, err := os.OpenFile(local, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return 0, err
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return int64(len(b)), err
}

// fetchServerStatus reads what the engine is doing now.
func fetchServerStatus(hc *http.Client, server string) (EngineStatus, error) {
	var s EngineStatus
	resp, err := hc.Get(normServer(server) + "/v1/status")
	if err != nil {
		return s, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return s, fmt.Errorf("the server answered %s", resp.Status)
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&s)
	return s, err
}

// dropRegCache forgets a category's register answers, so they are read again
// from the file (after the server sent a newer one).
func dropRegCache(shardFile string) {
	regCaches.Lock()
	delete(regCaches.m, regCachePath(shardFile))
	regCaches.Unlock()
}
