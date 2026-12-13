package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

func allowedJar(name string) bool {
	if name=="server.jar" { return true }
	return strings.HasPrefix(name,"server-") && strings.HasSuffix(name,".jar") && validSHA1(strings.TrimSuffix(strings.TrimPrefix(name,"server-"),".jar"))
}

func jarIndex(args []string) int {
	index:=-1
	for i,arg:=range args {
		if arg=="-jar" {
			if index>=0 || i+1>=len(args) || !allowedJar(args[i+1]) { return -1 }
			index=i+1
		}
	}
	return index
}

func jarName(args []string) string {
	if i:=jarIndex(args);i>=0 { return args[i] }
	return ""
}

func (a *App) managedMinecraft(s Server) bool {
	if s.Game!="minecraft" || (s.MinecraftProfile!="" && s.MinecraftProfile!="vanilla") || s.Version=="" || !validID(s.ID) || jarIndex(s.Args)<0 { return false }
	expected:=filepath.Join(a.root,"installations",s.ID)
	if filepath.Clean(s.Directory)!=expected { return false }
	st,err:=os.Lstat(expected)
	if err!=nil || !st.IsDir() || st.Mode()&os.ModeSymlink!=0 { return false }
	resolved,err:=filepath.EvalSymlinks(expected)
	return err==nil && containsPath(a.root,resolved)
}

func (a *App) updateAPI(w http.ResponseWriter,r *http.Request,i int,action string) {
	s:=a.servers[i]
	if r.Method!="POST" {
		http.Error(w,"Метод запроса не поддерживается",405)
		return
	}
	if !a.managedMinecraft(s) {
		http.Error(w,"Обновление доступно только для установленного Hostforge сервера Minecraft с исходной структурой запуска",400)
		return
	}
	if a.shuttingDown || a.busy(s) || a.activeInstall() || a.launchConflict(s) || a.storageConflict(s) {
		http.Error(w,"Остановите сервер и дождитесь завершения других операций",409)
		return
	}
	var req struct {
		Version string `json:"version"`
		Consent bool `json:"consent"`
	}
	if json.NewDecoder(http.MaxBytesReader(w,r.Body,4096)).Decode(&req)!=nil || !req.Consent {
		http.Error(w,"Подтвердите риск несовместимости мира с другой версией Minecraft",400)
		return
	}
	if action=="rollback" {
		if err:=a.rollbackJar(i);err!=nil { http.Error(w,"Ошибка отката: "+err.Error(),409);return }
		reply(w,a.servers[i])
		return
	}
	req.Version=strings.TrimSpace(req.Version)
	if req.Version=="" || len(req.Version)>64 || req.Version==s.Version {
		http.Error(w,"Выберите другую версию Minecraft",400)
		return
	}
	if len(a.jobs)>=maxInstallJobs {
		http.Error(w,"История заданий заполнена; уберите завершённые записи",409)
		return
	}
	ctx,cancel:=context.WithCancel(context.Background())
	install:=InstallRequest{Name:s.Name,Game:s.Game,Version:req.Version,Tool:s.Executable,Port:s.Port,Memory:2048,Consent:true}
	if install.Port==0 { install.Port=25565 }
	job:=&InstallJob{ID:id(),Name:s.Name,Game:s.Game,Kind:"update",State:"running",Stage:"Подготовка обновления",Directory:s.Directory,ServerID:s.ID,request:install,persist:true,cancel:cancel}
	if err:=a.saveJob(job);err!=nil { cancel();http.Error(w,"Не удалось сохранить задание: "+err.Error(),500);return }
	if a.jobs==nil { a.jobs=make(map[string]*InstallJob) }
	a.jobs[job.ID]=job
	go a.runUpdate(ctx,job,s,req.Version)
	reply(w,job)
}

