package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const automaticMarker="hostforge-auto-v1\n"

func (a *App) openBackupRoot(ident string) (*os.Root,error) {
	if !validID(ident) { return nil,errors.New("Неверный идентификатор сервера") }
	dir:=filepath.Join(a.root,"backups",ident)
	base,err:=filepath.EvalSymlinks(a.root)
	if err!=nil { return nil,err }
	resolved,err:=filepath.EvalSymlinks(dir)
	if err!=nil { return nil,err }
	rel,err:=filepath.Rel(filepath.Join(base,"backups",ident),resolved)
	if err!=nil || rel!="." { return nil,errors.New("Хранилище архивов перенаправлено ссылкой") }
	return os.OpenRoot(dir)
}

func isAutomatic(root *os.Root,ident string) bool {
	if !validID(ident) { return false }
	size,exists,err:=regularSize(root,ident+".auto")
	if err!=nil || !exists || size!=int64(len(automaticMarker)) { return false }
	f,err:=root.Open(ident+".auto")
	if err!=nil { return false }
	defer f.Close()
	data,err:=io.ReadAll(io.LimitReader(f,64))
	return err==nil && string(data)==automaticMarker
}

func (a *App) markAutomatic(s Server,ident string) error {
	root,err:=a.openBackupRoot(s.ID)
	if err!=nil { return err }
	defer root.Close()
	if _,exists,err:=regularSize(root,ident+".zip");err!=nil || !exists { return errors.New("Архив не найден") }
	if isAutomatic(root,ident) { return nil }
	f,err:=root.OpenFile(ident+".auto",os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600)
	if err!=nil { return err }
	_,err=f.WriteString(automaticMarker)
	if err==nil { err=f.Sync() }
	if closeErr:=f.Close();err==nil { err=closeErr }
	if err!=nil { root.Remove(ident+".auto") }
	return err
}

func removeArchive(root *os.Root,ident string) error {
	if !validID(ident) { return errors.New("Неверный идентификатор архива") }
	if _,exists,err:=regularSize(root,ident+".zip");err!=nil || !exists { return errors.New("Архив не найден или является ссылкой") }
	if err:=root.Remove(ident+".zip");err!=nil { return err }
	if isAutomatic(root,ident) { root.Remove(ident+".auto") }
	// Removing the metadata name cannot follow a symlink; never recursively remove it.
	root.Remove(healthName(ident))
	return nil
}

func (a *App) pruneAutomatic(s Server,newest string) (int,error) {
	if s.BackupKeep<1 || s.BackupKeep>100 { return 0,nil }
	files,err:=a.backupList(s)
	if err!=nil { return 0,err }
	root,err:=a.openBackupRoot(s.ID)
	if err!=nil { return 0,err }
	defer root.Close()
	if _,exists,err:=regularSize(root,newest+".zip");err!=nil || !exists { return 0,errors.New("Новая резервная копия отсутствует") }
	if !isAutomatic(root,newest) { return 0,errors.New("Новая автоматическая копия не отмечена") }
	keep:=map[string]bool{newest:true}
	for _,f:=range files {
		if f.Automatic && len(keep)<s.BackupKeep { keep[f.ID]=true }
	}
	deleted:=0
	for _,f:=range files {
		if !f.Automatic || keep[f.ID] || !isAutomatic(root,f.ID) { continue }
		if err:=removeArchive(root,f.ID);err!=nil { return deleted,err }
		deleted++
	}
	return deleted,nil
}

func archiveID(path string) string {
	return strings.TrimSuffix(filepath.Base(path),".zip")
}
