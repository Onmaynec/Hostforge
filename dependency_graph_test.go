package main

import (
	"bytes"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func graphFixture(project,version string,deps ...extensionDependency)extensionPlan{
	return extensionPlan{ProjectID:project,VersionID:version,File:project+".jar",Size:3,SHA512:strings.Repeat("a",128),Dependencies:deps}
}
func TestDependencyGraphOrderAndConflict(t *testing.T){
	s:=Server{Game:"minecraft",MinecraftProfile:"fabric",Version:"1.21.1"}
	plans:=map[string]extensionPlan{
		"A":graphFixture("A","V1",extensionDependency{ProjectID:"B",Kind:"required"},extensionDependency{ProjectID:"C",Kind:"required"}),
		"B":graphFixture("B","V2",extensionDependency{ProjectID:"C",VersionID:"V3",Kind:"required"}),
		"C":graphFixture("C","V3"),
	}
	fetch:=func(_ context.Context,_ Server,p,v string)(extensionPlan,error){x,ok:=plans[p];if !ok||(v!=""&&x.VersionID!=v){return x,errors.New("missing version")};return x,nil}
	g,err:=resolveGraph(context.Background(),s,"A","",nil,fetch)
	if err!=nil||len(g.Nodes)!=3||g.Nodes[0].ProjectID!="C"||g.Nodes[1].ProjectID!="B"||g.Nodes[2].ProjectID!="A"||g.DownloadBytes!=9{t.Fatal(g,err)}
	plans["A"]=graphFixture("A","V1",extensionDependency{ProjectID:"B",Kind:"required"},extensionDependency{ProjectID:"C",VersionID:"V9",Kind:"required"})
	if _,err:=resolveGraph(context.Background(),s,"A","",nil,fetch);err==nil{t.Fatal("version conflict accepted")}
	plans["C"]=graphFixture("C","V3",extensionDependency{ProjectID:"A",Kind:"required"})
	if _,err:=resolveGraph(context.Background(),s,"A","",nil,fetch);err==nil{t.Fatal("cycle accepted")}
}
func TestExtensionLockIntegrity(t *testing.T){
	s:=Server{Game:"minecraft",MinecraftProfile:"fabric",Version:"1.21.1",Directory:t.TempDir()}
	if err:=os.Mkdir(filepath.Join(s.Directory,"mods"),0700);err!=nil{t.Fatal(err)}
	root,missing,err:=openAddonRoot(s);if err!=nil||missing{t.Fatal(err)};defer root.Close()
	data:=[]byte("fixture");sum:=sha512.Sum512(data)
	p:=extensionPlan{ProjectID:"Project1",VersionID:"Version1",File:"example.jar",Size:int64(len(data)),SHA512:hex.EncodeToString(sum[:])}
	if err:=publishExtension(root,s,p,bytes.NewReader(data));err!=nil{t.Fatal(err)}
	one,err:=buildExtensionLock(root,s);if err!=nil||!one.Complete||len(one.Entries)!=1||one.Entries[0].State!="verified-enabled"{t.Fatal(one,err)}
	two,err:=buildExtensionLock(root,s);if err!=nil||one.Fingerprint!=two.Fingerprint{t.Fatal(two,err)}
	if err:=toggleAddon(root,p.File,false);err!=nil{t.Fatal(err)}
	two,err=buildExtensionLock(root,s);if err!=nil||!two.Complete||two.Entries[0].State!="verified-disabled"||one.Fingerprint==two.Fingerprint{t.Fatal(two,err)}
	if err:=root.WriteFile(p.File+".disabled",[]byte("corrupt"),0600);err!=nil{t.Fatal(err)}
	two,err=buildExtensionLock(root,s);if err!=nil||two.Complete||two.Entries[0].State!="modified"{t.Fatal(two,err)}
	if err:=root.WriteFile("external.jar",[]byte("x"),0600);err!=nil{t.Fatal(err)}
	two,err=buildExtensionLock(root,s);if err!=nil||two.Complete||len(two.Entries)!=2||two.Entries[1].State!="untracked-enabled"{t.Fatal(two,err)}
}

func TestLockUnsupportedJar(t *testing.T){
	s:=Server{Game:"minecraft",MinecraftProfile:"fabric",Version:"1.21.1",Directory:t.TempDir()}
	if err:=os.Mkdir(filepath.Join(s.Directory,"mods"),0700);err!=nil{t.Fatal(err)}
	root,missing,err:=openAddonRoot(s);if err!=nil||missing{t.Fatal(err)};defer root.Close()
	if err:=root.Mkdir("directory.jar",0700);err!=nil{t.Fatal(err)}
	lock,err:=buildExtensionLock(root,s)
	if err!=nil||lock.Complete||len(lock.Entries)!=1||lock.Entries[0].State!="unsupported"{t.Fatal(lock,err)}
}
