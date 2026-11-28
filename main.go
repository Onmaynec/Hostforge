package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Server struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Game       string   `json:"game"`
	Executable string   `json:"executable"`
	Args       []string `json:"args"`
	Directory  string   `json:"directory"`
	Port       int      `json:"port,omitempty"`
	Version    string   `json:"version,omitempty"`
}

type Runtime struct {
	cmd      *exec.Cmd
	output   *os.File
	stdin    io.WriteCloser
	stopping bool
}

type App struct {
	mu       sync.Mutex
	servers  []Server
	running  map[string]*Runtime
	root     string
	token    string
	jobs     map[string]*InstallJob
	lastExit map[string]string
}

func id() string {
	b := make([]byte, 16)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b)
}

func (a *App) save() error {
	b, e := json.MarshalIndent(a.servers, "", "  ")
	if e != nil {
		return e
	}
	p := filepath.Join(a.root, "servers.json")
	if e = os.WriteFile(p+".tmp", b, 0600); e != nil {
		return e
	}
	return os.Rename(p+".tmp", p)
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func (a *App) api(w http.ResponseWriter, r *http.Request) {
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Hostforge-Token")), []byte(a.token)) != 1 {
		http.Error(w, "Unauthorized", 403)
		return
	}
	if r.Method != "GET" && r.Header.Get("Origin") != "http://127.0.0.1:8788" {
		http.Error(w, "Invalid origin", http.StatusForbidden)
		return
	}
	if r.URL.Path == "/api/install" || strings.HasPrefix(r.URL.Path, "/api/install/") || r.URL.Path == "/api/minecraft/versions" {
		a.installAPI(w, r)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()

	if r.URL.Path == "/api/servers" {
		switch r.Method {
		case "GET":
			type item struct {
				Server
				Running bool `json:"running"`
				Stopping bool `json:"stopping"`
				LastExit string `json:"last_exit,omitempty"`
			}
			out := []item{}
			for _, s := range a.servers {
				rt := a.running[s.ID]
				out = append(out, item{s, rt != nil, rt != nil && rt.stopping, a.lastExit[s.ID]})
			}
			reply(w, out)
		case "POST":
			var s Server
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&s) != nil || strings.TrimSpace(s.Name) == "" || len(s.Name) > 128 || !filepath.IsAbs(s.Executable) || !filepath.IsAbs(s.Directory) || len(s.Args) > 128 || s.Port < 0 || s.Port > 65535 || (s.Game != "minecraft" && s.Game != "cs2" && s.Game != "custom") {
				http.Error(w, "Invalid server: absolute executable and directory required", 400)
				return
			}
			if st, err := os.Stat(s.Directory); err != nil || !st.IsDir() {
				http.Error(w, "Working directory does not exist", 400)
				return
			}
			if st, err := os.Stat(s.Executable); err != nil || st.IsDir() {
				http.Error(w, "Executable does not exist", 400)
				return
			}
			s.ID = id()
			s.Version = ""
			a.servers = append(a.servers, s)
			if e := a.save(); e != nil {
				a.servers = a.servers[:len(a.servers)-1]
				http.Error(w, e.Error(), 500)
				return
			}
			reply(w, s)
		default:
			http.Error(w, "Method not allowed", 405)
		}
		return
	}

	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/servers/"), "/")
	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}
	for _, s := range a.servers {
		if s.ID != parts[0] {
			continue
		}
		p := filepath.Join(a.root, s.ID+".log")
		switch parts[1] {
		case "logs":
			if r.Method != "GET" {
				http.Error(w, "Method not allowed", 405)
				return
			}
			f, e := os.Open(p)
			if e != nil {
				reply(w, map[string]string{"log": ""})
				return
			}
			defer f.Close()
			st, e := f.Stat()
			if e == nil && st.Size() > 65536 {
				f.Seek(-65536, io.SeekEnd)
			}
			b, _ := io.ReadAll(io.LimitReader(f, 65536))
			reply(w, map[string]string{"log": string(b)})
			return
		case "start":
			if r.Method != "POST" {
				http.Error(w, "Method not allowed", 405)
				return
			}
			if a.running[s.ID] != nil {
				http.Error(w, "Already running", 409)
				return
			}
			if e := checkPort(s.Game, s.Port); e != nil {
				http.Error(w, e.Error(), 409)
				return
			}
			f, e := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
			if e != nil {
				http.Error(w, e.Error(), 500)
				return
			}
			cmd := exec.Command(s.Executable, s.Args...)
			cmd.Dir = s.Directory
			cmd.Stdout = f
			cmd.Stderr = f
			stdin, e := cmd.StdinPipe()
			if e != nil {
				f.Close()
				http.Error(w, e.Error(), 500)
				return
			}
			if e = cmd.Start(); e != nil {
				stdin.Close()
				f.Close()
				http.Error(w, e.Error(), 500)
				return
			}
			rt := &Runtime{cmd: cmd, output: f, stdin: stdin}
			a.running[s.ID] = rt
			go func(serverID string) {
				err := cmd.Wait()
				f.Close()
				a.mu.Lock()
				delete(a.running, serverID)
				if a.lastExit == nil {
					a.lastExit = make(map[string]string)
				}
				if err != nil {
					a.lastExit[serverID] = err.Error()
				} else {
					a.lastExit[serverID] = "Exited normally"
				}
				a.mu.Unlock()
			}(s.ID)
			delete(a.lastExit, s.ID)
			reply(w, map[string]bool{"ok": true})
			return
		case "stop", "force-stop":
			if r.Method != "POST" {
				http.Error(w, "Method not allowed", 405)
				return
			}
			if rt := a.running[s.ID]; rt != nil {
				if parts[1] == "stop" {
					command := ""
					switch s.Game {
					case "minecraft":
						command = "stop"
					case "cs2":
						command = "quit"
					}
					if command == "" {
						http.Error(w, "No graceful stop command for this game; use force stop", 400)
						return
					}
					if !rt.stopping {
						if _, e := io.WriteString(rt.stdin, command+"\n"); e != nil {
							http.Error(w, e.Error(), 409)
							return
						}
						rt.stopping = true
					}
				} else if e := rt.cmd.Process.Kill(); e != nil {
					http.Error(w, e.Error(), 500)
					return
				}
			}
			reply(w, map[string]bool{"ok": true})
			return
		}
	}
	http.NotFound(w, r)
}

