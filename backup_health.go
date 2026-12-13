package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"
)

const maxHealthRecord = 4096

type ArchiveHealth struct {
	Schema int `json:"schema"`
	Result string `json:"result"`
	CheckedAt time.Time `json:"checked_at"`
	Size int64 `json:"size"`
	Modified time.Time `json:"modified"`
}

func healthName(ident string) string { return ident+".verify.json" }

func readArchiveHealth(root *os.Root, ident string) (*ArchiveHealth,error) {
	if !validID(ident) { return nil,errors.New("Неверный идентификатор архива") }
	name:=healthName(ident)
	size,exists,err:=regularSize(root,name)
	if err!=nil || !exists { return nil,err }
	if size>maxHealthRecord { return nil,errors.New("Запись проверки слишком велика") }
	f,err:=root.Open(name)
	if err!=nil { return nil,err }
	defer f.Close()
	b,err:=io.ReadAll(io.LimitReader(f,maxHealthRecord+1))
	if err!=nil { return nil,err }
	var h ArchiveHealth
	if len(b)>maxHealthRecord || json.Unmarshal(b,&h)!=nil || h.Schema!=1 ||
		(h.Result!="passed" && h.Result!="failed") || h.Size<0 || h.CheckedAt.IsZero() || h.Modified.IsZero() {
		return nil,errors.New("Запись проверки повреждена")
	}
	return &h,nil
}

func writeArchiveHealth(root *os.Root, ident string, h ArchiveHealth) error {
	// Preserve malformed or unsupported metadata for manual inspection.
	if _,err:=readArchiveHealth(root,ident);err!=nil { return err }
	b,err:=json.Marshal(h)
	if err!=nil { return err }
	tmp:=".verify-"+id()+".part"
	f,err:=root.OpenFile(tmp,os.O_WRONLY|os.O_CREATE|os.O_EXCL,0600)
	if err!=nil { return err }
	defer root.Remove(tmp)
	if _,err=f.Write(b);err==nil { err=f.Sync() }
	if closeErr:=f.Close();err==nil { err=closeErr }
	if err!=nil { return err }
	return root.Rename(tmp,healthName(ident))
}

func archiveHealth(root *os.Root, ident string, info os.FileInfo) (string,*ArchiveHealth) {
	h,err:=readArchiveHealth(root,ident)
	if err!=nil { return "unavailable",nil }
	if h==nil { return "unchecked",nil }
	if h.Size!=info.Size() || !h.Modified.Equal(info.ModTime()) { return "changed",h }
	return h.Result,h
}
