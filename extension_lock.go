package main

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
)

type lockEntry struct {
	ProjectID string `json:"project_id,omitempty"`
	VersionID string `json:"version_id,omitempty"`
	File string `json:"file"`
	Size int64 `json:"size"`
	SHA512 string `json:"sha512,omitempty"`
	State string `json:"state"`
}
type extensionLock struct {
	Schema int `json:"schema"`
	Profile string `json:"profile"`
	GameVersion string `json:"game_version"`
	Entries []lockEntry `json:"entries"`
	InvalidRecords int `json:"invalid_records"`
	Complete bool `json:"complete"`
	Fingerprint string `json:"fingerprint"`
}
const lockHashBudget int64=512<<20

func hashLockFile(root *os.Root,name string,size int64)(string,error){
	before,err:=root.Lstat(name)
	if err!=nil||!before.Mode().IsRegular()||before.Size()!=size{return "",errors.New("Файл изменился или недоступен")}
	f,err:=root.Open(name);if err!=nil{return "",err};defer f.Close()
	actual,err:=f.Stat();if err!=nil||!os.SameFile(before,actual){return "",errors.New("Файл изменился")}
	h:=sha512.New();n,err:=io.Copy(h,io.LimitReader(f,size+1))
	if err!=nil||n!=size{return "",errors.New("Размер файла изменился")}
	after,err:=root.Lstat(name)
	if err!=nil||!os.SameFile(before,after)||after.Size()!=size||!after.ModTime().Equal(before.ModTime()){return "",errors.New("Файл изменился")}
	return hex.EncodeToString(h.Sum(nil)),nil
}
func buildExtensionLock(root *os.Root,s Server)(extensionLock,error){
	out:=extensionLock{Schema:1,Profile:s.MinecraftProfile,GameVersion:s.Version,Entries:[]lockEntry{},Complete:true}
	inv:=addonInventory{}
	if err:=inventoryAddons(root,&inv);err!=nil{return out,err}
	out.InvalidRecords=inv.InvalidRecords
	if inv.InvalidRecords>0||len(inv.UnsupportedJars)>0{out.Complete=false}
	sort.Slice(inv.Managed,func(i,j int)bool{return inv.Managed[i].ProjectID<inv.Managed[j].ProjectID})
	sort.Slice(inv.Entries,func(i,j int)bool{a,b:=inv.Entries[i],inv.Entries[j];if a.Name!=b.Name{return a.Name<b.Name};return a.Enabled&&!b.Enabled})
	claimed:=map[string]int{}
	for _,rec:=range inv.Managed{claimed[strings.ToLower(rec.File)]++}
	var budget int64=lockHashBudget
	for _,rec:=range inv.Managed{
		e:=lockEntry{ProjectID:rec.ProjectID,VersionID:rec.VersionID,File:rec.File,Size:rec.Size,SHA512:rec.SHA512,State:"missing"}
		var matches []addonEntry
		for _,file:=range inv.Entries{if strings.EqualFold(file.Name,rec.File){matches=append(matches,file)}}
		switch{
		case rec.Profile!=s.MinecraftProfile||rec.GameVersion!=s.Version:e.State="profile-mismatch"
		case claimed[strings.ToLower(rec.File)]>1||len(matches)>1:e.State="conflict"
		case len(matches)==1:
			file:=matches[0]
			switch{
			case file.Name!=rec.File||file.Conflict:e.State="conflict"
			case file.Bytes!=rec.Size:e.State="modified"
			case rec.Size>budget:e.State="not-checked"
			default:
				budget-=rec.Size
				name:=file.Name;if !file.Enabled{name+=".disabled"}
				digest,err:=hashLockFile(root,name,rec.Size)
				if err!=nil{e.State="unavailable"}else if !strings.EqualFold(digest,rec.SHA512){e.State="modified"}else if file.Enabled{e.State="verified-enabled"}else{e.State="verified-disabled"}
			}
		}
		if e.State!="verified-enabled"&&e.State!="verified-disabled"{out.Complete=false}
		out.Entries=append(out.Entries,e)
	}
	for _,file:=range inv.Entries{
		if claimed[strings.ToLower(file.Name)]>0{continue}
		e:=lockEntry{File:file.Name,Size:file.Bytes,State:"untracked-enabled"}
		if !file.Enabled{e.State="untracked-disabled"}
		if file.Conflict{e.State="conflict"}
		out.Complete=false
		out.Entries=append(out.Entries,e)
	}
	sort.Strings(inv.UnsupportedJars)
	for _,name:=range inv.UnsupportedJars{out.Entries=append(out.Entries,lockEntry{File:name,State:"unsupported"})}
	// The fingerprint is deterministic, not a signature or proof of authenticity.
	data,err:=json.Marshal(out);if err!=nil{return out,err}
	sum:=sha256.Sum256(data);out.Fingerprint=hex.EncodeToString(sum[:])
	return out,nil
}
func (a *App) extensionLockAPI(w http.ResponseWriter,r *http.Request,s Server){
	if r.Method!=http.MethodGet{http.Error(w,"Метод запроса не поддерживается",405);return}
	if !extensionProfile(s)||!a.extensionEditable(s){http.Error(w,"Остановите сервер Paper/Fabric с известной версией",409);return}
	root,missing,err:=openAddonRoot(s)
	if err!=nil||missing{http.Error(w,"Папка дополнений недоступна",409);return}
	defer root.Close()
	lock,err:=buildExtensionLock(root,s)
	if err!=nil{http.Error(w,err.Error(),409);return}
	reply(w,lock)
}
