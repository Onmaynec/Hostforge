package main

import (
	"archive/zip"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"fmt"
	"testing"
	"time"
)

func request(a *App, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method,path,strings.NewReader(body))
	r.Header.Set("X-Hostforge-Token",a.token)
	r.Header.Set("Origin","http://127.0.0.1:8788")
	w := httptest.NewRecorder()
	a.api(w,r)
	return w
}

func testRecord(t *testing.T, dir string) Server {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Server{ID:id(), Name:"worker", Game:"custom", Executable:exe, Directory:dir}
}

func TestRegistryEditDeleteAndMigration(t *testing.T) {
	root, games := t.TempDir(), t.TempDir()
	s := testRecord(t,games)
	gameFile := filepath.Join(games,"world.dat")
	if err := os.WriteFile(gameFile,[]byte("save"),0600); err != nil { t.Fatal(err) }
	a := App{root:root,token:"secret",servers:[]Server{s},running:map[string]*Runtime{}}
	if err := a.save(); err != nil { t.Fatal(err) }
	b := App{root:root,token:"secret"}
	if err := b.loadRegistry(); err != nil { t.Fatal(err) }
	loaded := b.servers[0]
	if loaded.RestartPolicy != "never" || loaded.BackupDirectory != games { t.Fatalf("defaults: %+v",loaded) }
	loaded.Name, loaded.RestartPolicy = "renamed","on-failure"
	payload,_ := json.Marshal(loaded)
	path := "/api/servers/"+s.ID
	if w := request(&b,"PUT",path,string(payload)); w.Code != 200 { t.Fatal(w.Code,w.Body.String()) }
	c := App{root:root}
	if err := c.loadRegistry(); err != nil { t.Fatal(err) }
	if c.servers[0].Name != "renamed" || c.servers[0].RestartPolicy != "on-failure" { t.Fatal(c.servers) }
	b.running = map[string]*Runtime{s.ID:{}}
	if w := request(&b,"DELETE",path,""); w.Code != 409 { t.Fatal(w.Code) }
	if w := request(&b,"PUT",path,string(payload)); w.Code != 409 { t.Fatal(w.Code) }
	delete(b.running,s.ID)
	if w := request(&b,"DELETE",path,""); w.Code != 200 { t.Fatal(w.Code,w.Body.String()) }
	if len(b.servers) != 0 { t.Fatal(b.servers) }
	if content,err := os.ReadFile(gameFile); err != nil || string(content) != "save" { t.Fatal("game files changed",err) }
}

func TestCorruptRegistryPreserved(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir,"servers.json")
	contents := []byte("{broken")
	if err := os.WriteFile(path,contents,0600); err != nil { t.Fatal(err) }
	a := App{root:dir}
	if err := a.loadRegistry(); err == nil { t.Fatal("corrupt registry loaded") }
	got,err := os.ReadFile(path)
	if err != nil || string(got) != string(contents) { t.Fatal("registry changed",err) }
}

func TestRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(),"game.log")
	if err := os.WriteFile(path,[]byte("old data!"),0600); err != nil { t.Fatal(err) }
	l,err := openRotatingLog(path,4,2)
	if err != nil { t.Fatal(err) }
	if n,err := l.Write([]byte("abcdefghijklmnopqr")); err != nil || n != 18 { t.Fatalf("write: %d, %v",n,err) }
	if err := l.Close(); err != nil { t.Fatal(err) }
	for i, want := range []string{"qr","mnop","ijkl"} {
		b,err := os.ReadFile(archivePath(path,i))
		if err != nil || string(b)!=want { t.Fatalf("archive %d: %q %v",i,b,err) }
	}
	if _,err := os.Stat(archivePath(path,3)); !os.IsNotExist(err) { t.Fatal("unexpected archive") }
}

