package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func verificationZIP(t *testing.T, names ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, name := range names {
		w, err := z.CreateHeader(&zip.FileHeader{Name:name,Method:zip.Store})
		if err != nil { t.Fatal(err) }
		if !strings.HasSuffix(name,"/") {
			if _, err := io.WriteString(w,"payload-verification"); err != nil { t.Fatal(err) }
		}
	}
	if err := z.Close(); err != nil { t.Fatal(err) }
	return b.Bytes()
}

func TestVerifyArchiveContent(t *testing.T) {
	data := verificationZIP(t,"world/","world/level.dat")
	z, err := zip.NewReader(bytes.NewReader(data),int64(len(data)))
	if err != nil { t.Fatal(err) }
	var count int
	if err := verifyArchive(z,func(_ int64,n int){count=n}); err != nil || count!=2 { t.Fatal(err,count) }
	i := bytes.Index(data,[]byte("payload-verification"))
	if i<0 { t.Fatal("fixture") }
	data[i] ^= 1
	z, err = zip.NewReader(bytes.NewReader(data),int64(len(data)))
	if err != nil { t.Fatal(err) }
	if err := verifyArchive(z,func(int64,int){}); err == nil { t.Fatal("corrupt CRC accepted") }
}

func TestArchiveNamespace(t *testing.T) {
	for _, names := range [][]string{{"../escape"},{"world/a","world/a"},{"World/a","world/b"},{"a","a/b"},{"a/b","a"},{"CON.txt"},{"bad./file"},{"a:stream"}} {
		t.Run(strings.Join(names,"_"),func(t *testing.T){
			data:=verificationZIP(t,names...)
			z,err:=zip.NewReader(bytes.NewReader(data),int64(len(data)))
			if err != nil { return } // archive/zip may reject insecure paths itself
			if _,err:=validateArchive(z);err==nil { t.Fatal("unsafe archive accepted") }
		})
	}
}

func TestVerifyBackupAPIAndDiagnostics(t *testing.T) {
	s:=testRecord(t,t.TempDir())
	a:=App{root:t.TempDir(),token:"secret",servers:[]Server{s},running:map[string]*Runtime{s.ID:{}}}
	dir:=filepath.Join(a.root,"backups",s.ID)
	if err:=os.MkdirAll(dir,0700);err!=nil { t.Fatal(err) }
	ident:=id()
	data:=verificationZIP(t,"world/level.dat")
	filename:=filepath.Join(dir,ident+".zip")
	if err:=os.WriteFile(filename,data,0600);err!=nil { t.Fatal(err) }
	p:="/api/servers/"+s.ID
	body:=`{"id":"`+ident+`"}`
	if w:=request(&a,"POST",p+"/verify-backup",body);w.Code!=409 { t.Fatal(w.Code,w.Body.String()) }
	delete(a.running,s.ID)
	if w:=request(&a,"POST",p+"/verify-backup",body);w.Code!=200 { t.Fatal(w.Code,w.Body.String()) }
	deadline:=time.Now().Add(5*time.Second)
	for {
		a.mu.Lock()
		job:=*a.backups[s.ID]
		a.mu.Unlock()
		if job.State=="failed" { t.Fatal(job.Error) }
		if job.State=="complete" {
			if job.Kind!="verify" || job.FinishedAt=="" { t.Fatal(job) }
			break
		}
		if time.Now().After(deadline) { t.Fatal("verification did not finish") }
		time.Sleep(10*time.Millisecond)
	}
	after,err:=os.ReadFile(filename)
	if err!=nil || !bytes.Equal(after,data) { t.Fatal("archive modified",err) }
	if w:=request(&a,"POST",p+"/diagnostics",`{}`);w.Code!=400 { t.Fatal(w.Code) }
	w:=request(&a,"POST",p+"/diagnostics",`{"archives":true}`)
	if w.Code!=200 { t.Fatal(w.Code,w.Body.String()) }
	var report map[string]json.RawMessage
	if err:=json.Unmarshal(w.Body.Bytes(),&report);err!=nil { t.Fatal(err) }
	if len(report)!=3 || report["archives"]==nil || strings.Contains(w.Body.String(),s.ID) || strings.Contains(w.Body.String(),ident) { t.Fatal(w.Body.String()) }
}
