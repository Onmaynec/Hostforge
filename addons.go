package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const addonLimit = 2000

func validMinecraftProfile(s Server) bool {
	if s.MinecraftProfile=="" { return true }
	return s.Game=="minecraft" && (s.MinecraftProfile=="vanilla" || s.MinecraftProfile=="paper" || s.MinecraftProfile=="fabric")
}

func addonFolder(s Server) string {
	if s.Game!="minecraft" { return "" }
	switch s.MinecraftProfile {
	case "paper": return "plugins"
	case "fabric": return "mods"
	default: return ""
	}
}

// Only portable, single-component JAR names are eligible for mutation.
func validAddonName(name string) bool {
	if len(name)<5 || len(name)>200 || !strings.HasSuffix(strings.ToLower(name),".jar") || !filepath.IsLocal(name) ||
		strings.HasPrefix(name,".") || strings.TrimSpace(name)!=name { return false }
	for _, c:=range name {
		if !(c>='a'&&c<='z'||c>='A'&&c<='Z'||c>='0'&&c<='9'||strings.ContainsRune("._-+ ()[]",c)) { return false }
	}
	stem:=strings.ToUpper(strings.TrimRight(strings.SplitN(name,".",2)[0]," "))
	if stem=="CON"||stem=="PRN"||stem=="AUX"||stem=="NUL"||stem=="CONIN$"||stem=="CONOUT$" { return false }
	if len(stem)==4 && (strings.HasPrefix(stem,"COM")||strings.HasPrefix(stem,"LPT")) && stem[3]>='1'&&stem[3]<='9' { return false }
	return true
}

type addonEntry struct {
	Name string `json:"name"`
	Enabled bool `json:"enabled"`
	Bytes int64 `json:"bytes"`
	Conflict bool `json:"conflict"`
}

type addonInventory struct {
	Folder string `json:"folder"`
	Profile string `json:"profile"`
	Editable bool `json:"editable"`
	Missing bool `json:"missing"`
	Skipped int `json:"skipped"`
	Entries []addonEntry `json:"entries"`
	Managed []extensionReceipt `json:"managed"`
	InvalidRecords int `json:"invalid_records"`
	UnsupportedJars []string `json:"unsupported_jars"`
}

func openAddonRoot(s Server) (*os.Root,bool,error) {
	folder:=addonFolder(s)
	if folder=="" { return nil,false,errors.New("Выберите профиль Paper или Fabric") }
	root,err:=os.OpenRoot(s.Directory)
	if err!=nil { return nil,false,err }
	defer root.Close()
	st,err:=root.Lstat(folder)
	if os.IsNotExist(err) { return nil,true,nil }
	if err!=nil { return nil,false,err }
	if !st.IsDir() || st.Mode()&os.ModeSymlink!=0 { return nil,false,errors.New("Папка дополнений не должна быть ссылкой") }
	child,err:=root.OpenRoot(folder)
	if err!=nil { return nil,false,err }
	actual,err:=child.Stat(".")
	if err!=nil || !os.SameFile(st,actual) { child.Close();return nil,false,errors.New("Папка дополнений изменилась") }
	return child,false,nil
}

func inventoryAddons(root *os.Root, out *addonInventory) error {
	f,err:=root.Open(".")
	if err!=nil { return err }
	defer f.Close()
	entries,err:=f.ReadDir(addonLimit+1)
	if err!=nil && err!=io.EOF { return err }
	if len(entries)>addonLimit { return errors.New("Слишком много элементов в папке дополнений (лимит 2000)") }
	out.Managed=[]extensionReceipt{}
	out.InvalidRecords=0
	out.UnsupportedJars=[]string{}
	names:=map[string]int{}
	for _,entry:=range entries {
		name:=entry.Name()
		if strings.HasPrefix(name,".hostforge-")&&strings.HasSuffix(name,".json"){
			project:=strings.TrimSuffix(strings.TrimPrefix(name,".hostforge-"),".json")
			rec,err:=readReceipt(root,project)
			if err!=nil||rec==nil{out.InvalidRecords++}else{out.Managed=append(out.Managed,*rec)}
			out.Skipped++
			continue
		}
		enabled:=!strings.HasSuffix(name,".disabled")
		base:=name
		if !enabled { base=strings.TrimSuffix(name,".disabled") }
		looksLikeJar:=strings.HasSuffix(strings.TrimSuffix(strings.ToLower(name),".disabled"),".jar")
		if !validAddonName(base) { if looksLikeJar {out.UnsupportedJars=append(out.UnsupportedJars,name)};out.Skipped++;continue }
		info,err:=entry.Info()
		if err!=nil || !info.Mode().IsRegular() { out.UnsupportedJars=append(out.UnsupportedJars,name);out.Skipped++;continue }
		out.Entries=append(out.Entries,addonEntry{Name:base,Enabled:enabled,Bytes:info.Size()})
		names[strings.ToLower(base)]++
	}
	for i:=range out.Entries { out.Entries[i].Conflict=names[strings.ToLower(out.Entries[i].Name)]>1 }
	return nil
}

