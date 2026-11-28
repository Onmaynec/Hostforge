package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
)

const maxInstallJobs = 100

type savedInstall struct {
	Job InstallJob    `json:"job"`
	Request InstallRequest `json:"request"`
}

func (a *App) jobPath(ident string) string {
	return filepath.Join(a.root,"install-jobs",ident+".json")
}

func (a *App) saveJob(j *InstallJob) error {
	if !validID(j.ID) || !j.persist { return nil }
	dir:=filepath.Dir(a.jobPath(j.ID))
	if err:=os.MkdirAll(dir,0700);err!=nil { return err }
	data,err:=json.Marshal(savedInstall{Job:*j,Request:j.request})
	if err!=nil { return err }
	if len(data)>128<<10 { return errors.New("Превышен размер состояния установки") }
	f,err:=os.CreateTemp(dir,".job-*")
	if err!=nil { return err }
	defer os.Remove(f.Name())
	if _,err=f.Write(data);err==nil { err=f.Sync() }
	if closeErr:=f.Close();err==nil { err=closeErr }
	if err!=nil { return err }
	return os.Rename(f.Name(),a.jobPath(j.ID))
}

func (a *App) persistJob(j *InstallJob) {
	if err:=a.saveJob(j);err!=nil {
		j.Error=strings.TrimSpace(j.Error+" Не удалось сохранить состояние: "+err.Error())
		log.Printf("Ошибка сохранения задания %s: %v",j.ID,err)
	}
}

func (a *App) loadJobs() error {
	dir:=filepath.Join(a.root,"install-jobs")
	entries,err:=os.ReadDir(dir)
	if os.IsNotExist(err) { return nil }
	if err!=nil { return err }
	if a.jobs==nil { a.jobs=make(map[string]*InstallJob) }
	for _, entry:=range entries {
		ident:=strings.TrimSuffix(entry.Name(),".json")
		if !validID(ident) || entry.Name()!=ident+".json" { continue }
		if len(a.jobs)>=maxInstallJobs { return errors.New("Слишком много сохранённых заданий установки") }
		st,err:=entry.Info()
		if err!=nil || !st.Mode().IsRegular() || st.Size()>128<<10 {
			return fmt.Errorf("Некорректный файл задания %s",ident)
		}
		b,err:=os.ReadFile(filepath.Join(dir,entry.Name()))
		if err!=nil { return err }
		var rec savedInstall
		if json.Unmarshal(b,&rec)!=nil || rec.Job.ID!=ident || rec.Job.Name!=rec.Request.Name || rec.Job.Game!=rec.Request.Game || validateInstall(&rec.Request)!=nil {
			return fmt.Errorf("Некорректное состояние задания %s",ident)
		}
		j:=rec.Job
		j.request,j.persist=rec.Request,true
		if j.Kind=="" { j.Kind="install" }
		if j.Kind=="install" {
			j.Directory=filepath.Join(a.root,"installations",ident)
			for _, s:=range a.servers {
				if s.ID==ident { j.State,j.Stage,j.ServerID,j.Error="complete","Готов к запуску",ident,"" }
			}
			j.Resumable=(j.Game=="minecraft" || j.Game=="cs2") && j.State!="complete"
		} else if j.Kind=="cs2-stage" && j.Game=="cs2" && validID(j.SourceServerID) {
			j.Directory=filepath.Join(a.root,"installations",ident)
			j.SourceDirectory=filepath.Join(a.root,"installations",j.SourceServerID,"server")
			j.Resumable=false
			for _,s:=range a.servers {
				if s.ID==ident { j.State,j.Stage,j.ServerID,j.Error="complete","Обновлённая копия готова",ident,"" }
			}
		} else if j.Kind=="update" && validID(j.ServerID) && j.Game=="minecraft" {
			j.Directory=filepath.Join(a.root,"installations",j.ServerID)
			j.Resumable=false
			for _,s:=range a.servers {
				if s.ID==j.ServerID && s.Version==rec.Request.Version && jarName(s.Args)==j.TargetJar && j.TargetJar!="" {
					j.State,j.Stage,j.Error="complete","Обновление завершено",""
				}
			}
		} else { return fmt.Errorf("Неизвестный тип задания %s",ident) }
		if j.State=="running" || j.State=="cancelling" {
			j.State,j.Stage,j.Error="interrupted","Прервано","Hostforge был закрыт до завершения операции"
		}
		switch j.State {
		case "complete","failed","cancelled","interrupted":
		default: return fmt.Errorf("Неизвестное состояние задания %s",ident)
		}
		a.jobs[ident]=&j
	}
	return nil
}

func ensureInstallDir(root, dest string) error {
	if err:=os.MkdirAll(filepath.Dir(dest),0700);err!=nil { return err }
	base,err:=filepath.EvalSymlinks(filepath.Dir(dest))
	if err!=nil { return err }
	resolvedRoot,err:=filepath.EvalSymlinks(root)
	if err!=nil { return err }
	rel,err:=filepath.Rel(root,filepath.Dir(dest))
	if err!=nil || !filepath.IsLocal(rel) { return errors.New("Папка установки выходит за пределы хранилища") }
	match,err:=filepath.Rel(filepath.Join(resolvedRoot,rel),base)
	if err!=nil || match!="." { return errors.New("Папка установки перенаправлена ссылкой") }
	if err:=os.Mkdir(dest,0700);err!=nil && !os.IsExist(err) { return err }
	st,err:=os.Lstat(dest)
	if err!=nil || !st.IsDir() || st.Mode()&os.ModeSymlink!=0 { return errors.New("Папка установки отсутствует или является ссылкой") }
	return nil
}

func createInitialFile(dir,name,content string) error {
	root,err:=os.OpenRoot(dir)
	if err!=nil { return err }
	defer root.Close()
	if _,exists,err:=regularSize(root,name);err!=nil { return err } else if exists { return nil }
	tmp:=".initial-"+id()
	defer root.Remove(tmp)
	f,err:=root.OpenFile(tmp,os.O_WRONLY|os.O_CREATE|os.O_EXCL,0600)
	if err!=nil { return err }
	_,err=f.WriteString(content)
	if err==nil { err=f.Sync() }
	if closeErr:=f.Close();err==nil { err=closeErr }
	if err!=nil { return err }
	if _,exists,err:=regularSize(root,name);err!=nil { return err } else if exists { return nil }
	return root.Rename(tmp,name)
}
