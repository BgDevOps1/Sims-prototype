// MediaGrab (desktop): a tiny local app. Double-click it, it starts a server on
// 127.0.0.1 and opens its interface in your browser. Everything runs on your PC;
// the only network traffic is yt-dlp fetching the video you asked for.
package main

import (
	"bufio"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed web
var webFS embed.FS

type Job struct {
	mu      sync.Mutex
	ID      string  `json:"id"`
	State   string  `json:"state"` // running | done | error
	Percent float64 `json:"percent"`
	Line    string  `json:"line"`
	File    string  `json:"file"`
	Error   string  `json:"error"`
}

func (j *Job) snapshot() Job {
	j.mu.Lock()
	defer j.mu.Unlock()
	return Job{ID: j.ID, State: j.State, Percent: j.Percent, Line: j.Line, File: j.File, Error: j.Error}
}

var (
	jobs     = map[string]*Job{}
	jobsMu   sync.Mutex
	jobSeq   int
	toolsDir string
	outDir   string
	lastPing = time.Now()
	pingMu   sync.Mutex
	pingSeen bool
	progRe   = regexp.MustCompile(`\[download\]\s+([0-9.]+)%`)
)

func tool(name string) string {
	local := filepath.Join(toolsDir, name+exeSuffix())
	if _, err := os.Stat(local); err == nil {
		return local
	}
	return name // fall back to PATH
}

func main() {
	exe, _ := os.Executable()
	base := filepath.Dir(exe)
	toolsDir = filepath.Join(base, "tools")
	home, _ := os.UserHomeDir()
	outDir = filepath.Join(home, "Downloads", "MediaGrab")
	if v := os.Getenv("MEDIAGRAB_OUT"); v != "" {
		outDir = v
	}
	if v := os.Getenv("MEDIAGRAB_TOOLS"); v != "" {
		toolsDir = v
	}
	os.MkdirAll(outDir, 0o755)

	sub, _ := fs.Sub(webFS, "web")
	mux := http.NewServeMux()
	mux.Handle("/", http.FileServer(http.FS(sub)))
	mux.HandleFunc("/api/ping", handlePing)
	mux.HandleFunc("/api/info", handleInfo)
	mux.HandleFunc("/api/download", handleDownload)
	mux.HandleFunc("/api/job", handleJob)
	mux.HandleFunc("/api/update", handleUpdate)
	mux.HandleFunc("/api/open-folder", handleOpenFolder)
	mux.HandleFunc("/api/library", handleLibrary)
	mux.HandleFunc("/api/delete", handleDelete)
	mux.HandleFunc("/files/", handleFile)
	mux.HandleFunc("/api/quit", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]bool{"ok": true})
		go func() { time.Sleep(200 * time.Millisecond); os.Exit(0) }()
	})

	ln, err := net.Listen("tcp", "127.0.0.1:8765")
	if err != nil {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			fmt.Fprintln(os.Stderr, "cannot listen:", err)
			os.Exit(1)
		}
	}
	addr := "http://" + ln.Addr().String() + "/"
	fmt.Println("MediaGrab running at", addr, "- files go to", outDir)
	if os.Getenv("MEDIAGRAB_NO_BROWSER") == "" {
		go func() { time.Sleep(300 * time.Millisecond); c := openCmd(addr); hideWindow(c); c.Start() }()
	}
	// Exit automatically once the browser tab has been closed (no pings for 45s).
	go func() {
		for range time.Tick(5 * time.Second) {
			pingMu.Lock()
			gone := pingSeen && time.Since(lastPing) > 45*time.Second
			pingMu.Unlock()
			if gone && !anyRunning() {
				os.Exit(0)
			}
		}
	}()
	srv := &http.Server{Handler: guard(mux)}
	if err := srv.Serve(ln); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
}

