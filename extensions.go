package main

import (
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const extensionLimit int64=64<<20
var marketID=regexp.MustCompile(`^[A-Za-z0-9]{1,32}$`)

type extensionDependency struct {
	ProjectID string `json:"project_id"`
	VersionID string `json:"version_id"`
	Kind string `json:"dependency_type"`
	FileName string `json:"file_name"`
}
type extensionFile struct {
	Name string `json:"filename"`
	URL string `json:"url"`
	Size int64 `json:"size"`
	Primary bool `json:"primary"`
	Hashes map[string]string `json:"hashes"`
}
type extensionVersion struct {
	ID string `json:"id"`
	ProjectID string `json:"project_id"`
	Number string `json:"version_number"`
	Type string `json:"version_type"`
	Loaders []string `json:"loaders"`
	GameVersions []string `json:"game_versions"`
	Files []extensionFile `json:"files"`
	Dependencies []extensionDependency `json:"dependencies"`
	Published time.Time `json:"date_published"`
}
type extensionPlan struct {
	ProjectID string `json:"project_id"`
	VersionID string `json:"version_id"`
	Number string `json:"number"`
	File string `json:"file"`
	Size int64 `json:"size"`
	SHA512 string `json:"sha512"`
	Dependencies []extensionDependency `json:"dependencies"`
	Blockers []string `json:"blockers"`
	Source string `json:"-"`
}
type extensionReceipt struct {
	Schema int `json:"schema"`
	ProjectID string `json:"project_id"`
	VersionID string `json:"version_id"`
	File string `json:"file"`
	Size int64 `json:"size"`
	SHA512 string `json:"sha512"`
	Profile string `json:"profile"`
	GameVersion string `json:"game_version"`
	Installed time.Time `json:"installed_at"`
}
func valid512(s string)bool{ b,e:=hex.DecodeString(s);return e==nil&&len(b)==sha512.Size }
func receiptName(project string)string{return ".hostforge-"+project+".json"}
func extensionProfile(s Server)bool{return addonFolder(s)!="" && providerVersion.MatchString(s.Version)&&s.Version!="latest"}
func planVersion(s Server,project string,v extensionVersion)(extensionPlan,error){
	p:=extensionPlan{ProjectID:project,VersionID:v.ID,Number:v.Number,Dependencies:v.Dependencies,Blockers:[]string{}}
	if !marketID.MatchString(project)||!marketID.MatchString(v.ID)||v.ProjectID!=project||v.Type!="release"||!slices.Contains(v.Loaders,s.MinecraftProfile)||!slices.Contains(v.GameVersions,s.Version)||len(v.Dependencies)>64 {
		return p,errors.New("Версия не соответствует выбранному серверу")
	}
	var files []extensionFile
	for _,f:=range v.Files { if f.Primary { files=append(files,f) } }
	if len(files)!=1 { return p,errors.New("Не удалось однозначно определить основной файл") }
	f:=files[0];u,err:=url.Parse(f.URL)
	if err!=nil||!providerURL(u)||u.Hostname()!="cdn.modrinth.com"||!validAddonName(f.Name)||!valid512(f.Hashes["sha512"])||f.Size<=0||f.Size>extensionLimit {
		return p,errors.New("Некорректный файл дополнения")
	}
	p.File,p.Size,p.SHA512,p.Source=f.Name,f.Size,strings.ToLower(f.Hashes["sha512"]),f.URL
	return p,nil
}
func fetchExtensionPlan(ctx context.Context,s Server,project,version string)(extensionPlan,error){
	if !extensionProfile(s)||!marketID.MatchString(project)||(version!=""&&!marketID.MatchString(version)){return extensionPlan{},errors.New("Нужны Paper/Fabric и точная версия установленной игры")}
	var info struct { ID string `json:"id"`; Type string `json:"project_type"`; ServerSide string `json:"server_side"` }
	if err:=providerJSON(ctx,providerClient,"https://api.modrinth.com/v2/project/"+project,&info);err!=nil{return extensionPlan{},err}
	// Modrinth v2 may classify plugins as mods; loader filter is authoritative.
	if info.ID!=project||(info.Type!="mod"&&info.Type!="plugin")||(info.ServerSide!="required"&&info.ServerSide!="optional"){return extensionPlan{},errors.New("Проект не заявлен для сервера")}
	if version!="" {
		var v extensionVersion
		if err:=providerJSON(ctx,providerClient,"https://api.modrinth.com/v2/version/"+version,&v);err!=nil{return extensionPlan{},err}
		if v.ID!=version{return extensionPlan{},errors.New("Идентификатор версии не совпадает")}
		return planVersion(s,project,v)
	}
	loaders,_:=json.Marshal([]string{s.MinecraftProfile});games,_:=json.Marshal([]string{s.Version})
	q:=url.Values{"loaders":{string(loaders)},"game_versions":{string(games)},"include_changelog":{"false"}}
	var versions []extensionVersion
	if err:=providerJSON(ctx,providerClient,"https://api.modrinth.com/v2/project/"+project+"/version?"+q.Encode(),&versions);err!=nil{return extensionPlan{},err}
	var best extensionPlan;var published time.Time
	for _,v:=range versions {p,e:=planVersion(s,project,v);if e==nil&&(best.VersionID==""||v.Published.After(published)){best,published=p,v.Published}}
	if best.VersionID==""{return best,errors.New("Нет подходящей стабильной версии с SHA-512")}
	return best,nil
}
func readReceipt(root *os.Root,project string)(*extensionReceipt,error){
	if !marketID.MatchString(project){return nil,errors.New("Недопустимый ID проекта")}
	size,exists,err:=regularSize(root,receiptName(project))
	if err!=nil||!exists{return nil,err}
	if size>16384{return nil,errors.New("Слишком большая запись дополнения")}
	f,err:=root.Open(receiptName(project));if err!=nil{return nil,err};defer f.Close()
	b,err:=io.ReadAll(io.LimitReader(f,16385));if err!=nil{return nil,err}
	var rec extensionReceipt
	if len(b)>16384||json.Unmarshal(b,&rec)!=nil||rec.Schema!=1||rec.ProjectID!=project||!marketID.MatchString(rec.VersionID)||!validAddonName(rec.File)||rec.Size<=0||rec.Size>extensionLimit||!valid512(rec.SHA512)||rec.Installed.IsZero(){return nil,errors.New("Повреждённая запись дополнения")}
	return &rec,nil
}
func receiptMatches(root *os.Root,s Server,rec *extensionReceipt)bool{
	if rec==nil||rec.Profile!=s.MinecraftProfile||rec.GameVersion!=s.Version{return false}
	size,exists,err:=regularSize(root,rec.File);if err!=nil||!exists||size!=rec.Size{return false}
	f,err:=root.Open(rec.File);if err!=nil{return false};defer f.Close()
	h:=sha512.New();n,err:=io.Copy(h,io.LimitReader(f,rec.Size+1))
	return err==nil&&n==rec.Size&&strings.EqualFold(hex.EncodeToString(h.Sum(nil)),rec.SHA512)
}
func extensionBlockers(root *os.Root,s Server,p extensionPlan)[]string{
	out:=[]string{}
	if rec,err:=readReceipt(root,p.ProjectID);err!=nil||rec!=nil{out=append(out,"Проект уже зарегистрирован или запись повреждена; обновление пока недоступно")}
	inv:=addonInventory{}
	if err:=inventoryAddons(root,&inv);err!=nil{return append(out,err.Error())}
	if len(inv.Entries)+inv.Skipped>=addonLimit-2{out=append(out,"Достигнут лимит папки дополнений")}
	for _,e:=range inv.Entries{if strings.EqualFold(e.Name,p.File){out=append(out,"Имя JAR уже занято");break}}
	for _,name:=range []string{p.File,p.File+".disabled",receiptName(p.ProjectID)}{if _,err:=root.Lstat(name);!os.IsNotExist(err){out=append(out,"Целевой файл или запись уже существует");break}}
	var remaining int64=256<<20
	for _,d:=range p.Dependencies{
		switch d.Kind{
		case "optional","embedded":continue
		case "required":
			rec,err:=readReceipt(root,d.ProjectID)
			if err!=nil||rec==nil||(d.VersionID!=""&&rec.VersionID!=d.VersionID){out=append(out,"Требуется проверенное включённое дополнение: "+d.ProjectID+" "+d.VersionID+" "+d.FileName);continue}
			if rec.Size>remaining{out=append(out,"Превышен лимит проверки зависимостей (256 МиБ)");continue}
			remaining-=rec.Size
			if !receiptMatches(root,s,rec){out=append(out,"Зависимость отключена или изменилась: "+d.ProjectID)}
		case "incompatible":
			// Cannot certify absence of untracked or renamed mods.
			out=append(out,"Заявлена несовместимость: "+d.ProjectID+" "+d.VersionID+"; автоматическая установка заблокирована")
		default:out=append(out,"Неизвестный тип зависимости")
		}
	}
	return out
}
// Download into an isolated temporary file outside the server directory.
// No global application lock is held during network I/O.
func fetchExtensionFile(ctx context.Context,client *http.Client,p extensionPlan)(*os.File,error){
	resp,err:=providerGET(ctx,client,p.Source);if err!=nil{return nil,err};defer resp.Body.Close()
	if p.Size<=0||p.Size>extensionLimit||!valid512(p.SHA512)||(resp.ContentLength>=0&&resp.ContentLength!=p.Size){return nil,errors.New("Некорректный размер или SHA-512")}
	f,err:=os.CreateTemp("","hostforge-extension-*");if err!=nil{return nil,err}
	ok:=false;defer func(){if !ok{f.Close();os.Remove(f.Name())}}()
	h:=sha512.New();n,err:=io.Copy(io.MultiWriter(f,h),io.LimitReader(resp.Body,p.Size+1))
	if err!=nil{return nil,err}
	if n!=p.Size||!strings.EqualFold(hex.EncodeToString(h.Sum(nil)),p.SHA512){return nil,errors.New("Размер или SHA-512 дополнения не совпадает")}
	if err:=ctx.Err();err!=nil{return nil,err}
	if _,err:=f.Seek(0,io.SeekStart);err!=nil{return nil,err}
	ok=true;return f,nil
}
func publishExtension(root *os.Root,s Server,p extensionPlan,src io.Reader)error{
	if !extensionProfile(s)||!marketID.MatchString(p.ProjectID)||!marketID.MatchString(p.VersionID)||!validAddonName(p.File)||!valid512(p.SHA512)||p.Size<=0||p.Size>extensionLimit{return errors.New("Недопустимый план установки")}
	if blockers:=extensionBlockers(root,s,p);len(blockers)>0{return errors.New(strings.Join(blockers,"; "))}
	if err:=requireSpace(filepath.Join(s.Directory,addonFolder(s)),uint64(p.Size));err!=nil{return err}
	tmp:=".extension-"+id()+".part"
	f,err:=root.OpenFile(tmp,os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600);if err!=nil{return err}
	defer root.Remove(tmp)
	h:=sha512.New();n,err:=io.Copy(io.MultiWriter(f,h),io.LimitReader(src,p.Size+1))
	if err==nil&& (n!=p.Size||!strings.EqualFold(hex.EncodeToString(h.Sum(nil)),p.SHA512)){err=errors.New("Файл изменился перед публикацией")}
	if err==nil{err=f.Sync()};if closeErr:=f.Close();err==nil{err=closeErr};if err!=nil{return err}
	rec:=extensionReceipt{Schema:1,ProjectID:p.ProjectID,VersionID:p.VersionID,File:p.File,Size:p.Size,SHA512:p.SHA512,Profile:s.MinecraftProfile,GameVersion:s.Version,Installed:time.Now().UTC()}
	b,err:=json.Marshal(rec);if err!=nil{return err}
	meta:=tmp+".json";mf,err:=root.OpenFile(meta,os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600);if err!=nil{return err};defer root.Remove(meta)
	if _,err=mf.Write(b);err==nil{err=mf.Sync()};if closeErr:=mf.Close();err==nil{err=closeErr};if err!=nil{return err}
	// Publish the receipt first. If interrupted, the missing JAR is not
	// considered installed and the reserved project needs manual recovery.
	if err:=root.Link(meta,receiptName(p.ProjectID));err!=nil{return err}
	if err:=root.Link(tmp,p.File);err!=nil{return fmt.Errorf("JAR не опубликован; сохранена запись для ручной проверки: %w",err)}
	return nil
}
func (a *App) extensionSnapshot(ident string)(Server,bool){
	for _,s:=range a.servers{if s.ID==ident{return s,true}}
	return Server{},false
}
func (a *App) extensionEditable(s Server)bool{
	affected:=s;affected.BackupDirectory=s.Directory
	return !a.shuttingDown&&!a.busy(s)&&!a.launchConflict(affected)&&!a.storageConflict(affected)
}
func (a *App) extensionAPI(w http.ResponseWriter,r *http.Request){
	if r.Method!=http.MethodGet&&r.Method!=http.MethodPost{http.Error(w,"Метод запроса не поддерживается",405);return}
	ident:=strings.TrimSuffix(strings.TrimPrefix(r.URL.Path,"/api/servers/"),"/market-extension")
	if !validID(ident){http.Error(w,"Сервер не найден",404);return}
	var req struct{Project string `json:"project"`;Version string `json:"version"`;SHA512 string `json:"sha512"`;Confirm bool `json:"confirm"`}
	if r.Method==http.MethodGet{req.Project=r.URL.Query().Get("project");req.Version=r.URL.Query().Get("version")}else{
		d:=json.NewDecoder(http.MaxBytesReader(w,r.Body,4096));d.DisallowUnknownFields();var extra any
		if d.Decode(&req)!=nil||d.Decode(&extra)!=io.EOF||!req.Confirm||!valid512(req.SHA512)||!marketID.MatchString(req.Version){http.Error(w,"Подтвердите выбранную версию и SHA-512",400);return}
	}
	a.mu.Lock();s,found:=a.extensionSnapshot(ident);editable:=found&&a.extensionEditable(s);a.mu.Unlock()
	if !found||!extensionProfile(s){http.Error(w,"Нужен сервер Paper/Fabric с известной версией",400);return}
	if r.Method==http.MethodPost&&!editable{http.Error(w,"Остановите затронутые серверы",409);return}
	ctx,cancel:=context.WithTimeout(r.Context(),2*time.Minute);defer cancel()
	p,err:=fetchExtensionPlan(ctx,s,req.Project,req.Version);if err!=nil{http.Error(w,err.Error(),400);return}
	a.mu.Lock()
	current,ok:=a.extensionSnapshot(ident)
	if !ok||current.Directory!=s.Directory||current.MinecraftProfile!=s.MinecraftProfile||current.Version!=s.Version{a.mu.Unlock();http.Error(w,"Сервер изменился",409);return}
	root,missing,err:=openAddonRoot(current)
	if err!=nil||missing{a.mu.Unlock();http.Error(w,"Папка дополнений недоступна",409);return}
	p.Blockers=extensionBlockers(root,current,p)
	root.Close()
	if !a.extensionEditable(current){p.Blockers=append(p.Blockers,"Сервер занят")}
	a.mu.Unlock()
	if r.Method==http.MethodGet{reply(w,p);return}
	if len(p.Blockers)>0||!strings.EqualFold(p.SHA512,req.SHA512){http.Error(w,"План изменился или содержит блокировки",409);return}
	f,err:=fetchExtensionFile(ctx,providerClient,p);if err!=nil{http.Error(w,err.Error(),502);return};defer os.Remove(f.Name());defer f.Close()
	a.mu.Lock();defer a.mu.Unlock()
	current,ok=a.extensionSnapshot(ident)
	if !ok||current.Directory!=s.Directory||current.MinecraftProfile!=s.MinecraftProfile||current.Version!=s.Version||!a.extensionEditable(current)||ctx.Err()!=nil{http.Error(w,"Сервер изменился или занят; файл не установлен",409);return}
	root,missing,err=openAddonRoot(current);if err!=nil||missing{http.Error(w,"Папка дополнений недоступна",409);return};defer root.Close()
	if err:=publishExtension(root,current,p,f);err!=nil{http.Error(w,err.Error(),409);return}
	reply(w,p)
}
