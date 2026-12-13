package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const graphLimit=32
const graphDepth=12
const graphBytes int64=256<<20

type graphNode struct {
	extensionPlan
	Installed bool `json:"installed"`
}
type dependencyGraph struct {
	Profile string `json:"profile"`
	GameVersion string `json:"game_version"`
	Nodes []graphNode `json:"nodes"`
	Blockers []string `json:"blockers"`
	DownloadBytes int64 `json:"download_bytes"`
	Fingerprint string `json:"fingerprint"`
}
type graphFetch func(context.Context,Server,string,string)(extensionPlan,error)
type installedVersion struct { Version,File,SHA512 string; Size int64; Enabled bool }

func resolveGraph(ctx context.Context,s Server,project,version string,installed map[string]installedVersion,fetch graphFetch)(dependencyGraph,error){
	g:=dependencyGraph{Profile:s.MinecraftProfile,GameVersion:s.Version,Nodes:[]graphNode{},Blockers:[]string{}}
	if !extensionProfile(s)||!marketID.MatchString(project)||(version!=""&&!marketID.MatchString(version)){return g,errors.New("Недопустимый проект или профиль")}
	visiting:=map[string]bool{}
	selected:=map[string]string{}
	files:=map[string]string{}
	var total int64
	var visit func(string,string,int)error
	visit=func(proj,ver string,depth int)error{
		if err:=ctx.Err();err!=nil{return err}
		if !marketID.MatchString(proj)||(ver!=""&&!marketID.MatchString(ver)){return errors.New("Зависимость не содержит поддерживаемого ID проекта")}
		if depth>graphDepth{return errors.New("Превышена глубина зависимостей")}
		if visiting[proj]{return fmt.Errorf("Циклическая зависимость: %s",proj)}
		if chosen,ok:=selected[proj];ok{
			if ver!=""&&ver!=chosen{return fmt.Errorf("Несовместимые требования версий: %s",proj)}
			return nil
		}
		if len(selected)>=graphLimit{return errors.New("Превышен лимит 32 проектов")}
		local,exists:=installed[proj]
		if exists {
			if !local.Enabled{return fmt.Errorf("Установленный проект отключён или не проверен: %s",proj)}
			if ver!=""&&ver!=local.Version{return fmt.Errorf("Установленная версия конфликтует: %s",proj)}
			ver=local.Version
		}
		p,err:=fetch(ctx,s,proj,ver);if err!=nil{return err}
		if p.ProjectID!=proj||!marketID.MatchString(p.VersionID)||(ver!=""&&ver!=p.VersionID)||!validAddonName(p.File)||!valid512(p.SHA512)||p.Size<=0||p.Size>extensionLimit{return errors.New("Недопустимые метаданные узла")}
		if exists&&(local.Version!=p.VersionID||local.File!=p.File||local.Size!=p.Size||!strings.EqualFold(local.SHA512,p.SHA512)){return fmt.Errorf("Локальная запись не соответствует версии издателя: %s",proj)}
		key:=strings.ToLower(p.File)
		if other,ok:=files[key];ok&&other!=proj{return fmt.Errorf("Конфликт имён JAR: %s",p.File)}
		files[key]=proj
		selected[proj]=p.VersionID
		visiting[proj]=true
		defer delete(visiting,proj)
		if !exists { if p.Size>graphBytes-total{return errors.New("Превышен лимит загрузки 256 МиБ")};total+=p.Size }
		for _,d:=range p.Dependencies{
			switch d.Kind{
			case "optional","embedded":continue
			case "required":
				if err:=visit(d.ProjectID,d.VersionID,depth+1);err!=nil{return err}
			case "incompatible":g.Blockers=append(g.Blockers,"Заявлена несовместимость: "+proj+" → "+d.ProjectID+" "+d.VersionID)
			default:return errors.New("Неизвестный тип зависимости")
			}
		}
		g.Nodes=append(g.Nodes,graphNode{extensionPlan:p,Installed:exists})
		return nil
	}
	err:=visit(project,version,0)
	g.DownloadBytes=total
	if err!=nil{return g,err}
	return g,nil
}

