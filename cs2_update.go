package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
)

func cs2Binary(dir string) string {
	if runtime.GOOS=="windows" { return filepath.Join(dir,"game","bin","win64","cs2.exe") }
	return filepath.Join(dir,"game","cs2.sh")
}

func (a *App) managedCS2(s Server) bool {
	if s.Game!="cs2" || s.Version!="730" || !validID(s.ID) || (runtime.GOOS!="windows" && runtime.GOOS!="linux") { return false }
	dir:=filepath.Join(a.root,"installations",s.ID,"server")
	bin:=cs2Binary(dir)
	if filepath.Clean(s.Executable)!=bin || filepath.Clean(s.Directory)!=filepath.Dir(bin) { return false }
	resolved,err:=filepath.EvalSymlinks(dir)
	base,baseErr:=filepath.EvalSymlinks(a.root)
	if err!=nil || baseErr!=nil { return false }
	rel,err:=filepath.Rel(filepath.Join(base,"installations",s.ID,"server"),resolved)
	if err!=nil || rel!="." { return false }
	st,err:=os.Lstat(dir)
	if err!=nil || !st.IsDir() || st.Mode()&os.ModeSymlink!=0 { return false }
	st,err=os.Lstat(bin)
	return err==nil && st.Mode().IsRegular()
}

func (a *App) stageCS2API(w http.ResponseWriter,r *http.Request,s Server) {
	if r.Method!="POST" { http.Error(w,"Метод запроса не поддерживается",405);return }
	if !a.managedCS2(s) { http.Error(w,"Подготовка обновления доступна для установок CS2, созданных Hostforge",400);return }
	source:=filepath.Join(a.root,"installations",s.ID,"server")
	affected:=s
	affected.Directory,affected.BackupDirectory=source,source
	if a.shuttingDown || a.busy(s) || a.activeInstall() || a.launchConflict(affected) || a.storageConflict(affected) {
		http.Error(w,"Остановите исходный сервер и дождитесь других операций",409)
		return
	}
	var req InstallRequest
	if json.NewDecoder(http.MaxBytesReader(w,r.Body,4096)).Decode(&req)!=nil {
		http.Error(w,"Некорректные параметры обновления CS2",400)
		return
	}
	req.Game,req.Version="cs2","730"
	if err:=validateInstall(&req);err!=nil { http.Error(w,"Ошибка: "+err.Error(),400);return }
	if len(a.jobs)>=maxInstallJobs { http.Error(w,"История заданий заполнена",409);return }
	ident:=id()
	dir:=filepath.Join(a.root,"installations",ident)
	if a.launchConflict(Server{ID:ident,Directory:dir,BackupDirectory:dir}) {
		http.Error(w,"Папка новой установки занята",409)
		return
	}
	if err:=publicPortConflict(a.servers,Server{Port:req.Port});err!=nil { http.Error(w,err.Error(),409);return }
	if err:=checkPort("cs2",req.Port);err!=nil { http.Error(w,"Ошибка: "+err.Error(),409);return }
	ctx,cancel:=context.WithCancel(context.Background())
	j:=&InstallJob{ID:ident,Name:req.Name,Game:"cs2",Kind:"cs2-stage",State:"running",Stage:"Подготовка копии CS2",Directory:dir,SourceServerID:s.ID,SourceDirectory:source,cancel:cancel,request:req,persist:true}
	if err:=a.saveJob(j);err!=nil { cancel();http.Error(w,"Не удалось сохранить задание: "+err.Error(),500);return }
	if a.jobs==nil { a.jobs=make(map[string]*InstallJob) }
	a.jobs[ident]=j
	go a.runCS2Stage(ctx,j,req)
	reply(w,j)
}

func (a *App) copyCS2(ctx context.Context,j *InstallJob) error {
	if err:=ensureInstallDir(a.root,j.Directory);err!=nil { return err }
	if j.SourceDirectory=="" || !validID(j.SourceServerID) || overlap(j.SourceDirectory,j.Directory) {
		return errors.New("Неверные папки исходного сервера и копии")
	}
	a.stage(j,"Резервная копия исходной установки CS2")
	archive:=filepath.Join(a.root,"backups",j.SourceServerID,id()+".zip")
	progress:=a.progress(j)
	if err:=createBackupContext(ctx,j.SourceDirectory,archive,func(n int64,_ int){progress(n,0)});err!=nil {
		return fmt.Errorf("Копия исходной установки не создана: %w",err)
	}
	a.stage(j,"Распаковка в отдельную папку")
	if err:=restoreBackupContext(ctx,archive,filepath.Join(j.Directory,"server"),func(n int64,_ int){progress(n,0)});err!=nil {
		return fmt.Errorf("Не удалось подготовить отдельную папку: %w",err)
	}
	return ctx.Err()
}

func (a *App) runCS2Stage(ctx context.Context,j *InstallJob,req InstallRequest) {
	a.runCS2StageWith(ctx,j,req,a.installCS2)
}

func (a *App) runCS2StageWith(ctx context.Context,j *InstallJob,req InstallRequest,install func(context.Context,*InstallJob,InstallRequest,*Server)error) {
 defer j.cancel()
	s:=Server{ID:j.ID,Name:req.Name,Game:"cs2",Directory:j.Directory,Port:req.Port}
	err:=a.copyCS2(ctx,j)
	if err==nil { err=install(ctx,j,req,&s) }
	a.mu.Lock()
	defer a.mu.Unlock()
	if ctx.Err()!=nil {
		j.State,j.Stage="cancelled","Подготовка отменена; исходная установка сохранена"
	} else {
		if err==nil {
			for _,existing:=range a.servers { if existing.ID==s.ID { err=errors.New("Запись новой копии уже существует");break } }
		}
		if err==nil { err=publicPortConflict(a.servers,s) }
		if err==nil {
			a.servers=append(a.servers,s)
			err=a.save()
			if err!=nil { a.servers=a.servers[:len(a.servers)-1] }
		}
		if err!=nil { j.State,j.Error="failed","Ошибка подготовки обновления CS2: "+err.Error() } else {
			j.State,j.Stage,j.ServerID="complete","Обновлённая копия готова; исходный сервер не изменён",s.ID
		}
	}
	a.persistJob(j)
}
