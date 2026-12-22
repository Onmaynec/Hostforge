package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Server struct {
    Public *PublicSettings `json:"public_access,omitempty"`
	ID                 string   `json:"id"`
	Name               string   `json:"name"`
	Game               string   `json:"game"`
	Executable         string   `json:"executable"`
	Args               []string `json:"args"`
	Directory          string   `json:"directory"`
	Port               int      `json:"port,omitempty"`
	Version            string   `json:"version,omitempty"`
	MinecraftProfile string `json:"minecraft_profile,omitempty"`
	PreviousJar string `json:"previous_jar,omitempty"`
	PreviousVersion string `json:"previous_version,omitempty"`
	RestartPolicy      string   `json:"restart_policy,omitempty"`
	RestartLimit       int      `json:"restart_limit,omitempty"`
	RestartDelay       int      `json:"restart_delay,omitempty"`
	StopTimeout        int      `json:"stop_timeout,omitempty"`
	BackupDirectory    string   `json:"backup_directory,omitempty"`
	BackupKeep int `json:"backup_keep,omitempty"`
	BackupInterval int `json:"backup_interval,omitempty"`
	BackupScheduleFrom string `json:"backup_schedule_from,omitempty"`
}

type App struct {
    publicGateways map[string]*publicGateway
	mu       sync.Mutex
	servers  []Server
	running  map[string]*Runtime
	root     string
	token    string
	jobs     map[string]*InstallJob
	lastExit map[string]string
	restarts map[string]*RestartTask
	backups  map[string]*BackupJob
	backupRetry map[string]time.Time
	monitorHistory map[string][]MonitorSample
	monitorErrors map[string]string
	monitorBlocked map[string]bool
	shuttingDown bool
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
	if len(b) > 16<<20 {
		return fmt.Errorf("Размер реестра превышает 16 МиБ")
	}
	f, e := os.CreateTemp(a.root, ".registry-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	if closeErr := f.Close(); e == nil {
		e = closeErr
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), p)
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func (a *App) api(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if a.token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Hostforge-Token")), []byte(a.token)) != 1 {
		http.Error(w, "Доступ запрещён", 403)
		return
	}
	if r.Method != "GET" && r.Header.Get("Origin") != "http://127.0.0.1:8788" {
		http.Error(w, "Недопустимый источник запроса", http.StatusForbidden)
		return
	}
	a.mu.Lock()
	closing := a.shuttingDown
	a.mu.Unlock()
	if closing && r.Method != "GET" && !strings.HasSuffix(r.URL.Path, "/stop") && !strings.HasSuffix(r.URL.Path, "/force-stop") && !strings.HasSuffix(r.URL.Path, "/cancel") {
		http.Error(w, "Hostforge завершает работу", 409)
		return
	}
	if strings.HasPrefix(r.URL.Path,"/api/servers/") && strings.HasSuffix(r.URL.Path,"/package-remove") { a.packageRemovalAPI(w,r);return }
	if strings.HasPrefix(r.URL.Path,"/api/servers/") && strings.HasSuffix(r.URL.Path,"/package-version") { a.packageVersionAPI(w,r);return }
	if strings.HasPrefix(r.URL.Path,"/api/servers/") && strings.HasSuffix(r.URL.Path,"/dependency-plan") { a.dependencyAPI(w,r);return }
	if strings.HasPrefix(r.URL.Path,"/api/servers/") && strings.HasSuffix(r.URL.Path,"/market-extension") { a.extensionAPI(w,r);return }
	if r.URL.Path == "/api/marketplace/search" { a.marketplaceAPI(w,r);return }
	if r.URL.Path == "/api/install" || strings.HasPrefix(r.URL.Path, "/api/install/") || r.URL.Path == "/api/minecraft/versions" {
		a.installAPI(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/servers/") && strings.HasSuffix(r.URL.Path, "/public-check") {
        a.publicCheckAPI(w,r)
        return
    }
    if strings.HasPrefix(r.URL.Path, "/api/servers/") && strings.HasSuffix(r.URL.Path, "/monitor") {
		a.monitorAPI(w, r)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()

	if r.URL.Path == "/api/servers" {
		a.registryAPI(w, r)
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/api/servers/") {
		http.Error(w, "Ресурс не найден", http.StatusNotFound)
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/servers/"), "/")
	for i, s := range a.servers {
		if s.ID != parts[0] {
			continue
		}
		if len(parts) == 1 {
			a.recordAPI(w, r, i)
			return
		}
		if len(parts) != 2 {
			break
		}
		switch parts[1] {
		case "logs":
			if r.Method != "GET" {
				http.Error(w, "Метод запроса не поддерживается", 405)
				return
			}
			a.logAPI(w, r, s)
		case "start", "stop", "force-stop":
			if r.Method != "POST" {
				http.Error(w, "Метод запроса не поддерживается", 405)
				return
			}
			a.processAPI(w, s, parts[1])
		case "public":
            a.publicAPI(w,r,i)
        case "stage-cs2":
			a.stageCS2API(w,r,s)
		case "update", "rollback":
			a.updateAPI(w,r,i,parts[1])
		case "config":
			a.configAPI(w, r, s)
		case "package-recovery":
			a.packageRecoveryAPI(w,r,s)
		case "extension-lock":
			a.extensionLockAPI(w,r,s)
		case "addons":
			a.addonsAPI(w,r,s)
		case "recovery":
			a.recoveryAPI(w,r,s)
		case "diagnostics":
			a.diagnosticsAPI(w,r,s)
		case "backups", "restore", "verify-backup":
			a.backupAPI(w, r, s, parts[1])
		default:
			http.Error(w, "Ресурс не найден", http.StatusNotFound)
		}
		return
	}
	http.Error(w, "Ресурс не найден", http.StatusNotFound)
}

func main() {
	root, err := filepath.Abs("data")
	if err != nil {
		log.Fatalf("Ошибка Hostforge: %v", err)
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		log.Fatalf("Ошибка Hostforge: %v", err)
	}
	a := &App{root: root, running: map[string]*Runtime{}, token: id(), jobs: map[string]*InstallJob{}, lastExit: map[string]string{}}
	if err := a.loadRegistry(); err != nil {
		log.Fatalf("Не удалось загрузить реестр; исходный файл сохранён: %v", err)
	}

	if err:=a.loadJobs();err!=nil { log.Fatalf("Не удалось загрузить историю установок; исходные файлы сохранены: %v",err) }

	mux := http.NewServeMux()
	mux.HandleFunc("/api/", a.api)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.Error(w, "Ресурс не найден", http.StatusNotFound)
			return
		}
		b, e := os.ReadFile("web/index.html")
		if e != nil {
			http.Error(w, "Ошибка: "+e.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		fmt.Fprint(w, strings.ReplaceAll(string(b), "TOKEN_PLACEHOLDER", a.token))
	})
	l, e := net.Listen("tcp4", "127.0.0.1:8788")
	if e != nil {
		log.Fatalf("Не удалось запустить Hostforge: %v", e)
	}
	a.reservePublicGateways()
    defer a.closePublicGateways()
    log.Println("Панель Hostforge: http://127.0.0.1:8788")
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "127.0.0.1:8788" {
			http.Error(w, "Недопустимый адрес узла", 403)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
		mux.ServeHTTP(w, r)
	})}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-signals
		signal.Stop(signals)
		a.beginShutdown()
		for {
			a.mu.Lock()
			busy := len(a.running) > 0
			for _, job := range a.jobs {
				busy = busy || job.State == "running" || job.State == "cancelling"
			}
			for _, job := range a.backups {
				busy = busy || job.State == "running"
			}
			a.mu.Unlock()
			if !busy {
				break
			}
			time.Sleep(250*time.Millisecond)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		server.Shutdown(ctx)
	}()
	go a.backupScheduler()
	go a.monitorScheduler()
	if err := server.Serve(l); err != nil && err != http.ErrServerClosed {
		log.Fatalf("Ошибка Hostforge: %v", err)
	}
}

func checkPort(game string, port int) error {
	if port == 0 {
		return nil
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("Недопустимый порт: %d", port)
	}
	addresses := []string{"127.0.0.1", "0.0.0.0"}
	for _, host := range addresses {
		address := net.JoinHostPort(host, fmt.Sprint(port))
		tcp, err := net.Listen("tcp4", address)
		if err != nil {
			return fmt.Errorf("TCP-порт %d недоступен: %w", port, err)
		}
		tcp.Close()
		if game == "cs2" || game == "custom" {
			udp, err := net.ListenPacket("udp4", address)
			if err != nil {
				return fmt.Errorf("UDP-порт %d недоступен: %w", port, err)
			}
			udp.Close()
		}
	}
	return nil
}
