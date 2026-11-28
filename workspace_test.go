package main

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func configFixture(t *testing.T, game string) (*App, Server, string) {
	t.Helper()
	s := testRecord(t,t.TempDir())
	s.Game,s.Port=game,25565
	a:=&App{root:t.TempDir(),token:"secret",servers:[]Server{s}}
	return a,s,"/api/servers/"+s.ID+"/config"
}

func fetchConfig(t *testing.T, a *App, path string) ConfigDocument {
	t.Helper()
	w:=request(a,"GET",path,"")
	var result ConfigDocument
	if w.Code!=200 || json.Unmarshal(w.Body.Bytes(),&result)!=nil { t.Fatal(w.Code,w.Body.String()) }
	return result
}

func configPayload(d ConfigDocument, content string, confirm bool) string {
	b,_:=json.Marshal(map[string]any{"content":content,"revision":d.Revision,"location":d.Location,"confirm_warnings":confirm})
	return string(b)
}

func TestConfigWorkspace(t *testing.T) {
	a,s,path:=configFixture(t,"minecraft")
	filename:=filepath.Join(s.Directory,"server.properties")
	d:=fetchConfig(t,a,path)
	if d.Exists || d.Revision!="missing" || !d.Editable { t.Fatalf("%+v",d) }
	value:="server-port=25565\nmax-players=12\nmotd=Тест\n"
	w:=request(a,"PUT",path,configPayload(d,value,false))
	if w.Code!=200 { t.Fatal(w.Code,w.Body.String()) }
	d=fetchConfig(t,a,path)
	if d.Content!=value || !d.Exists || d.Revision=="missing" { t.Fatalf("%+v",d) }
	if w:=request(a,"PUT",path,configPayload(d,"server-port=70000\n",false));w.Code!=422 { t.Fatal(w.Code,w.Body.String()) }
	if w:=request(a,"PUT",path,configPayload(d,"server-port=25566\n",true));w.Code!=200 { t.Fatal(w.Code,w.Body.String()) }
	if w:=request(a,"PUT",path,configPayload(d,"overwritten",false));w.Code!=409 { t.Fatal(w.Code,w.Body.String()) }
	d=fetchConfig(t,a,path)
	if err:=os.WriteFile(filename,[]byte("external"),0600);err!=nil { t.Fatal(err) }
	if w:=request(a,"PUT",path,configPayload(d,"changed",false));w.Code!=409 { t.Fatal(w.Code,w.Body.String()) }
	if b,err:=os.ReadFile(filename);err!=nil || string(b)!="external" { t.Fatal(string(b),err) }
	d=fetchConfig(t,a,path)
	a.running=map[string]*Runtime{s.ID:{}}
	if w:=request(a,"PUT",path,configPayload(d,value,false));w.Code!=409 { t.Fatal(w.Code,w.Body.String()) }
	if fetchConfig(t,a,path).Editable { t.Fatal("работающий сервер доступен для редактирования") }
	delete(a.running,s.ID)
	if w:=request(a,"PUT",path,configPayload(d,strings.Repeat("a",configLimit+1),false));w.Code!=400 { t.Fatal(w.Code,w.Body.String()) }
	other:=testRecord(t,s.Directory)
	a.servers=append(a.servers,other)
	a.running[other.ID]=&Runtime{}
	if w:=request(a,"PUT",path,configPayload(d,value,false));w.Code!=409 { t.Fatal(w.Code,w.Body.String()) }
}

func TestConfigCS2(t *testing.T) {
	a,s,path:=configFixture(t,"cs2")
	dir:=filepath.Join(s.Directory,"game","csgo","cfg")
	if err:=os.MkdirAll(dir,0700);err!=nil { t.Fatal(err) }
	d:=fetchConfig(t,a,path)
	if d.Exists || d.Path!="game/csgo/cfg/server.cfg" { t.Fatalf("%+v",d) }
	value:="hostname \"Сервер\"\n"
	if w:=request(a,"PUT",path,configPayload(d,value,false));w.Code!=200 { t.Fatal(w.Code,w.Body.String()) }
	if b,err:=os.ReadFile(filepath.Join(dir,"server.cfg"));err!=nil || string(b)!=value { t.Fatal(string(b),err) }
	if w:=request(a,"GET",path+"?path=../../other","");w.Code!=200 || !strings.Contains(w.Body.String(),"server.cfg") { t.Fatal(w.Code,w.Body.String()) }
}

