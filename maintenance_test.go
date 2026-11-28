package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func jarArtifact(body string) artifact {
	h:=sha1.Sum([]byte(body))
	return artifact{URL:"https://piston-data.mojang.com/test",SHA1:hex.EncodeToString(h[:]),Size:int64(len(body))}
}

func TestResumeRange(t *testing.T) {
	body:="0123456789"
	item:=jarArtifact(body)
	dest:=filepath.Join(t.TempDir(),"server.jar")
	part:=dest+"."+item.SHA1+".part"
	if err:=os.WriteFile(part,[]byte(body[:4]),0600);err!=nil { t.Fatal(err) }
	client:=&http.Client{Transport:roundTripFunc(func(r *http.Request)(*http.Response,error){
		if r.Header.Get("Range")!="bytes=4-" { t.Fatal(r.Header) }
		return &http.Response{StatusCode:206,Header:http.Header{"Content-Range":{"bytes 4-9/10"}},ContentLength:6,Body:io.NopCloser(strings.NewReader(body[4:]))},nil
	})}
	if err:=resumableDownload(context.Background(),client,item,dest,func(int64,int64){});err!=nil { t.Fatal(err) }
	if b,err:=os.ReadFile(dest);err!=nil || string(b)!=body { t.Fatal(string(b),err) }
	if _,err:=os.Stat(part);!os.IsNotExist(err) { t.Fatal(err) }
	if err:=resumableDownload(context.Background(),nil,item,dest,func(int64,int64){});err!=nil { t.Fatal("повторная проверка",err) }
}

func TestResumeFallbackAndIntegrity(t *testing.T) {
	for _, test:=range []struct{name string;status int;header string;body string;ok bool}{
		{"полная загрузка вместо диапазона",200,"","0123456789",true},
		{"неверный диапазон",206,"bytes 3-8/10","456789",false},
		{"неверная сумма",206,"bytes 4-9/10","XXXXXX",false},
		{"обрыв",206,"bytes 4-9/10","45",false},
	} {
		t.Run(test.name,func(t *testing.T){
			item:=jarArtifact("0123456789")
			dest:=filepath.Join(t.TempDir(),"server.jar")
			part:=dest+"."+item.SHA1+".part"
			if err:=os.WriteFile(part,[]byte("0123"),0600);err!=nil { t.Fatal(err) }
			c:=&http.Client{Transport:roundTripFunc(func(r *http.Request)(*http.Response,error){
				return &http.Response{StatusCode:test.status,Header:http.Header{"Content-Range":{test.header}},ContentLength:-1,Body:io.NopCloser(strings.NewReader(test.body))},nil
			})}
			err:=resumableDownload(context.Background(),c,item,dest,func(int64,int64){})
			if (err==nil)!=test.ok { t.Fatal(err) }
			if !test.ok {
				if _,err:=os.Stat(dest);!os.IsNotExist(err) { t.Fatal("принят неверный JAR") }
				if test.name=="обрыв" { if b,err:=os.ReadFile(part);err!=nil || string(b)!="012345" { t.Fatal(string(b),err) } }
				if test.name=="неверная сумма" { if _,err:=os.Stat(part);!os.IsNotExist(err) { t.Fatal("повреждённая часть сохранена") } }
			}
		})
	}
}

func TestPersistInterruptedInstall(t *testing.T) {
	a:=App{root:t.TempDir()}
	ident:=id()
	j:=&InstallJob{ID:ident,Name:"world",Game:"minecraft",Kind:"install",State:"running",Directory:filepath.Join(a.root,"installations",ident),persist:true,request:InstallRequest{Name:"world",Game:"minecraft",Version:"1.21",Port:25565,Memory:2048,Consent:true}}
	if err:=a.saveJob(j);err!=nil { t.Fatal(err) }
	b:=App{root:a.root}
	if err:=b.loadJobs();err!=nil { t.Fatal(err) }
	loaded:=b.jobs[ident]
	if loaded==nil || loaded.State!="interrupted" || !loaded.Resumable || loaded.request.Version!="1.21" { t.Fatal(loaded) }
	b.servers=[]Server{{ID:ident}}
	if err:=b.loadJobs();err!=nil { t.Fatal(err) }
	if b.jobs[ident].State!="complete" || b.jobs[ident].Resumable { t.Fatal(b.jobs[ident]) }
}

