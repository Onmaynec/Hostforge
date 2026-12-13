package main

import (
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const updateJournal="update.json"
const historyPrefix=".hostforge-history-"
const historyLimit=32
// Do not expose archived payloads as JARs to recursive mod scanners.
const oldJar="old.payload"
const newJar="new.payload"
const oldMeta="old.json"
const newMeta="new.json"

type updateRecord struct {
	Schema int `json:"schema"`
	Old extensionReceipt `json:"old"`
	New extensionReceipt `json:"new"`
	OldMetaSize int64 `json:"old_meta_size"`
	OldMetaHash string `json:"old_meta_hash"`
	NewMetaSize int64 `json:"new_meta_size"`
	NewMetaHash string `json:"new_meta_hash"`
	Created time.Time `json:"created"`
}
type versionChange struct {
	Mode string `json:"mode"`
	Current extensionReceipt `json:"current"`
	Target extensionPlan `json:"target"`
	History string `json:"history,omitempty"`
	HistoryCount int `json:"history_count"`
	Fingerprint string `json:"fingerprint"`
	Blockers []string `json:"blockers"`
}
func validUpdateReceipt(r extensionReceipt)bool{
	return r.Schema==1&&marketID.MatchString(r.ProjectID)&&marketID.MatchString(r.VersionID)&&validAddonName(r.File)&&r.Size>0&&r.Size<=extensionLimit&&valid512(r.SHA512)&&r.Profile!=""&&providerVersion.MatchString(r.GameVersion)&&!r.Installed.IsZero()
}
func readUpdateRecord(root *os.Root)(updateRecord,error){
	var rec updateRecord
	size,exists,err:=regularSize(root,updateJournal)
	if err!=nil||!exists||size<=0||size>32768{return rec,errors.New("Журнал обновления отсутствует или повреждён")}
	f,err:=root.Open(updateJournal);if err!=nil{return rec,err};defer f.Close()
	b,err:=io.ReadAll(io.LimitReader(f,32769));if err!=nil{return rec,err}
	if len(b)>32768||json.Unmarshal(b,&rec)!=nil||rec.Schema!=1||!validUpdateReceipt(rec.Old)||!validUpdateReceipt(rec.New)||rec.Old.ProjectID!=rec.New.ProjectID||rec.Old.VersionID==rec.New.VersionID||rec.Old.Profile!=rec.New.Profile||rec.Old.GameVersion!=rec.New.GameVersion||rec.OldMetaSize<=0||rec.OldMetaSize>16384||rec.NewMetaSize<=0||rec.NewMetaSize>16384||!valid512(rec.OldMetaHash)||!valid512(rec.NewMetaHash)||rec.Created.IsZero()|| (strings.EqualFold(rec.Old.File,rec.New.File)&&rec.Old.File!=rec.New.File){return rec,errors.New("Некорректный журнал обновления")}
	return rec,nil
}
func openHistory(root *os.Root,ident string)(*os.Root,error){
	if !validID(ident){return nil,errors.New("Недопустимый ID истории")}
	name:=historyPrefix+ident
	before,err:=root.Lstat(name);if err!=nil||!before.IsDir()||before.Mode()&os.ModeSymlink!=0{return nil,errors.New("История недоступна")}
	h,err:=root.OpenRoot(name);if err!=nil{return nil,err}
	actual,err:=h.Stat(".");if err!=nil||!os.SameFile(before,actual){h.Close();return nil,errors.New("История изменилась")}
	return h,nil
}
func listHistory(root *os.Root)([]string,error){
	f,err:=root.Open(".");if err!=nil{return nil,err};defer f.Close()
	entries,err:=f.ReadDir(addonLimit+1);if err!=nil&&err!=io.EOF{return nil,err}
	if len(entries)>addonLimit{return nil,errors.New("Превышен лимит папки дополнений")}
	var ids []string
	for _,e:=range entries{
		if !strings.HasPrefix(e.Name(),historyPrefix){continue}
		ident:=strings.TrimPrefix(e.Name(),historyPrefix)
		if !validID(ident)||!e.IsDir()||e.Type()&os.ModeSymlink!=0{return nil,errors.New("Некорректная папка истории")}
		ids=append(ids,ident)
	}
	return ids,nil
}
func sameReceipt(a,b extensionReceipt)bool{
	return a.ProjectID==b.ProjectID&&a.VersionID==b.VersionID&&a.File==b.File&&a.Size==b.Size&&strings.EqualFold(a.SHA512,b.SHA512)&&a.Profile==b.Profile&&a.GameVersion==b.GameVersion
}
func findPrevious(root *os.Root,ids []string,current extensionReceipt,wanted string)(string,updateRecord,error){
	var best updateRecord;bestID:=""
	for _,ident:=range ids{
		if wanted!=""&&wanted!=ident{continue}
		h,err:=openHistory(root,ident);if err!=nil{return "",best,err}
		rec,err:=readUpdateRecord(h);h.Close();if err!=nil{return "",best,err}
		if sameReceipt(rec.New,current)&&(bestID==""||rec.Created.After(best.Created)||(rec.Created.Equal(best.Created)&&ident>bestID)){best,bestID=rec,ident}
	}
	if bestID==""{return "",best,errors.New("Нет предыдущей версии в локальной истории")}
	h,err:=openHistory(root,bestID);if err!=nil{return "",best,err};defer h.Close()
	digest,err:=hashLockFile(h,oldJar,best.Old.Size)
	if err!=nil||!strings.EqualFold(digest,best.Old.SHA512){return "",best,errors.New("Предыдущий JAR повреждён")}
	return bestID,best,nil
}
func writeUpdateBytes(root *os.Root,name string,b []byte)error{
	h:=sha512.Sum512(b)
	return stageWrite(root,name,strings.NewReader(string(b)),int64(len(b)),hex.EncodeToString(h[:]))
}
func stageUpdate(root *os.Root,s Server,old extensionReceipt,p extensionPlan,src io.Reader)(updateRecord,error){
	var rec updateRecord
	if !validUpdateReceipt(old)||p.ProjectID!=old.ProjectID||!marketID.MatchString(p.VersionID)||p.VersionID==old.VersionID||!validAddonName(p.File)||!valid512(p.SHA512)||p.Size<=0||p.Size>extensionLimit||old.Profile!=s.MinecraftProfile||old.GameVersion!=s.Version||!receiptMatches(root,s,&old){return rec,errors.New("Исходная или целевая версия недопустима")}
	if strings.EqualFold(old.File,p.File)&&old.File!=p.File{return rec,errors.New("Изменение только регистра имени не поддерживается")}
	for _,name:=range []string{p.File,p.File+".disabled",old.File+".disabled"}{
		if name==old.File{continue}
		if _,err:=root.Lstat(name);!os.IsNotExist(err){return rec,errors.New("Целевое имя занято")}
	}
	actual,err:=readReceipt(root,old.ProjectID);if err!=nil||actual==nil||!sameReceipt(*actual,old){return rec,errors.New("Запись версии изменилась")}
	ids,err:=listHistory(root);if err!=nil||len(ids)>=historyLimit{return rec,errors.New("Лимит истории: 32 операции; сохраните историю вне папки дополнений вручную")}
	if err:=requireSpace(filepath.Join(s.Directory,addonFolder(s)),uint64(p.Size));err!=nil{return rec,err}
	if err:=root.Mkdir(packageTxn,0700);err!=nil{return rec,err}
	stage,err:=openPackageStage(root);if err!=nil{return rec,err}
	defer stage.Close()
	fail:=func(err error)(updateRecord,error){stage.Close();if e:=finishPackageStage(root);e!=nil{return rec,fmt.Errorf("%v; журнал сохранён: %w",err,e)};return rec,err}
	if err:=root.Link(old.File,filepath.Join(packageTxn,oldJar));err!=nil{return fail(err)}
	if err:=root.Link(receiptName(old.ProjectID),filepath.Join(packageTxn,oldMeta));err!=nil{return fail(err)}
	digest,err:=hashLockFile(stage,oldJar,old.Size);if err!=nil||!strings.EqualFold(digest,old.SHA512){return fail(errors.New("Исходный JAR изменился"))}
	size,exists,err:=regularSize(stage,oldMeta);if err!=nil||!exists||size<=0||size>16384{return fail(errors.New("Исходная запись недоступна"))}
	oh,err:=hashLockFile(stage,oldMeta,size);if err!=nil{return fail(err)}
	if err:=stageWrite(stage,newJar,src,p.Size,p.SHA512);err!=nil{return fail(err)}
	next:=extensionReceipt{Schema:1,ProjectID:p.ProjectID,VersionID:p.VersionID,File:p.File,Size:p.Size,SHA512:p.SHA512,Profile:s.MinecraftProfile,GameVersion:s.Version,Installed:time.Now().UTC()}
	b,err:=json.Marshal(next);if err!=nil{return fail(err)}
	if err:=writeUpdateBytes(stage,newMeta,b);err!=nil{return fail(err)}
	nh:=sha512.Sum512(b)
	rec=updateRecord{Schema:1,Old:old,New:next,OldMetaSize:size,OldMetaHash:oh,NewMetaSize:int64(len(b)),NewMetaHash:hex.EncodeToString(nh[:]),Created:time.Now().UTC()}
	j,err:=json.Marshal(rec);if err!=nil{return fail(err)}
	if err:=writeUpdateBytes(stage,updateJournal,j);err!=nil{return fail(err)}
	if _,err:=readUpdateRecord(stage);err!=nil{return fail(err)}
	return rec,nil
}
type updateLink struct{ name,stage string; size int64; hash string }
func updateLinks(rec updateRecord)([]updateLink,[]updateLink){
	name:=receiptName(rec.Old.ProjectID)
	return []updateLink{{rec.Old.File,oldJar,rec.Old.Size,rec.Old.SHA512},{name,oldMeta,rec.OldMetaSize,rec.OldMetaHash}},[]updateLink{{rec.New.File,newJar,rec.New.Size,rec.New.SHA512},{name,newMeta,rec.NewMetaSize,rec.NewMetaHash}}
}
func verifyUpdateStage(stage *os.Root,rec updateRecord)error{
	old,next:=updateLinks(rec)
	for _,l:=range append(old,next...){
		h,err:=hashLockFile(stage,l.stage,l.size);if err!=nil||!strings.EqualFold(h,l.hash){return fmt.Errorf("Повреждён файл журнала: %s",l.stage)}
	}
	return nil
}
func sameStageLink(root,stage *os.Root,l updateLink)bool{
	a,e:=root.Lstat(l.name);b,f:=stage.Lstat(l.stage)
	return e==nil&&f==nil&&a.Mode().IsRegular()&&b.Mode().IsRegular()&&os.SameFile(a,b)
}
func rollbackUpdate(root *os.Root)error{
	stage,err:=openPackageStage(root);if err!=nil{return err};defer stage.Close()
	rec,err:=readUpdateRecord(stage);if err!=nil{return err}
	if err:=verifyUpdateStage(stage,rec);err!=nil{return err}
	old,next:=updateLinks(rec)
	all:=map[string][]updateLink{}
	for _,l:=range append(old,next...){all[l.name]=append(all[l.name],l)}
	for name,links:=range all{
		_,err:=root.Lstat(name);if os.IsNotExist(err){continue};if err!=nil{return err}
		known:=false;for _,l:=range links{if sameStageLink(root,stage,l){known=true}}
		if !known{return fmt.Errorf("Чужой файл сохранён: %s",name)}
	}
	for _,l:=range next{
		if sameStageLink(root,stage,l){if err:=root.Remove(l.name);err!=nil{return err}}
	}
	for _,l:=range old{
		if sameStageLink(root,stage,l){continue}
		if err:=root.Link(filepath.Join(packageTxn,l.stage),l.name);err!=nil{return err}
	}
	stage.Close()
	return finishPackageStage(root)
}
func applyUpdate(root *os.Root,rec updateRecord)error{
	stage,err:=openPackageStage(root);if err!=nil{return err};defer stage.Close()
	fail:=func(err error)error{stage.Close();if e:=rollbackUpdate(root);e!=nil{return fmt.Errorf("%v; восстановление требуется: %w",err,e)};return fmt.Errorf("%v; предыдущая версия восстановлена",err)}
	if err:=verifyUpdateStage(stage,rec);err!=nil{return fail(err)}
	old,next:=updateLinks(rec)
	for _,l:=range old{if !sameStageLink(root,stage,l){return fail(errors.New("Исходный файл изменился"))}}
	for _,l:=range old{if !sameStageLink(root,stage,l){return fail(errors.New("Исходный файл изменился"))};if err:=root.Remove(l.name);err!=nil{return fail(err)}}
	for _,l:=range next{if err:=root.Link(filepath.Join(packageTxn,l.stage),l.name);err!=nil{return fail(err)}}
	stage.Close()
	if err:=root.Rename(packageTxn,historyPrefix+id());err!=nil{return fail(err)}
	return nil
}
func updateDependencyCheck(plans map[string]extensionPlan)[]string{
	var blockers []string
	for proj,p:=range plans{
		for _,d:=range p.Dependencies{
			switch d.Kind{
			case "optional","embedded":continue
			case "required":
				dep,ok:=plans[d.ProjectID];if !ok||(d.VersionID!=""&&d.VersionID!=dep.VersionID){blockers=append(blockers,"Не удовлетворена зависимость "+proj+" → "+d.ProjectID+" "+d.VersionID)}
			case "incompatible":blockers=append(blockers,"Заявлена несовместимость: "+proj+" → "+d.ProjectID)
			default:blockers=append(blockers,"Неизвестный тип зависимости: "+proj)
			}
		}
	}
	return blockers
}
func (a *App) packageVersionAPI(w http.ResponseWriter,r *http.Request){
	if r.Method!=http.MethodGet&&r.Method!=http.MethodPost{http.Error(w,"Метод запроса не поддерживается",405);return}
	ident:=strings.TrimSuffix(strings.TrimPrefix(r.URL.Path,"/api/servers/"),"/package-version")
	var req struct{Project string `json:"project"`;Mode string `json:"mode"`;Version string `json:"version"`;History string `json:"history"`;Fingerprint string `json:"fingerprint"`;Confirm bool `json:"confirm"`}
	if r.Method==http.MethodGet{req.Project=r.URL.Query().Get("project");req.Mode=r.URL.Query().Get("mode")}else{
		d:=json.NewDecoder(http.MaxBytesReader(w,r.Body,4096));d.DisallowUnknownFields();var extra any
		if d.Decode(&req)!=nil||d.Decode(&extra)!=io.EOF||!req.Confirm||!marketID.MatchString(req.Version)||len(req.Fingerprint)!=64{http.Error(w,"Подтвердите точный план",400);return}
	}
	if !validID(ident)||!marketID.MatchString(req.Project)||(req.Mode!="update"&&req.Mode!="rollback")||(req.History!=""&&!validID(req.History)){http.Error(w,"Недопустимый запрос",400);return}
	a.mu.Lock()
	s,ok:=a.extensionSnapshot(ident)
	if !ok||!extensionProfile(s)||!a.extensionEditable(s){a.mu.Unlock();http.Error(w,"Нужен остановленный управляемый сервер",409);return}
	root,missing,err:=openAddonRoot(s)
	if err!=nil||missing{a.mu.Unlock();http.Error(w,"Папка дополнений недоступна",409);return}
	lock,err:=buildExtensionLock(root,s)
	old,oldErr:=readReceipt(root,req.Project)
	ids,histErr:=listHistory(root)
	var history updateRecord;var historyID string
	if req.Mode=="rollback"&&old!=nil&&histErr==nil{historyID,history,histErr=findPrevious(root,ids,*old,req.History)}
	root.Close();a.mu.Unlock()
	if err!=nil||oldErr!=nil||histErr!=nil||old==nil||!lock.Complete||len(lock.Entries)>graphLimit||len(ids)>=historyLimit{msg:="Нужна полная проверенная сборка (до 32 пакетов) и свободная история";if histErr!=nil{msg=histErr.Error()};http.Error(w,msg,409);return}
	active:=false
	for _,e:=range lock.Entries{if e.ProjectID==req.Project&&e.State=="verified-enabled"{active=true}}
	if !active{http.Error(w,"Обновлять можно только проверенный включённый пакет",409);return}
	ctx,cancel:=context.WithTimeout(r.Context(),4*time.Minute);defer cancel()
	version:=req.Version
	if req.Mode=="rollback"{if version!=""&&version!=history.Old.VersionID{http.Error(w,"История изменилась",409);return};version=history.Old.VersionID}
	p,err:=fetchExtensionPlan(ctx,s,req.Project,version)
	if err!=nil{http.Error(w,err.Error(),409);return}
	if p.VersionID==old.VersionID{http.Error(w,"Эта версия уже установлена",409);return}
	if req.Mode=="rollback"&&(p.File!=history.Old.File||p.Size!=history.Old.Size||!strings.EqualFold(p.SHA512,history.Old.SHA512)){http.Error(w,"Архив не соответствует метаданным издателя",409);return}
	change:=versionChange{Mode:req.Mode,Current:*old,Target:p,History:historyID,HistoryCount:len(ids),Blockers:[]string{}}
	plans:=map[string]extensionPlan{p.ProjectID:p}
	for _,e:=range lock.Entries{
		if e.ProjectID!=p.ProjectID&&strings.EqualFold(e.File,p.File){change.Blockers=append(change.Blockers,"Имя файла уже занято: "+p.File)}
		if e.ProjectID==p.ProjectID||e.State!="verified-enabled"{continue}
		v,err:=fetchExtensionPlan(ctx,s,e.ProjectID,e.VersionID)
		if err!=nil||v.File!=e.File||v.Size!=e.Size||!strings.EqualFold(v.SHA512,e.SHA512){http.Error(w,"Не удалось проверить метаданные "+e.ProjectID,409);return}
		plans[e.ProjectID]=v
	}
	change.Blockers=append(change.Blockers,updateDependencyCheck(plans)...)
	if strings.EqualFold(old.File,p.File)&&old.File!=p.File{change.Blockers=append(change.Blockers,"Конфликт регистра имени")}
	// Only unblocked plans can be confirmed. Their fingerprint is deterministic.
	b,err:=json.Marshal(change);if err!=nil{http.Error(w,"Ошибка плана",500);return}
	sum:=sha256.Sum256(append([]byte(lock.Fingerprint),b...));change.Fingerprint=hex.EncodeToString(sum[:])
	if r.Method==http.MethodGet{reply(w,change);return}
	if change.Fingerprint!=req.Fingerprint||len(change.Blockers)>0{http.Error(w,"План изменился или заблокирован",409);return}
	var f *os.File
	if req.Mode=="update"{f,err=fetchExtensionFile(ctx,providerClient,p);if err!=nil{http.Error(w,err.Error(),502);return};defer os.Remove(f.Name());defer f.Close()}
	a.mu.Lock();defer a.mu.Unlock()
	current,ok:=a.extensionSnapshot(ident)
	if !ok||current.Directory!=s.Directory||current.Version!=s.Version||current.MinecraftProfile!=s.MinecraftProfile||!a.extensionEditable(current)||ctx.Err()!=nil{http.Error(w,"Сервер изменился или занят",409);return}
	root,missing,err=openAddonRoot(current);if err!=nil||missing{http.Error(w,"Папка дополнений недоступна",409);return};defer root.Close()
	now,err:=buildExtensionLock(root,current)
	if err!=nil||now.Fingerprint!=lock.Fingerprint{http.Error(w,"Состав сборки изменился",409);return}
	finalIDs,err:=listHistory(root);if err!=nil||len(finalIDs)!=len(ids){http.Error(w,"История изменилась",409);return}
	if req.Mode=="rollback"{
		h,err:=openHistory(root,historyID);if err!=nil{http.Error(w,err.Error(),409);return};defer h.Close()
		f,err=h.Open(oldJar);if err!=nil{http.Error(w,err.Error(),409);return};defer f.Close()
	}
	rec,err:=stageUpdate(root,current,*old,p,f);if err!=nil{http.Error(w,err.Error(),409);return}
	if err:=applyUpdate(root,rec);err!=nil{http.Error(w,err.Error(),409);return}
	reply(w,change)
}