func main() {
	root, err := filepath.Abs("data")
	if err != nil {
		log.Fatal(err)
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		log.Fatal(err)
	}
	a := &App{root: root, running: map[string]*Runtime{}, token: id(), jobs: map[string]*InstallJob{}, lastExit: map[string]string{}}
	if b, e := os.ReadFile(filepath.Join(root, "servers.json")); e == nil {
		if e = json.Unmarshal(b, &a.servers); e != nil {
			log.Fatal(e)
		}
	} else if !os.IsNotExist(e) {
		log.Fatal(e)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/", a.api)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		b, e := os.ReadFile("web/index.html")
		if e != nil {
			http.Error(w, e.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		fmt.Fprint(w, strings.ReplaceAll(string(b), "TOKEN_PLACEHOLDER", a.token))
	})
	l, e := net.Listen("tcp4", "127.0.0.1:8788")
	if e != nil {
		log.Fatal(e)
	}
	log.Println("Hostforge: http://127.0.0.1:8788")
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "127.0.0.1:8788" {
			http.Error(w, "Invalid host", 403)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
		mux.ServeHTTP(w, r)
	})}
	log.Fatal(server.Serve(l))
}

func checkPort(game string, port int) error {
	if port == 0 {
		return nil
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("invalid port: %d", port)
	}
	addresses := []string{"127.0.0.1", "0.0.0.0"}
	for _, host := range addresses {
		address := net.JoinHostPort(host, fmt.Sprint(port))
		tcp, err := net.Listen("tcp4", address)
		if err != nil {
			return fmt.Errorf("TCP port %d unavailable: %w", port, err)
		}
		tcp.Close()
		if game == "cs2" || game == "custom" {
			udp, err := net.ListenPacket("udp4", address)
			if err != nil {
				return fmt.Errorf("UDP port %d unavailable: %w", port, err)
			}
			udp.Close()
		}
	}
	return nil
}