func TestBackupRoundTrip(t *testing.T) {
	source, storage := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(source,"world"),0700); err != nil { t.Fatal(err) }
	if err := os.Mkdir(filepath.Join(source,"empty"),0700); err != nil { t.Fatal(err) }
	if err := os.WriteFile(filepath.Join(source,"world","level.dat"),[]byte("world save"),0600); err != nil { t.Fatal(err) }
	backup := filepath.Join(storage,"backup.zip")
	restored := filepath.Join(storage,"restored")
	progress := func(int64,int){}
	if err := createBackup(source,backup,progress); err != nil { t.Fatal(err) }
	if err := restoreBackup(backup,restored,progress); err != nil { t.Fatal(err) }
	if got,err := os.ReadFile(filepath.Join(restored,"world","level.dat")); err != nil || string(got)!="world save" { t.Fatal(string(got),err) }
	if st,err := os.Stat(filepath.Join(restored,"empty")); err != nil || !st.IsDir() { t.Fatal(err) }
	if err := restoreBackup(backup,restored,progress); err == nil { t.Fatal("overwrote existing directory") }
	if _,err := os.Stat(backup+".part"); !os.IsNotExist(err) { t.Fatal("temporary archive retained") }
	if err := createBackup(source,filepath.Join(source,"recursive.zip"),progress); err == nil { t.Fatal("recursive archive accepted") }
}

func TestUnsafeRestoreRejected(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir,"bad.zip")
	f,err := os.Create(archive)
	if err != nil { t.Fatal(err) }
	z := zip.NewWriter(f)
	w,err := z.Create("../escape")
	if err != nil { t.Fatal(err) }
	if _,err := io.WriteString(w,"bad"); err != nil { t.Fatal(err) }
	if err := z.Close(); err != nil { t.Fatal(err) }
	if err := f.Close(); err != nil { t.Fatal(err) }
	if err := restoreBackup(archive,filepath.Join(dir,"restored"),func(int64,int){}); err == nil { t.Fatal("unsafe archive accepted") }
	if _,err := os.Stat(filepath.Join(dir,"escape")); !os.IsNotExist(err) { t.Fatal("archive escaped") }
}

func TestBackupAPI(t *testing.T) {
	root, games := t.TempDir(),t.TempDir()
	s := testRecord(t,games)
	a := App{root:root,token:"secret",servers:[]Server{s},running:map[string]*Runtime{s.ID:{}}}
	path := "/api/servers/"+s.ID
	if w := request(&a,"POST",path+"/backups",""); w.Code != 409 { t.Fatal(w.Code) }
	delete(a.running,s.ID)
	if w := request(&a,"POST",path+"/backups",""); w.Code != 200 { t.Fatal(w.Code,w.Body.String()) }
	var completed bool
	deadline:= time.Now().Add(5*time.Second)
	for time.Now().Before(deadline) {
		a.mu.Lock()
		j := *a.backups[s.ID]
		a.mu.Unlock()
		if j.State == "failed" { t.Fatal(j.Error) }
		if j.State == "complete" { completed=true;break }
		time.Sleep(20*time.Millisecond)
	}
	if !completed { t.Fatal("backup did not complete") }
	if w := request(&a,"GET",path+"/backups",""); w.Code!=200 || !strings.Contains(w.Body.String(),".zip") { t.Fatal(w.Code,w.Body.String()) }
}

func TestFixtureExit(t *testing.T) {
	if os.Args[len(os.Args)-1] == "hostforge-fixture-exit" {
		os.Exit(7)
	}
}

func TestRestartLimit(t *testing.T) {
	root,games := t.TempDir(),t.TempDir()
	s := testRecord(t,games)
	s.Args = []string{"-test.run=^TestFixtureExit$","--","hostforge-fixture-exit"}
	s.RestartPolicy, s.RestartLimit, s.RestartDelay = "on-failure",2,1
	a := App{root:root,token:"secret",servers:[]Server{s}}
	if w := request(&a,"POST","/api/servers/"+s.ID+"/start",""); w.Code!=200 { t.Fatal(w.Code,w.Body.String()) }
	deadline := time.Now().Add(12*time.Second)
	var seen bool
	for time.Now().Before(deadline) {
		a.mu.Lock()
		task,rt,exit := a.restarts[s.ID],a.running[s.ID],a.lastExit[s.ID]
		if task!=nil && task.attempt==2 || rt!=nil && rt.attempt==2 { seen=true }
		done := task==nil && rt==nil && strings.Contains(exit,"достигнут лимит перезапусков")
		a.mu.Unlock()
		if done {
			if !seen { t.Fatal("second retry not seen") }
			return
		}
		time.Sleep(25*time.Millisecond)
	}
	t.Fatal("restart limit not reached")
}

