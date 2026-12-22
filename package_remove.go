package main

import (
 "context"
 "crypto/sha256"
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

const removalJournal = "remove.json"
const removedJar = "removed.payload"
const removedMeta = "removed.json"

type removalRecord struct {
 Schema int `json:"schema"`
 Original extensionReceipt `json:"original"`
 MetadataSize int64 `json:"metadata_size"`
 MetadataHash string `json:"metadata_hash"`
 Created time.Time `json:"created"`
}
type removalPlan struct {
 Project string `json:"project"`
 Current extensionReceipt `json:"current"`
 Fingerprint string `json:"fingerprint"`
 Blockers []string `json:"blockers"`
 HistoryCount int `json:"history_count"`
}

// Never remove a package while another enabled package requires it. A plan is
// deliberately unavailable if publisher metadata cannot be verified.
func removalDependencyBlockers(plans map[string]extensionPlan, removed string) []string {
 remaining:=make(map[string]extensionPlan,len(plans))
 for key,p:=range plans {if key!=removed {remaining[key]=p}}
 return updateDependencyCheck(remaining)
}
func readRemovalRecord(stage *os.Root)(removalRecord,error){
 var rec removalRecord
 size,exists,err:=regularSize(stage,removalJournal)
 if err!=nil||!exists||size<=0||size>32768{return rec,errors.New("Журнал удаления отсутствует или повреждён")}
 f,err:=stage.Open(removalJournal);if err!=nil{return rec,err};defer f.Close()
 b,err:=io.ReadAll(io.LimitReader(f,32769));if err!=nil{return rec,err}
 if len(b)>32768||json.Unmarshal(b,&rec)!=nil||rec.Schema!=1||!validUpdateReceipt(rec.Original)||rec.MetadataSize<=0||rec.MetadataSize>16384||!valid512(rec.MetadataHash)||rec.Created.IsZero(){return rec,errors.New("Некорректный журнал удаления")}
 return rec,nil
}
func removalLinks(rec removalRecord) []updateLink {
 return []updateLink{{rec.Original.File,removedJar,rec.Original.Size,rec.Original.SHA512},{receiptName(rec.Original.ProjectID),removedMeta,rec.MetadataSize,rec.MetadataHash}}
}
func stageRemoval(root *os.Root,s Server,old extensionReceipt)(removalRecord,error){
 var rec removalRecord
 if !validUpdateReceipt(old)||!receiptMatches(root,s,&old){return rec,errors.New("Нельзя удалить изменённое дополнение")}
 actual,err:=readReceipt(root,old.ProjectID)
 if err!=nil||actual==nil||!sameReceipt(*actual,old){return rec,errors.New("Запись дополнения изменилась")}
 ids,err:=listHistory(root);if err!=nil||len(ids)>=historyLimit{return rec,errors.New("Недоступна локальная история удаления")}
 if err:=root.Mkdir(packageTxn,0700);err!=nil{return rec,err}
 stage,err:=openPackageStage(root);if err!=nil{return rec,err}
 defer stage.Close()
 fail:=func(e error)(removalRecord,error){stage.Close();if clean:=finishPackageStage(root);clean!=nil{return rec,fmt.Errorf("%v; журнал сохранён: %w",e,clean)};return rec,e}
 if err:=root.Link(old.File,filepath.Join(packageTxn,removedJar));err!=nil{return fail(err)}
 if err:=root.Link(receiptName(old.ProjectID),filepath.Join(packageTxn,removedMeta));err!=nil{return fail(err)}
 if digest,err:=hashLockFile(stage,removedJar,old.Size);err!=nil||!strings.EqualFold(digest,old.SHA512){return fail(errors.New("JAR изменился"))}
 size,exists,err:=regularSize(stage,removedMeta);if err!=nil||!exists||size<=0||size>16384{return fail(errors.New("Запись недоступна"))}
 digest,err:=hashLockFile(stage,removedMeta,size);if err!=nil{return fail(err)}
 rec=removalRecord{Schema:1,Original:old,MetadataSize:size,MetadataHash:digest,Created:time.Now().UTC()}
 b,err:=json.Marshal(rec);if err!=nil{return fail(err)}
 if err:=writeUpdateBytes(stage,removalJournal,b);err!=nil{return fail(err)}
 return rec,nil
}
func rollbackRemoval(root *os.Root)error{
 stage,err:=openPackageStage(root);if err!=nil{return err};defer stage.Close()
 rec,err:=readRemovalRecord(stage);if err!=nil{return err}
 links:=removalLinks(rec)
 for _,l:=range links {
  if digest,e:=hashLockFile(stage,l.stage,l.size);e!=nil||!strings.EqualFold(digest,l.hash){return fmt.Errorf("Архив повреждён: %s",l.stage)}
  if _,e:=root.Lstat(l.name);e==nil&&!sameStageLink(root,stage,l){return fmt.Errorf("Чужой файл сохранён: %s",l.name)}else if e!=nil&&!os.IsNotExist(e){return e}
 }
 for _,l:=range links {
  if sameStageLink(root,stage,l){continue}
  if err:=root.Link(filepath.Join(packageTxn,l.stage),l.name);err!=nil{return err}
 }
 stage.Close()
 return finishPackageStage(root)
}
func applyRemoval(root *os.Root,rec removalRecord)error{
 stage,err:=openPackageStage(root);if err!=nil{return err};defer stage.Close()
 fail:=func(e error)error{stage.Close();if recovery:=rollbackRemoval(root);recovery!=nil{return fmt.Errorf("%v; восстановление требуется: %w",e,recovery)};return e}
 for _,l:=range removalLinks(rec){
  if digest,e:=hashLockFile(stage,l.stage,l.size);e!=nil||!strings.EqualFold(digest,l.hash)||!sameStageLink(root,stage,l){return fail(errors.New("Дополнение изменилось"))}
 }
 for _,l:=range removalLinks(rec){
  if !sameStageLink(root,stage,l){return fail(errors.New("Дополнение изменилось"))}
  if err:=root.Remove(l.name);err!=nil{return fail(err)}
 }
 stage.Close()
 archive:=historyPrefix+id()
 if err:=root.Rename(packageTxn,archive);err!=nil{return fail(err)}
 return nil
}
func (a *App) packageRemovalAPI(w http.ResponseWriter,r *http.Request){
 if r.Method!=http.MethodGet&&r.Method!=http.MethodPost{http.Error(w,"Метод запроса не поддерживается",405);return}
 ident:=strings.TrimSuffix(strings.TrimPrefix(r.URL.Path,"/api/servers/"),"/package-remove")
 var req struct{Project string `json:"project"`;Fingerprint string `json:"fingerprint"`;Confirm bool `json:"confirm"`}
 if r.Method==http.MethodGet{req.Project=r.URL.Query().Get("project")}else{
  d:=json.NewDecoder(http.MaxBytesReader(w,r.Body,4096));d.DisallowUnknownFields();var extra any
  if d.Decode(&req)!=nil||d.Decode(&extra)!=io.EOF||!req.Confirm||len(req.Fingerprint)!=64{http.Error(w,"Подтвердите план удаления",400);return}
 }
 if !validID(ident)||!marketID.MatchString(req.Project){http.Error(w,"Недопустимый запрос",400);return}
 a.mu.Lock()
 s,ok:=a.extensionSnapshot(ident)
 if !ok||!extensionProfile(s)||!a.extensionEditable(s){a.mu.Unlock();http.Error(w,"Нужен остановленный управляемый сервер",409);return}
 root,missing,err:=openAddonRoot(s)
 if err!=nil||missing{a.mu.Unlock();http.Error(w,"Папка дополнений недоступна",409);return}
 lock,err:=buildExtensionLock(root,s)
 old,oldErr:=readReceipt(root,req.Project)
 ids,histErr:=listHistory(root)
 root.Close();a.mu.Unlock()
 if err!=nil||oldErr!=nil||histErr!=nil||old==nil||!lock.Complete||len(lock.Entries)>graphLimit||len(ids)>=historyLimit{http.Error(w,"Нужна полная проверенная сборка и свободная история",409);return}
 active:=false
 for _,e:=range lock.Entries{if e.ProjectID==req.Project&&e.State=="verified-enabled"{active=true}}
 if !active{http.Error(w,"Удалять можно только проверенный включённый пакет",409);return}
 ctx,cancel:=context.WithTimeout(r.Context(),4*time.Minute);defer cancel()
 plan:=removalPlan{Project:req.Project,Current:*old,HistoryCount:len(ids),Blockers:[]string{}}
 plans:=map[string]extensionPlan{}
 for _,e:=range lock.Entries{
  if e.State!="verified-enabled"{continue}
  p,err:=fetchExtensionPlan(ctx,s,e.ProjectID,e.VersionID)
  if err!=nil||p.File!=e.File||p.Size!=e.Size||!strings.EqualFold(p.SHA512,e.SHA512){http.Error(w,"Не удалось проверить метаданные "+e.ProjectID,409);return}
  plans[e.ProjectID]=p
 }
 plan.Blockers=append(plan.Blockers,removalDependencyBlockers(plans,req.Project)...)
 b,err:=json.Marshal(plan);if err!=nil{http.Error(w,"Ошибка плана",500);return}
 sum:=sha256.Sum256(append([]byte(lock.Fingerprint),b...));plan.Fingerprint=hex.EncodeToString(sum[:])
 if r.Method==http.MethodGet{reply(w,plan);return}
 if plan.Fingerprint!=req.Fingerprint||len(plan.Blockers)>0{http.Error(w,"План изменился или заблокирован",409);return}
 a.mu.Lock();defer a.mu.Unlock()
 current,ok:=a.extensionSnapshot(ident)
 if !ok||current.Directory!=s.Directory||current.Version!=s.Version||current.MinecraftProfile!=s.MinecraftProfile||!a.extensionEditable(current)||ctx.Err()!=nil{http.Error(w,"Сервер изменился или занят",409);return}
 root,missing,err=openAddonRoot(current);if err!=nil||missing{http.Error(w,"Папка дополнений недоступна",409);return};defer root.Close()
 now,err:=buildExtensionLock(root,current)
 if err!=nil||now.Fingerprint!=lock.Fingerprint{http.Error(w,"Состав сборки изменился",409);return}
 finalIDs,err:=listHistory(root);if err!=nil||len(finalIDs)!=len(ids){http.Error(w,"История изменилась",409);return}
 rec,err:=stageRemoval(root,current,*old);if err!=nil{http.Error(w,err.Error(),409);return}
 if err:=applyRemoval(root,rec);err!=nil{http.Error(w,err.Error(),409);return}
 reply(w,plan)
}