func (a *App) rollbackJar(i int) error {
	s:=a.servers[i]
	if !allowedJar(s.PreviousJar) || s.PreviousJar==jarName(s.Args) || s.PreviousVersion=="" {
		return errors.New("Нет предыдущего JAR для отката")
	}
	root,err:=os.OpenRoot(s.Directory)
	if err!=nil { return err }
	defer root.Close()
	size,exists,err:=regularSize(root,s.PreviousJar)
	if err!=nil || !exists {
		return errors.New("Предыдущий JAR не найден или является ссылкой")
	}
	if s.PreviousJar!="server.jar" {
		hash:=strings.TrimSuffix(strings.TrimPrefix(s.PreviousJar,"server-"),".jar")
		if err:=verifyJar(root,s.PreviousJar,artifact{Size:size,SHA1:hash});err!=nil { return err }
	}
	next:=switchJar(s,s.PreviousJar,s.PreviousVersion)
	a.servers[i]=next
	if err:=a.save();err!=nil { a.servers[i]=s;return err }
	return nil
}

func switchJar(s Server,jar,version string) Server {
	next:=s
	next.Args=append([]string(nil),s.Args...)
	next.PreviousJar,next.PreviousVersion=jarName(s.Args),s.Version
	next.Args[jarIndex(s.Args)]=jar
	next.Version=version
	return next
}

func (a *App) prepareUpdate(ctx context.Context,j *InstallJob,s Server,wanted string) (string,string,error) {
	return a.prepareUpdateWith(ctx,j,s,wanted,minecraftDetails,checkJava,installClient)
}

func (a *App) prepareUpdateWith(ctx context.Context,j *InstallJob,s Server,wanted string,
	resolve func(context.Context,string)(string,versionDetails,error),
	java func(context.Context,string,string,versionDetails)(string,error),
	client *http.Client) (string,string,error) {
	a.stage(j,"Получение сведений о новой версии")
	version,details,err:=resolve(ctx,wanted)
	if err!=nil { return "","",err }
	if version==s.Version { return "","",errors.New("Уже установлена выбранная версия") }
	jar:="server-"+strings.ToLower(details.Downloads.Server.SHA1)+".jar"
	if jar==jarName(s.Args) { return "","",errors.New("Выбранная версия использует текущий JAR") }
	if err:=a.pinVersion(j,version);err!=nil { return "","",err }
	a.stage(j,"Проверка Java")
	if _,err:=java(ctx,s.Executable,version,details);err!=nil { return "","",err }
	root,err:=os.OpenRoot(s.Directory)
	if err!=nil { return "","",err }
	_,exists,err:=regularSize(root,jarName(s.Args))
	root.Close()
	if err!=nil || !exists { return "","",errors.New("Текущий JAR отсутствует или является ссылкой") }
	a.stage(j,"Резервная копия перед обновлением")
	backup:=filepath.Join(a.root,"backups",s.ID,id()+".zip")
	if err:=createBackupContext(ctx,s.Directory,backup,func(n int64,_ int){a.progress(j)(n,0)});err!=nil {
		return "","",fmt.Errorf("Резервная копия не создана, версия не изменена: %w",err)
	}
	if err:=ctx.Err();err!=nil { return "","",err }
	a.stage(j,"Загрузка и проверка нового JAR")
	if err:=resumableDownload(ctx,client,details.Downloads.Server,filepath.Join(s.Directory,jar),a.progress(j));err!=nil { return "","",err }
	return jar,version,nil
}

func (a *App) runUpdate(ctx context.Context,j *InstallJob,s Server,wanted string) {
	defer j.cancel()
	jar,version,err:=a.prepareUpdate(ctx,j,s,wanted)
	a.mu.Lock()
	defer a.mu.Unlock()
	if ctx.Err()!=nil {
		j.State,j.Stage="cancelled","Обновление отменено; версия не изменена"
		a.persistJob(j)
		return
	}
	if err==nil {
		j.TargetJar=jar
		err=a.saveJob(j)
	}
	if err==nil { err=a.commitUpdate(s,jar,version) }
	if err!=nil {
		j.State,j.Error="failed","Ошибка обновления: "+err.Error()
	} else {
		j.State,j.Stage="complete","Обновление завершено"
	}
	a.persistJob(j)
}

func (a *App) commitUpdate(s Server,jar,version string) error {
	for i,current:=range a.servers {
		if current.ID!=s.ID { continue }
		if current.Version!=s.Version || jarName(current.Args)!=jarName(s.Args) {
			return errors.New("Параметры запуска изменились")
		}
		a.servers[i]=switchJar(current,jar,version)
		if err:=a.save();err!=nil { a.servers[i]=current;return err }
		return nil
	}
	return errors.New("Запись сервера не найдена")
}
