package main

import (
	"bytes"
	"crypto/sha512"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func updateFixture(t *testing.T)(Server,*os.Root,extensionReceipt,extensionPlan){
	t.Helper()
	s,root:=packageFixture(t)
	data:=[]byte("old jar");sum:=sha512.Sum512(data)
	p:=extensionPlan{ProjectID:"P1",VersionID:"V1",File:"example.jar",Size:int64(len(data)),SHA512:hex.EncodeToString(sum[:])}
	if err:=publishExtension(root,s,p,bytes.NewReader(data));err!=nil{t.Fatal(err)}
	old,err:=readReceipt(root,"P1");if err!=nil||old==nil{t.Fatal(old,err)}
	next:=[]byte("new jar");h:=sha512.Sum512(next)
	p.VersionID="V2";p.Size=int64(len(next));p.SHA512=hex.EncodeToString(h[:])
	return s,root,*old,p
}
func TestUpdateAndHistory(t *testing.T){
	s,root,old,p:=updateFixture(t)
	if _,err:=stageUpdate(root,s,old,p,bytes.NewReader([]byte("bad jar")));err==nil{t.Fatal("wrong hash accepted")}
	if packagePending(s)||!receiptMatches(root,s,&old){t.Fatal("original lost")}
	rec,err:=stageUpdate(root,s,old,p,bytes.NewReader([]byte("new jar")));if err!=nil{t.Fatal(err)}
	if !packagePending(s){t.Fatal("missing journal")}
	if err:=applyUpdate(root,rec);err!=nil{t.Fatal(err)}
	if packagePending(s)||!receiptMatches(root,s,&rec.New){t.Fatal("new version missing")}
	ids,err:=listHistory(root);if err!=nil||len(ids)!=1{t.Fatal(ids,err)}
	ident,prev,err:=findPrevious(root,ids,rec.New,"");if err!=nil||!sameReceipt(prev.Old,old){t.Fatal(prev,err)}
	h,err:=openHistory(root,ident);if err!=nil{t.Fatal(err)};defer h.Close()
	d,err:=h.Open(".");if err!=nil{t.Fatal(err)};entries,err:=d.ReadDir(-1);d.Close();if err!=nil{t.Fatal(err)}
	for _,e:=range entries{if strings.HasSuffix(strings.ToLower(e.Name()),".jar"){t.Fatal("archived payload exposed as JAR",e.Name())}}
	f,err:=h.Open(oldJar);if err!=nil{t.Fatal(err)};defer f.Close()
	back:=extensionPlan{ProjectID:old.ProjectID,VersionID:old.VersionID,File:old.File,Size:old.Size,SHA512:old.SHA512}
	rec,err=stageUpdate(root,s,rec.New,back,f);if err!=nil{t.Fatal(err)}
	if err:=applyUpdate(root,rec);err!=nil{t.Fatal(err)}
	if !receiptMatches(root,s,&old){t.Fatal("rollback failed")}
}
func TestUpdateRecovery(t *testing.T){
	s,root,old,p:=updateFixture(t);p.File="next.jar"
	rec,err:=stageUpdate(root,s,old,p,bytes.NewReader([]byte("new jar")));if err!=nil{t.Fatal(err)}
	if err:=root.Remove(old.File);err!=nil{t.Fatal(err)}
	if err:=root.Link(filepath.Join(packageTxn,newJar),p.File);err!=nil{t.Fatal(err)}
	if err:=root.WriteFile(old.File,[]byte("foreign"),0600);err!=nil{t.Fatal(err)}
	if err:=rollbackPackages(root);err==nil{t.Fatal("foreign file removed")}
	if !packagePending(s){t.Fatal("lost journal")}
	if err:=root.Remove(old.File);err!=nil{t.Fatal(err)}
	if err:=rollbackPackages(root);err!=nil{t.Fatal(err)}
	if packagePending(s)||!receiptMatches(root,s,&rec.Old){t.Fatal("old version not restored")}
	if _,err:=root.Lstat(p.File);!os.IsNotExist(err){t.Fatal("new file remains",err)}
}
func TestUpdateDependencies(t *testing.T){
	p:=extensionPlan{ProjectID:"A",VersionID:"V1",Dependencies:[]extensionDependency{{ProjectID:"B",VersionID:"V2",Kind:"required"}}}
	plans:=map[string]extensionPlan{"A":p,"B":{ProjectID:"B",VersionID:"V2"}}
	if b:=updateDependencyCheck(plans);len(b)!=0{t.Fatal(b)}
	plans["B"]=extensionPlan{ProjectID:"B",VersionID:"V3"}
	if b:=updateDependencyCheck(plans);len(b)==0{t.Fatal("version mismatch accepted")}
}