func (a *App) dependencyAPI(w http.ResponseWriter,r *http.Request){
	if r.Method!=http.MethodGet&&r.Method!=http.MethodPost{http.Error(w,"Метод запроса не поддерживается",405);return}
	ident:=strings.TrimSuffix(strings.TrimPrefix(r.URL.Path,"/api/servers/"),"/dependency-plan")
	if !validID(ident){http.Error(w,"Сервер не найден",404);return}
	var req struct{Project string `json:"project"`; Version string `json:"version"`; Fingerprint string `json:"fingerprint"`; Confirm bool `json:"confirm"`}
	if r.Method==http.MethodGet{req.Project=r.URL.Query().Get("project");req.Version=r.URL.Query().Get("version")}else{
		d:=json.NewDecoder(http.MaxBytesReader(w,r.Body,4096));d.DisallowUnknownFields();var extra any
		if d.Decode(&req)!=nil||d.Decode(&extra)!=io.EOF||!req.Confirm||!marketID.MatchString(req.Version)||len(req.Fingerprint)!=64{http.Error(w,"Подтвердите точный план установки",400);return}
	}
	a.mu.Lock()
	s,ok:=a.extensionSnapshot(ident)
	if !ok||!extensionProfile(s)||!a.extensionEditable(s){a.mu.Unlock();http.Error(w,"Нужен остановленный Paper/Fabric с известной версией",409);return}
	root,missing,err:=openAddonRoot(s)
	if err!=nil||missing{a.mu.Unlock();http.Error(w,"Папка дополнений недоступна",409);return}
	lock,err:=buildExtensionLock(root,s)
	root.Close();a.mu.Unlock()
	if err!=nil{http.Error(w,err.Error(),409);return}
	installed:=map[string]installedVersion{}
	for _,entry:=range lock.Entries{
		if entry.ProjectID!="" { installed[entry.ProjectID]=installedVersion{Version:entry.VersionID,File:entry.File,SHA512:entry.SHA512,Size:entry.Size,Enabled:entry.State=="verified-enabled"} }
	}
	ctx,cancel:=context.WithTimeout(r.Context(),4*time.Minute);defer cancel()
	g,err:=resolveGraph(ctx,s,req.Project,req.Version,installed,fetchExtensionPlan)
	if err!=nil{http.Error(w,err.Error(),409);return}
	a.mu.Lock()
	current,ok:=a.extensionSnapshot(ident)
	if !ok||current.Directory!=s.Directory||current.Version!=s.Version||current.MinecraftProfile!=s.MinecraftProfile||!a.extensionEditable(current){a.mu.Unlock();http.Error(w,"Сервер изменился",409);return}
	root,missing,err=openAddonRoot(current)
	if err!=nil||missing{a.mu.Unlock();http.Error(w,"Папка дополнений недоступна",409);return}
	now,err:=buildExtensionLock(root,current)
	root.Close()
	a.mu.Unlock()
	if err!=nil||lock.Fingerprint!=now.Fingerprint{http.Error(w,"Состав сборки изменился; повторите анализ",409);return}
	occupied:=map[string]bool{}
	for _,e:=range now.Entries{occupied[strings.ToLower(e.File)]=true}
	for _,node:=range g.Nodes{if !node.Installed&&occupied[strings.ToLower(node.File)]{g.Blockers=append(g.Blockers,"Имя файла уже занято: "+node.File)}}
	if !now.Complete{g.Blockers=append(g.Blockers,"Сборка содержит непроверенные или внешние дополнения; совместимость не подтверждена")}
	data,err:=json.Marshal(g)
	if err!=nil{http.Error(w,"Ошибка плана",500);return}
	sum:=sha256.Sum256(append([]byte(now.Fingerprint),data...))
	g.Fingerprint=hex.EncodeToString(sum[:])
	if r.Method==http.MethodGet{reply(w,g);return}
	if len(g.Blockers)>0||g.Fingerprint!=req.Fingerprint||g.DownloadBytes==0{http.Error(w,"План изменился, заблокирован или уже установлен",409);return}
	staged:=map[string]*os.File{}
	defer func(){for _,f:=range staged{f.Close();os.Remove(f.Name())}}()
	for _,node:=range g.Nodes{
		if node.Installed{continue}
		f,err:=fetchExtensionFile(ctx,providerClient,node.extensionPlan)
		if err!=nil{http.Error(w,err.Error(),502);return}
		staged[node.ProjectID]=f
	}
	a.mu.Lock();defer a.mu.Unlock()
	current,ok=a.extensionSnapshot(ident)
	if !ok||current.Directory!=s.Directory||current.Version!=s.Version||current.MinecraftProfile!=s.MinecraftProfile||!a.extensionEditable(current)||ctx.Err()!=nil{http.Error(w,"Сервер изменился или занят",409);return}
	root,missing,err=openAddonRoot(current)
	if err!=nil||missing{http.Error(w,"Папка дополнений недоступна",409);return}
	defer root.Close()
	final,err:=buildExtensionLock(root,current)
	if err!=nil||final.Fingerprint!=now.Fingerprint{http.Error(w,"Состав сборки изменился",409);return}
	if err:=commitPackages(root,current,g,staged);err!=nil{http.Error(w,err.Error(),409);return}
	reply(w,g)
}