func managedFixture(t *testing.T) (*App,Server) {
	t.Helper()
	root:=t.TempDir();ident:=id()
	dir:=filepath.Join(root,"installations",ident)
	if err:=os.MkdirAll(dir,0700);err!=nil { t.Fatal(err) }
	exe,err:=os.Executable();if err!=nil { t.Fatal(err) }
	s:=Server{ID:ident,Name:"world",Game:"minecraft",Version:"1.0",Directory:dir,Executable:exe,Args:[]string{"-jar","server.jar"},Port:25565}
	if err:=os.WriteFile(filepath.Join(dir,"server.jar"),[]byte("old"),0600);err!=nil { t.Fatal(err) }
	return &App{root:root,token:"secret",servers:[]Server{s}},s
}

func TestRollbackJarAndBusy(t *testing.T) {
	a,s:=managedFixture(t)
	jar:="server-"+strings.Repeat("a",40)+".jar"
	if err:=os.WriteFile(filepath.Join(s.Directory,jar),[]byte("new"),0600);err!=nil { t.Fatal(err) }
	a.servers[0]=switchJar(s,jar,"2.0")
	path:="/api/servers/"+s.ID
	a.jobs=map[string]*InstallJob{"job":{Kind:"update",ServerID:s.ID,Directory:s.Directory,State:"running"}}
	if !a.busy(s) || !a.launchConflict(s) || !a.storageConflict(s) { t.Fatal("не блокируются конфликты") }
	if w:=request(a,"POST",path+"/rollback",`{"consent":true}`);w.Code!=409 { t.Fatal(w.Code,w.Body.String()) }
	delete(a.jobs,"job")
	if w:=request(a,"POST",path+"/rollback",`{"consent":true}`);w.Code!=200 { t.Fatal(w.Code,w.Body.String()) }
	if got:=a.servers[0];got.Version!="1.0" || jarName(got.Args)!="server.jar" || got.PreviousJar!=jar { t.Fatal(got) }
	if b,err:=os.ReadFile(filepath.Join(s.Directory,jar));err!=nil || string(b)!="new" { t.Fatal(string(b),err) }
}

func TestMinecraftStatusProtocol(t *testing.T) {
	l,err:=net.Listen("tcp4","127.0.0.1:0")
	if err!=nil { t.Fatal(err) }
	defer l.Close()
	data:=[]byte(`{"version":{"name":"fixture","protocol":767},"players":{"online":2,"max":20}}`)
	packet:=append(appendVarInt([]byte{0},uint32(len(data))),data...)
	go func(){
		conn,e:=l.Accept();if e!=nil{return};defer conn.Close()
		conn.SetDeadline(time.Now().Add(time.Second))
		r:=bufio.NewReader(conn)
		for i:=0;i<2;i++ {
			n,e:=readVarInt(r);if e!=nil || n>4096{return}
			if _,e=io.CopyN(io.Discard,r,int64(n));e!=nil{return}
		}
		conn.Write(mcPacket(packet))
	}()
	g,tcp:=minecraftStatus(l.Addr().(*net.TCPAddr).Port)
	if tcp!="reachable" || g.State!="responding" || g.Players==nil || *g.Players!=2 || g.MaxPlayers==nil || *g.MaxPlayers!=20 { t.Fatal(g,tcp) }
	if _,err:=parseMinecraftStatus([]byte{0,2,'{'});err==nil { t.Fatal("принят повреждённый пакет") }
}

func TestCS2Challenge(t *testing.T) {
	l,err:=net.ListenPacket("udp4","127.0.0.1:0")
	if err!=nil { t.Fatal(err) }
	defer l.Close()
	l.SetDeadline(time.Now().Add(time.Second))
	go func(){
		buf:=make([]byte,1024)
		_,addr,e:=l.ReadFrom(buf);if e!=nil{return}
		challenge:=[]byte{1,2,3,4}
		l.WriteTo(append([]byte{255,255,255,255,0x41},challenge...),addr)
		n,addr,e:=l.ReadFrom(buf);if e!=nil||!bytes.HasSuffix(buf[:n],challenge){return}
		response:=append([]byte{255,255,255,255,0x49,17},[]byte("name\x00de_dust2\x00csgo\x00Counter-Strike 2\x00")...)
		response=append(response,218,2,3,16,0,'d','l',0,1)
		response=append(response,[]byte("1.0\x00")...)
		l.WriteTo(response,addr)
	}()
	g:=cs2Status(l.LocalAddr().(*net.UDPAddr).Port)
	if g.State!="responding"||g.Map!="de_dust2"||g.Players==nil||*g.Players!=3 { t.Fatal(g) }
}

