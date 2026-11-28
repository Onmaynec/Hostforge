package main

import (
	"context"
 "errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestPersistentMonitorBoundAndCorruption(t *testing.T) {
	a:=App{root:t.TempDir()}
	ident:=id()
	start:=time.Now().UTC().Add(-time.Duration(monitorLimit+10)*time.Minute)
	players:=3
	a.loadHistory(ident)
 for i:=0;i<monitorLimit-1;i++ { a.monitorHistory[ident]=append(a.monitorHistory[ident],MonitorSample{At:start.Add(time.Duration(i)*time.Minute),State:"responding",Players:&players}) }
 for i:=monitorLimit-1;i<monitorLimit+5;i++ {
		a.recordSample(ident,MonitorSample{At:start.Add(time.Duration(i)*time.Minute),State:"responding",Players:&players})
	}
	b:=App{root:a.root}
	b.loadHistory(ident)
	h:=b.monitorHistory[ident]
	if len(h)!=monitorLimit || !h[0].At.Equal(start.Add(5*time.Minute)) || *h[len(h)-1].Players!=3 { t.Fatal(len(h)) }
	last:=h[len(h)-1].At
	b.recordSample(ident,MonitorSample{At:last.Add(time.Second),State:"no-response"})
	if !b.monitorHistory[ident][monitorLimit-1].At.Equal(last) { t.Fatal("частота записи не ограничена") }
	path:=a.monitorPath(ident)
	if err:=os.WriteFile(path,[]byte("broken"),0600);err!=nil { t.Fatal(err) }
	c:=App{root:a.root}
	c.recordSample(ident,MonitorSample{At:time.Now(),State:"no-response"})
	if !c.monitorBlocked[ident] || c.monitorErrors[ident]=="" { t.Fatal("повреждение не обнаружено") }
	if data,err:=os.ReadFile(path);err!=nil || string(data)!="broken" { t.Fatal(string(data),err) }
}

func TestAutomaticRetentionOnlyTagged(t *testing.T) {
	a,s:=managedFixture(t)
	dir:=filepath.Join(a.root,"backups",s.ID)
	if err:=os.MkdirAll(dir,0700);err!=nil { t.Fatal(err) }
	ids:=[]string{id(),id(),id(),id(),id()}
	for i,ident:=range ids {
		path:=filepath.Join(dir,ident+".zip")
		if err:=os.WriteFile(path,[]byte("archive"),0600);err!=nil { t.Fatal(err) }
		stamp:=time.Now().Add(time.Duration(i-5)*time.Hour)
		if err:=os.Chtimes(path,stamp,stamp);err!=nil { t.Fatal(err) }
		if i<3 { if err:=a.markAutomatic(s,ident);err!=nil { t.Fatal(err) } }
	}
	if n,err:=a.pruneAutomatic(s,ids[2]);err!=nil || n!=0 { t.Fatal(n,err) }
	s.BackupKeep=2
	n,err:=a.pruneAutomatic(s,ids[2])
	if err!=nil || n!=1 { t.Fatal(n,err) }
	if _,err:=os.Stat(filepath.Join(dir,ids[0]+".zip"));!os.IsNotExist(err) { t.Fatal("старая автоматическая копия сохранена") }
	for _,ident:=range ids[1:] { if _,err:=os.Stat(filepath.Join(dir,ident+".zip"));err!=nil { t.Fatal(ident,err) } }
	s.BackupKeep=1
	n,err=a.pruneAutomatic(s,ids[2])
	if err!=nil || n!=1 { t.Fatal(n,err) }
	files,err:=a.backupList(s)
	if err!=nil || len(files)!=3 { t.Fatal(files,err) }
	if n,err:=a.pruneAutomatic(s,ids[4]);err==nil || n!=0 { t.Fatal("ротация без метки",n,err) }
}

func TestCS2CopyAndSourceConflict(t *testing.T) {
	a:=App{root:t.TempDir()}
	ident:=id()
	dir:=filepath.Join(a.root,"installations",ident,"server")
	bin:=cs2Binary(dir)
	if err:=os.MkdirAll(filepath.Dir(bin),0700);err!=nil { t.Fatal(err) }
	if err:=os.WriteFile(bin,[]byte("old executable"),0700);err!=nil { t.Fatal(err) }
	cfg:=filepath.Join(dir,"server.cfg")
	if err:=os.WriteFile(cfg,[]byte("config"),0600);err!=nil { t.Fatal(err) }
	s:=Server{ID:ident,Game:"cs2",Name:"cs2",Version:"730",Executable:bin,Directory:filepath.Dir(bin),BackupDirectory:dir}
	a.servers=[]Server{s}
	j:=&InstallJob{ID:id(),Kind:"cs2-stage",SourceServerID:ident,SourceDirectory:dir,State:"running"}
	j.Directory=filepath.Join(a.root,"installations",j.ID)
	a.jobs=map[string]*InstallJob{j.ID:j}
	if !a.busy(s) || !a.launchConflict(s) || !a.storageConflict(s) { t.Fatal("исходная установка не заблокирована") }
	if err:=a.copyCS2(context.Background(),j);err!=nil { t.Fatal(err) }
	copied:=filepath.Join(j.Directory,"server","server.cfg")
	if err:=os.WriteFile(copied,[]byte("changed copy"),0600);err!=nil { t.Fatal(err) }
	if data,err:=os.ReadFile(cfg);err!=nil || string(data)!="config" { t.Fatal(string(data),err) }
	files,err:=a.backupList(s)
	if err!=nil || len(files)!=1 || files[0].Automatic { t.Fatal(files,err) }
}

