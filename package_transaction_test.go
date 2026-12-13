package main

import (
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func packageFixture(t *testing.T)(Server,*os.Root){
	t.Helper()
	s:=Server{Game:"minecraft",MinecraftProfile:"fabric",Version:"1.21.1",Directory:t.TempDir()}
	if err:=os.Mkdir(filepath.Join(s.Directory,"mods"),0700);err!=nil{t.Fatal(err)}
	root,missing,err:=openAddonRoot(s);if err!=nil||missing{t.Fatal(err)}
	t.Cleanup(func(){root.Close()})
	return s,root
}
func TestPackageCommit(t *testing.T){
	s,root:=packageFixture(t)
	f,err:=os.CreateTemp(t.TempDir(),"jar");if err!=nil{t.Fatal(err)};defer f.Close()
	if _,err:=f.WriteString("fixture");err!=nil{t.Fatal(err)}
	sum:=sha512.Sum512([]byte("fixture"))
	p:=extensionPlan{ProjectID:"P1",VersionID:"V1",File:"fixture.jar",Size:7,SHA512:hex.EncodeToString(sum[:])}
	g:=dependencyGraph{Nodes:[]graphNode{{extensionPlan:p}},DownloadBytes:7}
	if err:=commitPackages(root,s,g,map[string]*os.File{"P1":f});err!=nil{t.Fatal(err)}
	if packagePending(s){t.Fatal("journal remains")}
	lock,err:=buildExtensionLock(root,s)
	if err!=nil||!lock.Complete||len(lock.Entries)!=1||lock.Entries[0].State!="verified-enabled"{t.Fatal(lock,err)}
	if err:=commitPackages(root,s,g,map[string]*os.File{"P1":f});err==nil{t.Fatal("overwrote installed file")}
	if packagePending(s){t.Fatal("journal remains after preflight failure")}
}
func TestPackageRollbackPreservesForeign(t *testing.T){
	s,root:=packageFixture(t)
	if err:=root.Mkdir(packageTxn,0700);err!=nil{t.Fatal(err)}
	stage,err:=openPackageStage(root);if err!=nil{t.Fatal(err)};defer stage.Close()
	data:="fixture";sum:=sha512.Sum512([]byte(data));hash:=hex.EncodeToString(sum[:])
	rec:=packageRecord{Schema:1,Items:[]packageItem{{Project:"P1",File:"fixture.jar",Size:7,SHA512:hash,ReceiptSize:7,ReceiptSHA512:hash}}}
	for _,name:=range []string{"fixture.jar",receiptName("P1")}{if err:=stageWrite(stage,name,strings.NewReader(data),7,hash);err!=nil{t.Fatal(err)}}
	b,_:=json.Marshal(rec);j:=sha512.Sum512(b)
	if err:=stageWrite(stage,packageJournal,strings.NewReader(string(b)),int64(len(b)),hex.EncodeToString(j[:]));err!=nil{t.Fatal(err)}
	if err:=root.Link(filepath.Join(packageTxn,"fixture.jar"),"fixture.jar");err!=nil{t.Fatal(err)}
	if err:=root.WriteFile(receiptName("P1"),[]byte("foreign"),0600);err!=nil{t.Fatal(err)}
	stage.Close()
	if !packagePending(s){t.Fatal("no recovery marker")}
	if err:=rollbackPackages(root);err==nil{t.Fatal("foreign file accepted")}
	if _,err:=root.Lstat("fixture.jar");err!=nil{t.Fatal("removed before validating all links",err)}
	if err:=root.Remove(receiptName("P1"));err!=nil{t.Fatal(err)}
	if err:=rollbackPackages(root);err!=nil{t.Fatal(err)}
	if packagePending(s){t.Fatal("journal remains")}
	if _,err:=root.Lstat("fixture.jar");!os.IsNotExist(err){t.Fatal("link remains",err)}
}