func TestDeleteBackupKeepsLast(t *testing.T) {
	a,s:=managedFixture(t)
	dir:=filepath.Join(a.root,"backups",s.ID)
	if err:=os.MkdirAll(dir,0700);err!=nil { t.Fatal(err) }
	ident,other:=id(),id()
	for _,n:=range []string{ident,other} { if err:=os.WriteFile(filepath.Join(dir,n+".zip"),[]byte(n),0600);err!=nil { t.Fatal(err) } }
	path:="/api/servers/"+s.ID+"/backups"
	w:=request(a,"GET",path,"")
	var result struct{Total int64 `json:"total_bytes"`}
	if w.Code!=200||json.Unmarshal(w.Body.Bytes(),&result)!=nil||result.Total!=64 { t.Fatal(w.Code,w.Body.String()) }
	if w:=request(a,"DELETE",path,fmt.Sprintf(`{"id":%q,"confirm":true}`,ident));w.Code!=200 { t.Fatal(w.Code,w.Body.String()) }
	if w:=request(a,"DELETE",path,fmt.Sprintf(`{"id":%q,"confirm":true}`,other));w.Code!=409 { t.Fatal(w.Code,w.Body.String()) }
}

func TestUpdatePipeline(t *testing.T) {
	a,s:=managedFixture(t)
	world:=filepath.Join(s.Directory,"world.dat")
	if err:=os.WriteFile(world,[]byte("saved world"),0600);err!=nil { t.Fatal(err) }
	if err:=a.save();err!=nil { t.Fatal(err) }
	j:=&InstallJob{ID:id(),Game:"minecraft",Directory:s.Directory}
	item:=jarArtifact("new verified jar")
	resolve:=func(context.Context,string)(string,versionDetails,error){
		var d versionDetails
		d.Downloads.Server=item
		return "2.0",d,nil
	}
	java:=func(context.Context,string,string,versionDetails)(string,error){return s.Executable,nil}
	client:=func(body string)*http.Client{
		return &http.Client{Transport:roundTripFunc(func(*http.Request)(*http.Response,error){
			return &http.Response{StatusCode:200,ContentLength:int64(len(body)),Body:io.NopCloser(strings.NewReader(body))},nil
		})}
	}
	if _,_,err:=a.prepareUpdateWith(context.Background(),j,s,"latest",resolve,java,client("bad invalid jar!"));err==nil { t.Fatal("принят повреждённый JAR") }
	if a.servers[0].Version!="1.0" || jarName(a.servers[0].Args)!="server.jar" { t.Fatal("версия изменилась после ошибки") }
	jar,version,err:=a.prepareUpdateWith(context.Background(),j,s,"latest",resolve,java,client("new verified jar"))
	if err!=nil { t.Fatal(err) }
	if a.servers[0].Version!="1.0" { t.Fatal("состояние изменилось до записи") }
	if err:=a.commitUpdate(s,jar,version);err!=nil { t.Fatal(err) }
	b:=App{root:a.root}
	if err:=b.loadRegistry();err!=nil { t.Fatal(err) }
	if b.servers[0].Version!="2.0" || b.servers[0].PreviousJar!="server.jar" || jarName(b.servers[0].Args)!=jar { t.Fatal(b.servers) }
	for name,want:=range map[string]string{"world.dat":"saved world","server.jar":"old",jar:"new verified jar"} {
		if data,err:=os.ReadFile(filepath.Join(s.Directory,name));err!=nil || string(data)!=want { t.Fatal(name,string(data),err) }
	}
	files,err:=a.backupList(s)
	if err!=nil||len(files)!=2 { t.Fatal(files,err) }
}

func TestUpdateRequiresConsentAndManagedRecord(t *testing.T) {
	a,s:=managedFixture(t)
	path:="/api/servers/"+s.ID+"/update"
	if w:=request(a,"POST",path,`{"version":"latest"}`);w.Code!=400 { t.Fatal(w.Code,w.Body.String()) }
	a.servers[0].Version=""
	if w:=request(a,"POST",path,`{"version":"latest","consent":true}`);w.Code!=400 { t.Fatal(w.Code,w.Body.String()) }
	if len(a.jobs)!=0 { t.Fatal("создано задание без разрешения") }
}