func TestCancelPendingRestart(t *testing.T) {
	s := testRecord(t,t.TempDir())
	s.RestartDelay=1
	a := App{root:t.TempDir(),token:"secret",servers:[]Server{s}}
	a.mu.Lock()
	a.scheduleRestart(s,1)
	a.mu.Unlock()
	if w := request(&a,"POST","/api/servers/"+s.ID+"/stop",""); w.Code!=200 { t.Fatal(w.Code) }
	time.Sleep(1200*time.Millisecond)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.restarts[s.ID]!=nil || a.running[s.ID]!=nil { t.Fatal("cancelled retry started") }
}

func TestProcessTreeFixture(t *testing.T) {
	if len(os.Args) < 2 { return }
	switch os.Args[len(os.Args)-1] {
	case "hostforge-tree-parent":
		time.Sleep(200*time.Millisecond)
		exe,err := os.Executable()
		if err != nil { os.Exit(2) }
		child:=exec.Command(exe,"-test.run=^TestProcessTreeFixture$","--","hostforge-tree-child")
		if err := child.Start(); err != nil { os.Exit(2) }
		os.Stdout.WriteString("child started\n")
		child.Wait()
	case "hostforge-tree-child":
		time.Sleep(3*time.Second)
		os.WriteFile("child-survived",[]byte("alive"),0600)
	}
}

func TestForceStopsProcessTree(t *testing.T) {
	root,games:=t.TempDir(),t.TempDir()
	s:=testRecord(t,games)
	s.Args=[]string{"-test.run=^TestProcessTreeFixture$","--","hostforge-tree-parent"}
	a:=App{root:root,token:"secret",servers:[]Server{s}}
	path:="/api/servers/"+s.ID
	if w:=request(&a,"POST",path+"/start","");w.Code!=200 { t.Fatal(w.Code,w.Body.String()) }
	deadline:=time.Now().Add(5*time.Second)
	ready:=false
	for time.Now().Before(deadline) {
		if strings.Contains(request(&a,"GET",path+"/logs","").Body.String(),"child started") { ready=true;break }
		time.Sleep(20*time.Millisecond)
	}
	a.mu.Lock()
	rt:=a.running[s.ID]
	label:=""
	if rt!=nil { label=rt.supervision }
	a.mu.Unlock()
	if rt==nil { t.Fatal("parent exited before force stop") }
	if w:=request(&a,"POST",path+"/force-stop","");w.Code!=200 { t.Fatal(w.Code,w.Body.String()) }
	if !ready { t.Fatal("child did not start") }
	if strings.HasPrefix(label,"Только основной процесс") {
		t.Skipf("tree attachment unavailable: %s",label)
	}
	time.Sleep(3500*time.Millisecond)
	if _,err:=os.Stat(filepath.Join(games,"child-survived"));!os.IsNotExist(err) { t.Fatal("child survived force stop") }
}

func TestCanonicalDestination(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root,"source")
	if err := os.Mkdir(source,0700); err != nil { t.Fatal(err) }
	alias := filepath.Join(root,"alias")
	if err := os.Symlink(source,alias); err != nil { t.Skip(err) }
	if !containsPath(source,filepath.Join(alias,"not-created","archive.zip")) {
		t.Fatal("destination alias was not resolved")
	}
	if err := createBackup(source,filepath.Join(alias,"recursive.zip"),func(int64,int){}); err == nil {
		t.Fatal("recursive archive via alias accepted")
	}
}

func TestConcurrentRegistryWrites(t *testing.T) {
	root, games := t.TempDir(),t.TempDir()
	a := App{root:root,token:"secret"}
	s := testRecord(t,games)
	var wg sync.WaitGroup
	for i:=0;i<8;i++ {
		wg.Add(1)
		go func(n int){
			defer wg.Done()
			record:=s
			record.Name=fmt.Sprintf("server %d",n)
			data,_:=json.Marshal(record)
			if w:=request(&a,"POST","/api/servers",string(data));w.Code!=200 { t.Errorf("%d: %s",w.Code,w.Body.String()) }
		}(i)
	}
	wg.Wait()
	b:=App{root:root}
	if err:=b.loadRegistry();err!=nil { t.Fatal(err) }
	if len(b.servers)!=8 { t.Fatalf("got %d records",len(b.servers)) }
}
