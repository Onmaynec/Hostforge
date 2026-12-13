package main

import (
	"os"
	"runtime"
	"testing"
	"time"
)

func TestRecoveryClassification(t *testing.T) {
	ev:=processEvidence{Start:"123",Image:"image",Boot:"boot"}
	rec:=recoveryRecord{PID:12,Platform:runtime.GOOS,Evidence:ev}
	if classifyRecovery(rec,ev,"observed")!="candidate" { t.Fatal("match") }
	if classifyRecovery(rec,processEvidence{Start:"124",Image:"image",Boot:"boot"},"observed")!="different" { t.Fatal("PID reuse") }
	if classifyRecovery(rec,processEvidence{Start:"123",Image:"other",Boot:"boot"},"observed")!="different" { t.Fatal("different image") }
	if classifyRecovery(rec,processEvidence{Start:"123",Image:"image",Boot:"other"},"observed")!="different" { t.Fatal("different boot") }
	if classifyRecovery(rec,ev,"unknown")!="unknown" { t.Fatal("unknown") }
	if classifyRecovery(rec,ev,"absent")!="absent" { t.Fatal("absent") }
	rec.Evidence=processEvidence{}
	if classifyRecovery(rec,ev,"observed")!="unknown" { t.Fatal("missing identity") }
}

func TestRecoveryIntentBlocksAfterRestart(t *testing.T) {
	s:=testRecord(t,t.TempDir())
	a:=App{root:t.TempDir(),token:"secret",servers:[]Server{s}}
	if _,err:=a.beginRecovery(s.ID);err!=nil { t.Fatal(err) }
	b:=App{root:a.root,token:"secret",servers:[]Server{s}}
	if !b.busy(s)||b.recoveryState(s).State!="unknown" { t.Fatal("missing block") }
	p:="/api/servers/"+s.ID
	if w:=request(&b,"POST",p+"/start","");w.Code!=409 { t.Fatal(w.Code,w.Body.String()) }
	if w:=request(&b,"POST",p+"/backups","");w.Code!=409 { t.Fatal(w.Code,w.Body.String()) }
	if w:=request(&b,"POST",p+"/force-stop","");w.Code!=409 { t.Fatal(w.Code,w.Body.String()) }
	if w:=request(&b,"POST",p+"/recovery",`{}`);w.Code!=400 { t.Fatal(w.Code,w.Body.String()) }
	if w:=request(&b,"POST",p+"/recovery",`{"confirm_stopped":true}`);w.Code!=200 { t.Fatal(w.Code,w.Body.String()) }
	if b.busy(s) { t.Fatal("still blocked") }
}

func TestRecoveryCurrentProcessReadOnly(t *testing.T) {
	if runtime.GOOS=="darwin" { t.Skip("native identity provider not implemented") }
	s:=testRecord(t,t.TempDir())
	a:=App{root:t.TempDir(),token:"secret",servers:[]Server{s}}
	rec,err:=a.beginRecovery(s.ID)
	if err!=nil { t.Fatal(err) }
	rec.PID=os.Getpid()
	ev,state:=inspectProcess(rec.PID)
	if state!="observed" { t.Fatal("cannot read own process",state) }
	rec.Evidence=ev
	if err:=a.saveRecovery(s.ID,rec);err!=nil { t.Fatal(err) }
	if got:=a.recoveryState(s);got.State!="candidate"||!got.Blocked { t.Fatal(got) }
	if w:=request(&a,"POST","/api/servers/"+s.ID+"/recovery",`{"confirm_stopped":true}`);w.Code!=409 { t.Fatal(w.Code,w.Body.String()) }
	rec.Evidence.Start+="different"
	if err:=a.saveRecovery(s.ID,rec);err!=nil { t.Fatal(err) }
	if got:=a.recoveryState(s);got.State!="different"||!got.Blocked { t.Fatal(got) }
}

func TestRecoveryCorruptMarker(t *testing.T) {
	s:=testRecord(t,t.TempDir())
	a:=App{root:t.TempDir()}
	if err:=os.WriteFile(a.recoveryPath(s.ID),[]byte("broken"),0600);err!=nil { t.Fatal(err) }
	if got:=a.recoveryState(s);got.State!="unavailable"||!got.Blocked { t.Fatal(got) }
	if _,err:=a.beginRecovery(s.ID);err==nil { t.Fatal("overwrote broken marker") }
	b,err:=os.ReadFile(a.recoveryPath(s.ID))
	if err!=nil||string(b)!="broken" { t.Fatal(string(b),err) }
}

func TestRecoveryCleanLifecycle(t *testing.T) {
	s:=testRecord(t,t.TempDir())
	s.Args=[]string{"-test.run=^TestFixtureExit$","--","hostforge-fixture-exit"}
	a:=App{root:t.TempDir(),token:"secret",servers:[]Server{s}}
	if w:=request(&a,"POST","/api/servers/"+s.ID+"/start","");w.Code!=200 { t.Fatal(w.Code,w.Body.String()) }
	deadline:=time.Now().Add(5*time.Second)
	for time.Now().Before(deadline) {
		a.mu.Lock()
		done:=a.running[s.ID]==nil
		blocked:=a.recoveryState(s).Blocked
		a.mu.Unlock()
		if done { if blocked { t.Fatal("marker left after clean wait") };return }
		time.Sleep(20*time.Millisecond)
	}
	t.Fatal("process did not finish")
}