// guard blocks other websites from driving the local server (DNS rebinding / CSRF).
func guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if host != "127.0.0.1" && host != "localhost" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPost {
			if o := r.Header.Get("Origin"); o != "" {
				u, err := url.Parse(o)
				if err != nil || u.Host != r.Host {
					http.Error(w, "forbidden", http.StatusForbidden)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func anyRunning() bool {
	jobsMu.Lock()
	defer jobsMu.Unlock()
	for _, j := range jobs {
		if j.snapshot().State == "running" {
			return true
		}
	}
	return false
}

func handlePing(w http.ResponseWriter, r *http.Request) {
	pingMu.Lock()
	lastPing, pingSeen = time.Now(), true
	pingMu.Unlock()
	writeJSON(w, map[string]bool{"ok": true})
}

func handleInfo(w http.ResponseWriter, r *http.Request) {
	ver := "not found"
	c := exec.Command(tool("yt-dlp"), "--version")
	hideWindow(c)
	if out, err := c.Output(); err == nil {
		ver = strings.TrimSpace(string(out))
	}
	ff := false
	c2 := exec.Command(tool("ffmpeg"), "-version")
	hideWindow(c2)
	if c2.Run() == nil {
		ff = true
	}
	writeJSON(w, map[string]any{"ytdlp": ver, "ffmpeg": ff, "outDir": outDir})
}

func handleDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", 405)
		return
	}
	var req struct{ URL, Format string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "bad request", 400)
		return
	}
	u, err := url.Parse(strings.TrimSpace(req.URL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		http.Error(w, "Enter a valid http(s) link", 400)
		return
	}
	args := []string{"--no-playlist", "--newline", "--no-mtime", "--no-simulate",
		"--print", "after_move:filepath", "--progress",
		"-o", filepath.Join(outDir, "%(title).80s.%(ext)s"), "--ffmpeg-location", toolsDirOrEmpty()}
	if req.Format == "mp3" {
		args = append(args, "-x", "--audio-format", "mp3", "--audio-quality", "0")
	} else {
		args = append(args, "-f", "bv*[ext=mp4]+ba[ext=m4a]/b[ext=mp4]/bv*+ba/b", "--merge-output-format", "mp4")
	}
	args = append(args, "--", u.String()) // "--" so a link can never be read as an option

	jobsMu.Lock()
	jobSeq++
	job := &Job{ID: strconv.Itoa(jobSeq), State: "running", Line: "Starting…"}
	jobs[job.ID] = job
	jobsMu.Unlock()
	go runJob(job, args)
	writeJSON(w, map[string]string{"id": job.ID})
}

func toolsDirOrEmpty() string {
	if _, err := os.Stat(filepath.Join(toolsDir, "ffmpeg"+exeSuffix())); err == nil {
		return toolsDir
	}
	return "" // yt-dlp then looks on PATH
}

func runJob(job *Job, args []string) {
	if toolsDirOrEmpty() == "" { // drop the empty --ffmpeg-location pair
		for i, a := range args {
			if a == "--ffmpeg-location" {
				args = append(args[:i], args[i+2:]...)
				break
			}
		}
	}
	c := exec.Command(tool("yt-dlp"), args...)
	hideWindow(c)
	stdout, _ := c.StdoutPipe()
	c.Stderr = c.Stdout
	if err := c.Start(); err != nil {
		job.mu.Lock()
		job.State, job.Error = "error", "Could not start yt-dlp: "+err.Error()
		job.mu.Unlock()
		return
	}
	var last, errLine, file string
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if m := progRe.FindStringSubmatch(line); m != nil {
			p, _ := strconv.ParseFloat(m[1], 64)
			job.mu.Lock()
			job.Percent, job.Line = p, line
			job.mu.Unlock()
			continue
		}
		if strings.HasPrefix(line, "ERROR") {
			errLine = line
		}
		if filepath.IsAbs(line) && strings.HasPrefix(line, outDir) {
			file = line // the --print after_move:filepath result
		}
		last = line
		job.mu.Lock()
		job.Line = line
		job.mu.Unlock()
	}
	err := c.Wait()
	job.mu.Lock()
	defer job.mu.Unlock()
	if err != nil || file == "" {
		job.State = "error"
		job.Error = firstNonEmpty(errLine, last, "Download failed")
		return
	}
	job.State, job.Percent, job.File = "done", 100, file
	job.Line = "Saved: " + filepath.Base(file)
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

func handleJob(w http.ResponseWriter, r *http.Request) {
	jobsMu.Lock()
	j := jobs[r.URL.Query().Get("id")]
	jobsMu.Unlock()
	if j == nil {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, j.snapshot())
}

func handleUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", 405)
		return
	}
	c := exec.Command(tool("yt-dlp"), "-U")
	hideWindow(c)
	out, err := c.CombinedOutput()
	msg := strings.TrimSpace(string(out))
	if err != nil {
		msg = "Update failed: " + msg
	}
	writeJSON(w, map[string]string{"message": msg})
}

func handleOpenFolder(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", 405)
		return
	}
	c := openCmd(outDir)
	hideWindow(c)
	c.Start()
	writeJSON(w, map[string]bool{"ok": true})
}

// ---- Library: list / play / delete what has been saved in outDir ----

var mediaExt = map[string]string{".mp3": "audio", ".m4a": "audio", ".opus": "audio", ".ogg": "audio",
	".wav": "audio", ".flac": "audio", ".mp4": "video", ".webm": "video", ".mkv": "video", ".mov": "video"}

type LibItem struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	Size int64  `json:"size"`
	Time int64  `json:"time"`
}

// safePath maps a bare file name onto outDir; anything with a path in it is refused.
func safePath(name string) (string, bool) {
	if name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") {
		return "", false
	}
	if _, ok := mediaExt[strings.ToLower(filepath.Ext(name))]; !ok {
		return "", false
	}
	return filepath.Join(outDir, name), true
}

func handleLibrary(w http.ResponseWriter, r *http.Request) {
	items := []LibItem{}
	entries, _ := os.ReadDir(outDir)
	for _, e := range entries {
		kind, ok := mediaExt[strings.ToLower(filepath.Ext(e.Name()))]
		if e.IsDir() || !ok {
			continue
		}
		if info, err := e.Info(); err == nil {
			items = append(items, LibItem{e.Name(), kind, info.Size(), info.ModTime().Unix()})
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Time > items[j].Time })
	writeJSON(w, items)
}

func handleFile(w http.ResponseWriter, r *http.Request) {
	name, err := url.PathUnescape(strings.TrimPrefix(r.URL.Path, "/files/"))
	p, ok := safePath(name)
	if err != nil || !ok {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, _ := f.Stat()
	if r.URL.Query().Get("dl") == "1" {
		w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(name))
	}
	http.ServeContent(w, r, name, info.ModTime(), f) // handles Range, so seeking works
}

func handleDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", 405)
		return
	}
	var req struct{ Name string }
	json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&req)
	p, ok := safePath(req.Name)
	if !ok {
		http.Error(w, "bad name", 400)
		return
	}
	if err := os.Remove(p); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}