// Link is exclusive: it cannot overwrite another add-on even if the
// destination appeared after the inventory was read. If removing the
// source fails, keep both names and report the conflict.
func toggleAddon(root *os.Root, name string, enable bool) error {
	if !validAddonName(name) { return errors.New("Недопустимое имя JAR") }
	source,target:=name,name+".disabled"
	if enable { source,target=target,source }
	before,err:=root.Lstat(source)
	if err!=nil || !before.Mode().IsRegular() { return errors.New("Исходный JAR отсутствует или является ссылкой") }
	if _,err:=root.Lstat(target);!os.IsNotExist(err) { return errors.New("Целевое имя уже существует или недоступно") }
	if err:=root.Link(source,target);err!=nil { return errors.New("Не удалось создать второе имя файла без перезаписи; требуется файловая система с поддержкой жёстких ссылок") }
	linked,err:=root.Lstat(target)
	current,err2:=root.Lstat(source)
	if err!=nil||err2!=nil||!linked.Mode().IsRegular()||!os.SameFile(before,linked)||!os.SameFile(before,current) {
		return errors.New("Файл изменился во время операции; проверьте оба имени вручную")
	}
	if err:=root.Remove(source);err!=nil { return errors.New("Не удалось удалить прежнее имя; обе записи сохранены, проверьте их вручную") }
	return nil
}

func (a *App) addonsAPI(w http.ResponseWriter,r *http.Request,s Server) {
	if r.Method!=http.MethodGet && r.Method!=http.MethodPost { http.Error(w,"Метод запроса не поддерживается",405);return }
	out:=addonInventory{Folder:addonFolder(s),Profile:s.MinecraftProfile,Entries:[]addonEntry{}}
	affected:=s
	affected.BackupDirectory=s.Directory
	out.Editable=!a.shuttingDown&&!a.busy(s)&&!a.launchConflict(affected)&&!a.storageConflict(affected)
	root,missing,err:=openAddonRoot(s)
	if err!=nil { http.Error(w,"Папка дополнений недоступна: "+err.Error(),400);return }
	out.Missing=missing
	if missing { out.Editable=false }
	if root!=nil { defer root.Close() }
	if !missing {
		if err:=inventoryAddons(root,&out);err!=nil { http.Error(w,err.Error(),400);return }
	}
	if r.Method==http.MethodGet { reply(w,out);return }
	if !out.Editable { http.Error(w,"Остановите затронутые серверы и дождитесь завершения операций",409);return }
	var req struct { Name string `json:"name"`; Enable *bool `json:"enable"`; Confirm bool `json:"confirm"` }
	d:=json.NewDecoder(http.MaxBytesReader(w,r.Body,4096))
	d.DisallowUnknownFields()
	var extra any
	if d.Decode(&req)!=nil || d.Decode(&extra)!=io.EOF || !validAddonName(req.Name) || req.Enable==nil || !req.Confirm {
		http.Error(w,"Подтвердите изменение состояния выбранного JAR",400);return
	}
	found:=false
	for _,e:=range out.Entries {
		if e.Name==req.Name && e.Enabled!=*req.Enable && !e.Conflict { found=true;break }
	}
	if !found { http.Error(w,"Запись изменилась или конфликтует; обновите список",409);return }
	if err:=toggleAddon(root,req.Name,*req.Enable);err!=nil { http.Error(w,err.Error(),409);return }
	out.Entries=[]addonEntry{}
	out.Skipped=0
	if err:=inventoryAddons(root,&out);err!=nil { http.Error(w,"Изменение выполнено, но не удалось обновить список",500);return }
	reply(w,out)
}
