package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLiveMinecraftMetadata(t *testing.T) {
	if os.Getenv("HOSTFORGE_LIVE_METADATA")!="1" { t.Skip("Внешняя проверка метаданных отключена") }
	ctx,cancel:=context.WithTimeout(context.Background(),45*time.Second)
	defer cancel()
	v,d,err:=minecraftDetails(ctx,"1.21.1")
	if err!=nil { t.Fatal(err) }
	if v!="1.21.1" || d.JavaVersion.MajorVersion!=21 || !validSHA1(d.Downloads.Server.SHA1) { t.Fatal("Неожиданные метаданные",v,d) }
	t.Logf("Получены метаданные Minecraft %s, размер JAR %d, Java %d",v,d.Downloads.Server.Size,d.JavaVersion.MajorVersion)
}

func livePort(t *testing.T,game string) int {
	t.Helper()
	for i:=0;i<10;i++ {
		l,err:=net.Listen("tcp4","127.0.0.1:0")
		if err!=nil { t.Fatal(err) }
		p:=l.Addr().(*net.TCPAddr).Port
		l.Close()
		if checkPort(game,p)==nil { return p }
	}
	t.Fatal("Свободный порт не найден")
	return 0
}

func liveInstall(t *testing.T,req InstallRequest,timeout time.Duration) (*App,Server) {
	t.Helper()
	if err:=validateInstall(&req);err!=nil { t.Fatal(err) }
	a:=&App{root:t.TempDir(),token:"live-test"}
	ctx,cancel:=context.WithTimeout(context.Background(),timeout)
	defer cancel()
	j:=&InstallJob{ID:id(),Name:req.Name,Game:req.Game,Kind:"install",State:"running",cancel:cancel}
	j.Directory=filepath.Join(a.root,"installations",j.ID)
	a.runInstall(ctx,j,req)
	if j.State!="complete" || len(a.servers)!=1 { t.Fatal(j.State,j.Stage,j.Error,j.Log) }
	return a,a.servers[0]
}

func liveStart(t *testing.T,a *App,s Server) {
	t.Helper()
	path:="/api/servers/"+s.ID
	if w:=request(a,"POST",path+"/start","");w.Code!=200 { t.Fatal(w.Code,w.Body.String()) }
	t.Cleanup(func(){
		request(a,"POST",path+"/force-stop","")
		deadline:=time.Now().Add(15*time.Second)
		for time.Now().Before(deadline) {
			a.mu.Lock();running:=a.running[s.ID]!=nil;a.mu.Unlock()
			if !running { return }
			time.Sleep(100*time.Millisecond)
		}
		t.Error("Процесс не завершился после очистки")
	})
}

func liveReady(t *testing.T,a *App,s Server,timeout time.Duration) {
	t.Helper()
	deadline:=time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		a.mu.Lock();rt:=a.running[s.ID];exit:=a.lastExit[s.ID];a.mu.Unlock()
		if rt==nil { t.Fatal("Игровой процесс завершился",exit) }
		m:=a.collectMonitor(s,rt)
		if m.GameStatus.State=="responding" { t.Logf("Получен игровой ответ: %+v",m.GameStatus);return }
		time.Sleep(time.Second)
	}
	t.Fatal("Игра не ответила до истечения срока; проверьте журнал сервера")
}

func liveStop(t *testing.T,a *App,s Server) {
	t.Helper()
	if w:=request(a,"POST","/api/servers/"+s.ID+"/stop","");w.Code!=200 { t.Fatal(w.Code,w.Body.String()) }
	deadline:=time.Now().Add(time.Minute)
	for time.Now().Before(deadline) {
		a.mu.Lock();running:=a.running[s.ID]!=nil;exit:=a.lastExit[s.ID];a.mu.Unlock()
		if !running {
			if exit!="Процесс завершился штатно" { t.Fatal(exit) }
			return
		}
		time.Sleep(200*time.Millisecond)
	}
	t.Fatal("Штатная остановка не завершилась")
}

func TestLiveMinecraft(t *testing.T) {
	if os.Getenv("HOSTFORGE_LIVE_MINECRAFT")!="1" || os.Getenv("HOSTFORGE_ACCEPT_MINECRAFT_EULA")!="1" {
		t.Skip("Реальная установка требует явного принятия EULA")
	}
	req:=InstallRequest{Name:"Проверка Minecraft",Game:"minecraft",Version:"1.21.1",Port:livePort(t,"minecraft"),Memory:1536,Consent:true}
	a,s:=liveInstall(t,req,8*time.Minute)
	f,err:=os.OpenFile(filepath.Join(s.Directory,"server.properties"),os.O_APPEND|os.O_WRONLY,0600)
	if err!=nil { t.Fatal(err) }
	_,err=f.WriteString("server-ip=127.0.0.1\nview-distance=2\nsimulation-distance=2\nlevel-name=acceptance-world\nmax-players=2\n")
	closeErr:=f.Close()
	if err!=nil || closeErr!=nil { t.Fatal(err,closeErr) }
	liveStart(t,a,s)
	liveReady(t,a,s,4*time.Minute)
	liveStop(t,a,s)
	if _,err:=os.Stat(filepath.Join(s.Directory,"acceptance-world","level.dat"));err!=nil { t.Fatal(err) }
	archive:=filepath.Join(a.root,"backups",s.ID,id()+".zip")
	if err:=createBackup(s.Directory,archive,func(int64,int){});err!=nil { t.Fatal(err) }
	dest:=filepath.Join(a.root,"restored-test")
	if err:=restoreBackup(archive,dest,func(int64,int){});err!=nil { t.Fatal(err) }
	if _,err:=os.Stat(filepath.Join(dest,"acceptance-world","level.dat"));err!=nil { t.Fatal(err) }
	ctx,cancel:=context.WithTimeout(context.Background(),8*time.Minute)
	defer cancel()
	j:=&InstallJob{ID:id(),Game:"minecraft",Directory:s.Directory}
	jar,version,err:=a.prepareUpdate(ctx,j,s,"1.21.4")
	if err!=nil { t.Fatal(err) }
	if err:=a.commitUpdate(s,jar,version);err!=nil { t.Fatal(err) }
	if a.servers[0].Version!="1.21.4" || a.servers[0].PreviousJar!="server.jar" { t.Fatal("Версия не переключилась") }
	if err:=a.rollbackJar(0);err!=nil { t.Fatal(err) }
	if a.servers[0].Version!="1.21.1" { t.Fatal("Откат не выполнен") }
}

func TestLiveCS2(t *testing.T) {
	if os.Getenv("HOSTFORGE_LIVE_CS2")!="1" || os.Getenv("HOSTFORGE_ACCEPT_STEAM")!="1" { t.Skip("Реальная установка требует явного принятия условий Steam") }
	tool:=os.Getenv("HOSTFORGE_STEAMCMD")
	if tool=="" { t.Fatal("Укажите абсолютный путь HOSTFORGE_STEAMCMD") }
	req:=InstallRequest{Name:"Проверка CS2",Game:"cs2",Port:livePort(t,"cs2"),Tool:tool,Consent:true}
	a,s:=liveInstall(t,req,70*time.Minute)
	s.Args=append([]string{"-ip","127.0.0.1"},s.Args...)
	s.Args=append(s.Args,"+sv_lan","1")
 a.servers[0]=s
	liveStart(t,a,s)
	liveReady(t,a,s,5*time.Minute)
	liveStop(t,a,s)
}
