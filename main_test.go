package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestUnauthorized(t *testing.T) {
	a := App{token: "secret"}
	w := httptest.NewRecorder()
	a.api(w, httptest.NewRequest("GET", "/api/servers", nil))
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
}

func TestRegistry(t *testing.T) {
	a := App{root: t.TempDir(), token: "secret", running: map[string]*Runtime{}}
	executable := filepath.Join(a.root, "game")
	if runtime.GOOS == "windows" {
		executable += ".exe"
	}
	if err := os.WriteFile(executable, []byte("test"), 0700); err != nil {
		t.Fatal(err)
	}
	s := Server{Name: "test", Game: "custom", Executable: executable, Directory: a.root}
	b, _ := json.Marshal(s)
	r := httptest.NewRequest("POST", "/api/servers", strings.NewReader(string(b)))
	r.Header.Set("X-Hostforge-Token", "secret")
	r.Header.Set("Origin", "http://127.0.0.1:8788")
	w := httptest.NewRecorder()
	a.api(w, r)
	if w.Code != 200 || len(a.servers) != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, e := os.Stat(filepath.Join(a.root, "servers.json")); e != nil {
		t.Fatal(e)
	}
}

func TestInvalid(t *testing.T) {
	a := App{token: "secret"}
	r := httptest.NewRequest("POST", "/api/servers", strings.NewReader(`{}`))
	r.Header.Set("X-Hostforge-Token", "secret")
	r.Header.Set("Origin", "http://127.0.0.1:8788")
	w := httptest.NewRecorder()
	a.api(w, r)
	if w.Code != 400 {
		t.Fatal(w.Code)
	}
}

func TestRejectCrossOriginMutation(t *testing.T) {
	a := App{root: t.TempDir(), token: "secret", running: map[string]*Runtime{}}
	r := httptest.NewRequest("POST", "/api/servers", strings.NewReader(`{}`))
	r.Header.Set("X-Hostforge-Token", "secret")
	r.Header.Set("Origin", "http://example.com")
	w := httptest.NewRecorder()
	a.api(w, r)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
}