func TestCS2ResumeNeedsConfirmation(t *testing.T) {
	if runtime.GOOS=="darwin" { t.Skip("SteamCMD для CS2 не поддерживается") }
	a:=App{root:t.TempDir(),token:"secret"}
	j:=&InstallJob{ID:id(),Name:"cs2",Game:"cs2",Kind:"install",State:"interrupted",Resumable:true,persist:true,request:InstallRequest{Name:"cs2",Game:"cs2",Version:"730",Port:27015,Consent:true}}
	j.Directory=filepath.Join(a.root,"installations",j.ID)
	a.jobs=map[string]*InstallJob{j.ID:j}
	w:=request(&a,http.MethodPost,"/api/install/"+j.ID+"/resume","")
	if w.Code!=400 || j.State!="interrupted" { t.Fatal(w.Code,w.Body.String()) }
	if err:=a.saveJob(j);err!=nil { t.Fatal(err) }
	b:=App{root:a.root}
	if err:=b.loadJobs();err!=nil || !b.jobs[j.ID].Resumable { t.Fatal(err) }
}

func TestSteamWaitWorker(t *testing.T) {
	if os.Getenv("HOSTFORGE_TEST_STEAM_WORKER")=="1" { time.Sleep(30*time.Second) }
}

func TestSteamProcessCancellation(t *testing.T) {
	exe,err:=os.Executable()
	if err!=nil { t.Fatal(err) }
	cmd:=exec.Command(exe,"-test.run=^TestSteamWaitWorker$")
	cmd.Env=append(os.Environ(),"HOSTFORGE_TEST_STEAM_WORKER=1")
	ctx,cancel:=context.WithTimeout(context.Background(),300*time.Millisecond)
	defer cancel()
	start:=time.Now()
	if err:=runSteamProcess(ctx,cmd,os.Stderr);err==nil || time.Since(start)>10*time.Second { t.Fatal(err,time.Since(start)) }
}

func TestCS2StageRegistersOnlyAfterSuccess(t *testing.T) {
 for _,fail:=range []bool{false,true} {
  a:=App{root:t.TempDir()}
  ident:=id()
  dir:=filepath.Join(a.root,"installations",ident,"server")
  if err:=os.MkdirAll(dir,0700);err!=nil { t.Fatal(err) }
  path:=filepath.Join(dir,"server.cfg")
  if err:=os.WriteFile(path,[]byte("original"),0600);err!=nil { t.Fatal(err) }
  original:=Server{ID:ident,Name:"original",Game:"cs2",Executable:cs2Binary(dir),Directory:filepath.Dir(cs2Binary(dir)),BackupDirectory:dir,Version:"730",Port:27015}
  a.servers=[]Server{original}
  ctx,cancel:=context.WithCancel(context.Background())
  j:=&InstallJob{ID:id(),Kind:"cs2-stage",Game:"cs2",State:"running",SourceServerID:ident,SourceDirectory:dir,cancel:cancel}
  j.Directory=filepath.Join(a.root,"installations",j.ID)
  req:=InstallRequest{Name:"copy",Game:"cs2",Port:27016,Consent:true}
  a.runCS2StageWith(ctx,j,req,func(_ context.Context,j *InstallJob,_ InstallRequest,s *Server)error{
   copyDir:=filepath.Join(j.Directory,"server")
   if err:=os.WriteFile(filepath.Join(copyDir,"server.cfg"),[]byte("updated"),0600);err!=nil { return err }
   if fail { return errors.New("test failure") }
   s.Executable,s.Directory,s.BackupDirectory,s.Version=cs2Binary(copyDir),filepath.Dir(cs2Binary(copyDir)),copyDir,"730"
   return nil
  })
  if fail && (j.State!="failed" || len(a.servers)!=1) { t.Fatal(j.State,len(a.servers)) }
  if !fail && (j.State!="complete" || len(a.servers)!=2 || a.servers[1].ID!=j.ID || a.servers[1].Port!=27016) { t.Fatal(j.State,len(a.servers)) }
  if a.servers[0].ID!=ident || a.servers[0].Port!=27015 { t.Fatal("изменена исходная запись") }
  if data,err:=os.ReadFile(path);err!=nil || string(data)!="original" { t.Fatal(string(data),err) }
 }
}
