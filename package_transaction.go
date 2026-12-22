package main

import (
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

const packageTxn=".hostforge-package-txn"
const packageJournal="journal.json"

type packageItem struct {
	Project string `json:"project"`
	File string `json:"file"`
	Size int64 `json:"size"`
	SHA512 string `json:"sha512"`
	ReceiptSize int64 `json:"receipt_size"`
	ReceiptSHA512 string `json:"receipt_sha512"`
}
type packageRecord struct {
	Schema int `json:"schema"`
	Items []packageItem `json:"items"`
}
func packagePending(s Server)bool{
	if s.Directory==""{return false}
	for _,folder:=range []string{"mods","plugins"}{
		_,err:=os.Lstat(filepath.Join(s.Directory,folder,packageTxn))
		if !os.IsNotExist(err){return true}
	}
	return false
}
func stageWrite(root *os.Root,name string,src io.Reader,size int64,digest string)error{
	f,err:=root.OpenFile(name,os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600);if err!=nil{return err}
	h:=sha512.New();n,err:=io.Copy(io.MultiWriter(f,h),io.LimitReader(src,size+1))
	if err==nil&&(n!=size||!strings.EqualFold(hex.EncodeToString(h.Sum(nil)),digest)){err=errors.New("Размер или SHA-512 не совпадает")}
	if err==nil{err=f.Sync()};if closeErr:=f.Close();err==nil{err=closeErr}
	return err
}
func openPackageStage(root *os.Root)(*os.Root,error){
	st,err:=root.Lstat(packageTxn);if err!=nil||!st.IsDir()||st.Mode()&os.ModeSymlink!=0{return nil,errors.New("Журнал транзакции недоступен")}
	stage,err:=root.OpenRoot(packageTxn);if err!=nil{return nil,err}
	actual,err:=stage.Stat(".");if err!=nil||!os.SameFile(st,actual){stage.Close();return nil,errors.New("Журнал изменился")}
	return stage,nil
}
func readPackageJournal(stage *os.Root)(packageRecord,error){
	var rec packageRecord
	size,exists,err:=regularSize(stage,packageJournal)
	if err!=nil||!exists||size>65536{return rec,errors.New("Журнал отсутствует или повреждён; требуется ручная проверка")}
	f,err:=stage.Open(packageJournal);if err!=nil{return rec,err};defer f.Close()
	b,err:=io.ReadAll(io.LimitReader(f,65537));if err!=nil{return rec,err}
	if len(b)>65536||json.Unmarshal(b,&rec)!=nil||rec.Schema!=1||len(rec.Items)==0||len(rec.Items)>graphLimit{return rec,errors.New("Некорректный журнал транзакции")}
	seen:=map[string]bool{};var total int64
	for _,p:=range rec.Items{
		key:=strings.ToLower(p.File)
		if !marketID.MatchString(p.Project)||!validAddonName(p.File)||!valid512(p.SHA512)||!valid512(p.ReceiptSHA512)||p.Size<=0||p.Size>extensionLimit||p.ReceiptSize<=0||p.ReceiptSize>16384||seen[key]||seen["project:"+strings.ToLower(p.Project)]{return rec,errors.New("Некорректная запись транзакции")}
		seen[key]=true;seen["project:"+strings.ToLower(p.Project)]=true;total+=p.Size
	}
	if total>graphBytes{return rec,errors.New("Превышен лимит транзакции")}
	return rec,nil
}
type packageLink struct{name string;size int64;digest string}
func packageLinks(rec packageRecord)[]packageLink{
	var links []packageLink
	for _,p:=range rec.Items{links=append(links,packageLink{receiptName(p.Project),p.ReceiptSize,p.ReceiptSHA512},packageLink{p.File,p.Size,p.SHA512})}
	return links
}
// Remove only names which still point to the exact staged object and digest.
// Check all links before removing any, so foreign files survive recovery.
func rollbackPackages(root *os.Root)error{
	stage,err:=openPackageStage(root);if err!=nil{return err}
	defer stage.Close()
	if _,err:=stage.Lstat(updateJournal);!os.IsNotExist(err){stage.Close();return rollbackUpdate(root)}
	if _,err:=stage.Lstat(removalJournal);!os.IsNotExist(err){stage.Close();return rollbackRemoval(root)}
	rec,err:=readPackageJournal(stage);if err!=nil{return err}
	var remove []packageLink
	for _,link:=range packageLinks(rec){
		dest,err:=root.Lstat(link.name)
		if os.IsNotExist(err){continue}
		if err!=nil{return err}
		st,err:=stage.Lstat(link.name)
		if err!=nil||!dest.Mode().IsRegular()||!st.Mode().IsRegular()||!os.SameFile(st,dest){return fmt.Errorf("Чужой или изменённый файл сохранён: %s",link.name)}
		digest,err:=hashLockFile(stage,link.name,link.size)
		if err!=nil||!strings.EqualFold(digest,link.digest){return fmt.Errorf("Содержимое изменено: %s",link.name)}
		remove=append(remove,link)
	}
	for i:=len(remove)-1;i>=0;i--{
		link:=remove[i]
		dest,err:=root.Lstat(link.name)
		st,e:=stage.Lstat(link.name)
		if err!=nil||e!=nil||!os.SameFile(st,dest){return errors.New("Файл изменился во время отката")}
		if err:=root.Remove(link.name);err!=nil{return err}
	}
	stage.Close()
	return finishPackageStage(root)
}
// The rename of the staging directory is the commit/rollback boundary.
// Cleanup afterwards is best-effort; retained hidden data is never loaded as JAR.
func finishPackageStage(root *os.Root)error{
	archive:=".hostforge-package-finished-"+id()
	if err:=root.Rename(packageTxn,archive);err!=nil{return err}
	_ = root.RemoveAll(archive)
	return nil
}
func commitPackages(root *os.Root,s Server,g dependencyGraph,staged map[string]*os.File)error{
	if len(g.Blockers)>0||g.DownloadBytes<=0||g.DownloadBytes>graphBytes||len(g.Nodes)>graphLimit{return errors.New("Недопустимый план")}
	inv:=addonInventory{}
	if err:=inventoryAddons(root,&inv);err!=nil{return err}
	if len(inv.Entries)+inv.Skipped+2*len(staged)+1>addonLimit{return errors.New("Превышен лимит папки дополнений")}
	if err:=requireSpace(filepath.Join(s.Directory,addonFolder(s)),uint64(g.DownloadBytes));err!=nil{return err}
	if err:=root.Mkdir(packageTxn,0700);err!=nil{return errors.New("Другая транзакция или недоступный журнал")}
	stage,err:=openPackageStage(root);if err!=nil{return err}
	defer stage.Close()
	published:=false
	// Prior to publication only our staging directory exists.
	fail:=func(cause error)error{
		stage.Close()
		if !published{if err:=finishPackageStage(root);err!=nil{return fmt.Errorf("%v; сохранён журнал для ручной проверки: %w",cause,err)};return cause}
		if err:=rollbackPackages(root);err!=nil{return fmt.Errorf("%v; откат требует восстановления: %w",cause,err)}
		return fmt.Errorf("%v; новые файлы откачены",cause)
	}
	rec:=packageRecord{Schema:1}
	for _,node:=range g.Nodes{
		if node.Installed{continue}
		p:=node.extensionPlan;src:=staged[p.ProjectID]
		if src==nil||!marketID.MatchString(p.ProjectID)||!marketID.MatchString(p.VersionID)||!validAddonName(p.File)||!valid512(p.SHA512)||p.Size<=0||p.Size>extensionLimit{return fail(errors.New("Недопустимый файл плана"))}
		for _,name:=range []string{p.File,p.File+".disabled",receiptName(p.ProjectID)}{if _,err:=root.Lstat(name);!os.IsNotExist(err){return fail(errors.New("Целевой файл уже существует"))}}
		if _,err:=src.Seek(0,io.SeekStart);err!=nil{return fail(err)}
		if err:=stageWrite(stage,p.File,src,p.Size,p.SHA512);err!=nil{return fail(err)}
		meta:=extensionReceipt{Schema:1,ProjectID:p.ProjectID,VersionID:p.VersionID,File:p.File,Size:p.Size,SHA512:p.SHA512,Profile:s.MinecraftProfile,GameVersion:s.Version,Installed:time.Now().UTC()}
		b,err:=json.Marshal(meta);if err!=nil{return fail(err)}
		sum:=sha512.Sum512(b);digest:=hex.EncodeToString(sum[:])
		if err:=stageWrite(stage,receiptName(p.ProjectID),strings.NewReader(string(b)),int64(len(b)),digest);err!=nil{return fail(err)}
		rec.Items=append(rec.Items,packageItem{p.ProjectID,p.File,p.Size,p.SHA512,int64(len(b)),digest})
	}
	if len(rec.Items)==0{return fail(errors.New("Нет новых файлов"))}
	b,err:=json.Marshal(rec);if err!=nil{return fail(err)}
	sum:=sha512.Sum512(b)
	if err:=stageWrite(stage,packageJournal,strings.NewReader(string(b)),int64(len(b)),hex.EncodeToString(sum[:]));err!=nil{return fail(err)}
	if _,err:=readPackageJournal(stage);err!=nil{return fail(err)}
	published=true
	for _,link:=range packageLinks(rec){
		if err:=root.Link(filepath.Join(packageTxn,link.name),link.name);err!=nil{return fail(err)}
	}
	stage.Close()
	if err:=finishPackageStage(root);err!=nil{return fail(err)}
	return nil
}
func (a *App) packageRecoveryAPI(w http.ResponseWriter,r *http.Request,s Server){
	if r.Method!=http.MethodPost{http.Error(w,"Метод запроса не поддерживается",405);return}
	var req struct{Confirm bool `json:"confirm"`}
	d:=json.NewDecoder(http.MaxBytesReader(w,r.Body,4096));var extra any
	if d.Decode(&req)!=nil||d.Decode(&extra)!=io.EOF||!req.Confirm{http.Error(w,"Подтвердите откат прерванной установки",400);return}
	if a.shuttingDown||a.running[s.ID]!=nil||a.restarts[s.ID]!=nil||a.recoveryState(s).Blocked||a.launchConflict(s)||a.storageConflict(s){http.Error(w,"Остановите затронутые серверы и операции",409);return}
	for _,j:=range a.jobs{if j.State=="running"||j.State=="cancelling"{http.Error(w,"Дождитесь установок",409);return}}
	if j:=a.backups[s.ID];j!=nil&&j.State=="running"{http.Error(w,"Дождитесь копирования",409);return}
	root,missing,err:=openAddonRoot(s)
	if err!=nil||missing{http.Error(w,"Папка дополнений недоступна",409);return}
	defer root.Close()
	if err:=rollbackPackages(root);err!=nil{http.Error(w,err.Error(),409);return}
	reply(w,map[string]bool{"ok":true})
}
