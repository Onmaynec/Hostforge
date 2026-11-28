package main

import (
	"archive/zip"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestVerifiedDownload(t *testing.T) {
	payload := "example jar"
	sum := sha1.Sum([]byte(payload))
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload)), ContentLength: int64(len(payload))}, nil
	})}
	item := artifact{URL: "https://piston-data.mojang.com/test", SHA1: hex.EncodeToString(sum[:]), Size: int64(len(payload))}
	dest := filepath.Join(t.TempDir(), "server.jar")
	var actual int64
	if err := download(context.Background(), client, item, dest, 1024, func(n, total int64) {
		actual = n
		if total != item.Size { t.Errorf("total = %d", total) }
	}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(dest)
	if err != nil || string(b) != payload || actual != item.Size {
		t.Fatalf("download = %q, %v, %d", b, err, actual)
	}
	item.SHA1 = strings.Repeat("0", 40)
	bad := filepath.Join(t.TempDir(), "bad.jar")
	if err := download(context.Background(), client, item, bad, 1024, func(int64, int64) {}); err == nil {
		t.Fatal("accepted wrong checksum")
	}
	for _, path := range []string{bad, bad+".part"} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("unexpected file: %s", path)
		}
	}
}

func TestDownloadLimitsAndHosts(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("123456")), ContentLength: 6}, nil
	})}
	for _, item := range []artifact{
		{URL: "http://piston-data.mojang.com/test"},
		{URL: "https://piston-data.mojang.com.example.com/test"},
		{URL: "https://piston-data.mojang.com/test", Size: 7},
		{URL: "https://piston-data.mojang.com/test"},
	} {
		if err := download(context.Background(), client, item, filepath.Join(t.TempDir(), "test"), 5, func(int64, int64) {}); err == nil {
			t.Fatalf("unexpected success: %+v", item)
		}
	}
}

func TestInstallConsent(t *testing.T) {
	a := App{root: t.TempDir(), token: "secret"}
	r := httptest.NewRequest("POST", "/api/install", strings.NewReader(`{"name":"world","game":"minecraft","version":"latest","memory":2048,"port":25565}`))
	r.Header.Set("Origin", "http://127.0.0.1:8788")
	r.Header.Set("X-Hostforge-Token", "secret")
	w := httptest.NewRecorder()
	a.api(w, r)
	if w.Code != 400 || len(a.jobs) != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestCancelledInstallDoesNotRegister(t *testing.T) {
	a := App{root: t.TempDir()}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	j := &InstallJob{ID: id(), Directory: filepath.Join(a.root,"test"), cancel: cancel}
	a.runInstall(ctx, j, InstallRequest{Name:"server", Game:"minecraft"})
	if j.State != "cancelled" || len(a.servers) != 0 {
		t.Fatalf("state=%s, servers=%d", j.State, len(a.servers))
	}
}

func TestJavaMajor(t *testing.T) {
	for input, expected := range map[string]int{
		`java version "1.8.0_321"`: 8,
		`openjdk version "17.0.12"`: 17,
		`openjdk version "21.0.5" 2024-10-15`: 21,
		"unknown": 0,
	} {
		if got := javaMajor(input); got != expected { t.Errorf("%s: %d != %d", input, got, expected) }
	}
}

func TestSteamArchive(t *testing.T) {
	dir := t.TempDir()
	file, err := os.Create(filepath.Join(dir,"download.zip"))
	if err != nil { t.Fatal(err) }
	z := zip.NewWriter(file)
	for _, name := range []string{"../escape.exe","steamcmd.exe"} {
		w, err := z.Create(name)
		if err != nil { t.Fatal(err) }
		if _, err := io.WriteString(w, "binary"); err != nil { t.Fatal(err) }
	}
	if err := z.Close(); err != nil { t.Fatal(err) }
	if err := file.Close(); err != nil { t.Fatal(err) }
	path, err := extractSteamCMD(file.Name(), dir)
	if err != nil || path != filepath.Join(dir,"steamcmd.exe") { t.Fatal(path,err) }
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir),"escape.exe")); !os.IsNotExist(err) { t.Fatal("archive escaped directory") }
}

func TestOccupiedPort(t *testing.T) {
	l, err := net.Listen("tcp","127.0.0.1:0")
	if err != nil { t.Fatal(err) }
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	if err := checkPort("minecraft",port); err == nil {
		t.Fatal("occupied port was accepted")
	}
}

func TestOccupiedUDPPort(t *testing.T) {
	l, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := l.LocalAddr().(*net.UDPAddr).Port
	if err := checkPort("cs2", port); err == nil {
		t.Fatal("occupied UDP port was accepted")
	}
}

func TestWorkerProcess(t *testing.T) {
	if os.Args[len(os.Args)-1] != "hostforge-test-worker" {
		return
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(os.Stdin, buf); err != nil || string(buf) != "stop\n" {
		os.Exit(2)
	}
}

func TestGracefulStop(t *testing.T) {
	exe, err := os.Executable()
	if err != nil { t.Fatal(err) }
	root := t.TempDir()
	s := Server{ID:id(), Name:"test", Game:"minecraft", Executable:exe, Directory:root, Args:[]string{"-test.run=^TestWorkerProcess$", "--", "hostforge-test-worker"}}
	a := App{root:root, token:"secret", servers:[]Server{s}, running:map[string]*Runtime{}}
	for _, action := range []string{"start","stop"} {
		r := httptest.NewRequest("POST", "/api/servers/"+s.ID+"/"+action,nil)
		r.Header.Set("Origin","http://127.0.0.1:8788")
		r.Header.Set("X-Hostforge-Token","secret")
		w := httptest.NewRecorder()
		a.api(w,r)
		if w.Code != 200 { t.Fatal(w.Code,w.Body.String()) }
	}
	deadline := time.Now().Add(10*time.Second)
	for time.Now().Before(deadline) {
		a.mu.Lock()
		rt, exit := a.running[s.ID], a.lastExit[s.ID]
		a.mu.Unlock()
		if rt == nil {
			if exit != "Процесс завершился штатно" { t.Fatal(exit) }
			return
		}
		time.Sleep(20*time.Millisecond)
	}
	a.mu.Lock()
	if rt := a.running[s.ID]; rt != nil { rt.cmd.Process.Kill() }
	a.mu.Unlock()
	t.Fatal("process did not stop")
}
