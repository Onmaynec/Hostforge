package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestArchiveHealthPersistence(t *testing.T) {
	s:=testRecord(t,t.TempDir())
	a:=App{root:t.TempDir()}
	dir:=filepath.Join(a.root,"backups",s.ID)
	if err:=os.MkdirAll(dir,0700);err!=nil { t.Fatal(err) }
	ident:=id()
	p:=filepath.Join(dir,ident+".zip")
	if err:=os.WriteFile(p,verificationZIP(t,"world/level.dat"),0600);err!=nil { t.Fatal(err) }
	if err,warn:=a.verifyBackup(p,func(int64,int){});err!=nil||warn!=nil { t.Fatal(err,warn) }
	// New App instance: no in-memory job or cached result.
	b:=App{root:a.root}
	list,err:=b.backupList(s)
	if err!=nil||len(list)!=1||list[0].Health!="passed"||list[0].LastCheck==nil { t.Fatal(list,err) }
	if err,warn:=b.verifyBackup(p,func(int64,int){});err!=nil||warn!=nil { t.Fatal(err,warn) }
	now:=time.Now().Add(time.Hour)
	if err:=os.Chtimes(p,now,now);err!=nil { t.Fatal(err) }
	list,err=b.backupList(s)
	if err!=nil||len(list)!=1||list[0].Health!="changed" { t.Fatal(list,err) }
	if err:=os.WriteFile(p,[]byte("broken zip"),0600);err!=nil { t.Fatal(err) }
	if err,warn:=b.verifyBackup(p,func(int64,int){});err==nil||warn!=nil { t.Fatal(err,warn) }
	list,err=b.backupList(s)
	if err!=nil||len(list)!=1||list[0].Health!="failed" { t.Fatal(list,err) }
	root,err:=b.openBackupRoot(s.ID)
	if err!=nil { t.Fatal(err) }
	defer root.Close()
	if err:=removeArchive(root,ident);err!=nil { t.Fatal(err) }
	if _,err:=root.Lstat(healthName(ident));!os.IsNotExist(err) { t.Fatal("metadata not removed",err) }
}

func TestCorruptHealthMetadataPreserved(t *testing.T) {
	s:=testRecord(t,t.TempDir())
	a:=App{root:t.TempDir()}
	dir:=filepath.Join(a.root,"backups",s.ID)
	if err:=os.MkdirAll(dir,0700);err!=nil { t.Fatal(err) }
	ident:=id()
	p:=filepath.Join(dir,ident+".zip")
	meta:=filepath.Join(dir,healthName(ident))
	if err:=os.WriteFile(p,verificationZIP(t,"world/level.dat"),0600);err!=nil { t.Fatal(err) }
	if err:=os.WriteFile(meta,[]byte("invalid"),0600);err!=nil { t.Fatal(err) }
	if err,warn:=a.verifyBackup(p,func(int64,int){});err!=nil||warn==nil { t.Fatal(err,warn) }
	got,err:=os.ReadFile(meta)
	if err!=nil||string(got)!="invalid" { t.Fatal(string(got),err) }
	list,err:=a.backupList(s)
	if err!=nil||len(list)!=1||list[0].Health!="unavailable" { t.Fatal(list,err) }
}
