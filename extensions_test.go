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

func TestExtensionPlan(t *testing.T){
	s:=Server{Game:"minecraft",MinecraftProfile:"fabric",Version:"1.21.1"}
	v:=extensionVersion{ID:"Version1",ProjectID:"Project1",Type:"release",Loaders:[]string{"fabric"},GameVersions:[]string{"1.21.1"},Files:[]extensionFile{{Name:"example.jar",URL:"https://cdn.modrinth.com/data/example.jar",Size:3,Primary:true,Hashes:map[string]string{"sha512":strings.Repeat("a",128)}}}}
	if _,err:=planVersion(s,"Project1",v);err!=nil{t.Fatal(err)}
	v.Loaders=[]string{"paper"}
	if _,err:=planVersion(s,"Project1",v);err==nil{t.Fatal("wrong loader accepted")}
	v.Loaders=[]string{"fabric"};v.Files[0].URL="https://evil.invalid/example.jar"
	if _,err:=planVersion(s,"Project1",v);err==nil{t.Fatal("wrong host accepted")}
}
func TestExtensionPublishAndDependencies(t *testing.T){
	s:=Server{Game:"minecraft",MinecraftProfile:"fabric",Version:"1.21.1",Directory:t.TempDir()}
	if err:=os.Mkdir(filepath.Join(s.Directory,"mods"),0700);err!=nil{t.Fatal(err)}
	root,missing,err:=openAddonRoot(s);if err!=nil||missing{t.Fatal(err)};defer root.Close()
	data:=[]byte("fixture")
	digest:=sha512.Sum512(data)
	p:=extensionPlan{ProjectID:"Project1",VersionID:"Version1",File:"example.jar",Size:int64(len(data)),SHA512:hex.EncodeToString(digest[:])}
	if err:=publishExtension(root,s,p,bytes.NewReader([]byte("corrupt")));err==nil{t.Fatal("wrong hash published")}
	if _,err:=root.Lstat(p.File);!os.IsNotExist(err){t.Fatal(err)}
	if err:=publishExtension(root,s,p,bytes.NewReader(data));err!=nil{t.Fatal(err)}
	if err:=publishExtension(root,s,p,bytes.NewReader(data));err==nil{t.Fatal("overwrite")}
	rec,err:=readReceipt(root,p.ProjectID);if err!=nil||!receiptMatches(root,s,rec){t.Fatal(rec,err)}
	q:=extensionPlan{ProjectID:"Project2",VersionID:"Version2",File:"next.jar",Size:p.Size,SHA512:p.SHA512,Dependencies:[]extensionDependency{{ProjectID:p.ProjectID,VersionID:p.VersionID,Kind:"required"}}}
	if blockers:=extensionBlockers(root,s,q);len(blockers)!=0{t.Fatal(blockers)}
	if err:=toggleAddon(root,p.File,false);err!=nil{t.Fatal(err)}
	if blockers:=extensionBlockers(root,s,q);len(blockers)==0{t.Fatal("disabled dependency accepted")}
	q.Dependencies[0].Kind="incompatible"
	if blockers:=extensionBlockers(root,s,q);len(blockers)==0{t.Fatal("incompatibility accepted")}
}