func TestConfigSymlink(t *testing.T) {
	a,s,path:=configFixture(t,"minecraft")
	target:=filepath.Join(t.TempDir(),"outside")
	if err:=os.WriteFile(target,[]byte("secret"),0600);err!=nil { t.Fatal(err) }
	if err:=os.Symlink(target,filepath.Join(s.Directory,"server.properties"));err!=nil { t.Skip(err) }
	if w:=request(a,"GET",path,"");w.Code!=400 || strings.Contains(w.Body.String(),"secret") { t.Fatal(w.Code,w.Body.String()) }
}

func TestSchedulePersistenceAndDeferral(t *testing.T) {
	s:=testRecord(t,t.TempDir())
	s.BackupInterval=1
	now:=time.Now()
	setBackupSchedule(&s,Server{},now.Add(-2*time.Hour))
	a:=App{root:t.TempDir(),token:"secret",servers:[]Server{s},running:map[string]*Runtime{s.ID:{}}}
	if err:=a.save();err!=nil { t.Fatal(err) }
	loaded:=App{root:a.root}
	if err:=loaded.loadRegistry();err!=nil { t.Fatal(err) }
	if loaded.servers[0].BackupInterval!=1 || loaded.servers[0].BackupScheduleFrom!=s.BackupScheduleFrom { t.Fatal(loaded.servers) }
	a.scheduleBackups(now)
	if a.backups[s.ID]!=nil { t.Fatal("копирование работающего сервера") }
	delete(a.running,s.ID)
	a.scheduleBackups(now)
	deadline:=time.Now().Add(8*time.Second)
	for time.Now().Before(deadline) {
		a.mu.Lock()
		j:=*a.backups[s.ID]
		a.mu.Unlock()
		if !j.Automatic || j.State=="failed" { t.Fatal(j) }
		if j.State=="complete" {
			a.scheduleBackups(time.Now())
			a.mu.Lock()
			files,err:=a.backupList(s)
			a.mu.Unlock()
			if err!=nil || len(files)!=1 || !nextBackup(s,files).After(now) { t.Fatal(files,err) }
			return
		}
		time.Sleep(20*time.Millisecond)
	}
	t.Fatal("копирование не завершено")
}

func TestScheduleInvalidSourceBackoff(t *testing.T) {
	s:=testRecord(t,t.TempDir())
	s.BackupDirectory=filepath.Join(s.Directory,"missing")
	s.BackupInterval=1
	now:=time.Now()
	setBackupSchedule(&s,Server{},now.Add(-2*time.Hour))
	a:=App{root:t.TempDir(),servers:[]Server{s}}
	a.scheduleBackups(now)
	j:=a.backups[s.ID]
	if j==nil || j.State!="failed" || !a.backupRetry[s.ID].After(now) { t.Fatal(j) }
	a.scheduleBackups(now.Add(time.Minute))
	if a.backups[s.ID]!=j { t.Fatal("повторная попытка раньше срока") }
}

func TestMonitor(t *testing.T) {
	s:=testRecord(t,t.TempDir())
	a:=App{root:t.TempDir(),token:"secret",servers:[]Server{s}}
	w:=request(&a,"GET","/api/servers/"+s.ID+"/monitor","")
	var m Monitor
	if w.Code!=200 || json.Unmarshal(w.Body.Bytes(),&m)!=nil || m.Running || m.Memory!=nil || m.DiskFree==nil || m.PortStatus!="not-checked" { t.Fatal(w.Code,w.Body.String()) }
	if rss,err:=processMemory(os.Getpid());err!=nil || rss==0 { t.Fatal(rss,err) }
	l,err:=net.Listen("tcp4","127.0.0.1:0")
	if err!=nil { t.Fatal(err) }
	defer l.Close()
	port:=l.Addr().(*net.TCPAddr).Port
	if localPortStatus(port)!="reachable" { t.Fatal("локальный порт",strconv.Itoa(port)) }
	l.Close()
	if localPortStatus(port)!="unreachable" { t.Fatal("закрытый порт",strconv.Itoa(port)) }
}

func TestScheduleDefersForInstallation(t *testing.T) {
	s:=testRecord(t,t.TempDir())
	s.BackupInterval=1
	now:=time.Now()
	setBackupSchedule(&s,Server{},now.Add(-2*time.Hour))
	installation:=filepath.Join(s.Directory,"installation")
	a:=App{root:t.TempDir(),servers:[]Server{s},jobs:map[string]*InstallJob{"job":{Directory:installation,State:"running"}}}
	a.scheduleBackups(now)
	if a.backups[s.ID]!=nil { t.Fatal("копирование каталога активной установки") }
	if !a.launchConflict(s) { t.Fatal("запуск во время установки") }
}
