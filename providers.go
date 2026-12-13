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
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const providerUA="Onmaynec/Hostforge/0.15.0 (https://github.com/Onmaynec/Hostforge)"
var providerVersion=regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)

func resumableInstall(req InstallRequest) bool {
	return req.Game=="cs2" || (req.Game=="minecraft" && (req.Profile=="" || req.Profile=="vanilla"))
}

func providerURL(u *url.URL) bool {
	if u==nil || u.Scheme!="https" || u.User!=nil || u.Port()!="" || u.Fragment!="" { return false }
	switch u.Hostname() {
	case "fill.papermc.io","fill-data.papermc.io","meta.fabricmc.net","api.modrinth.com","cdn.modrinth.com": return true
	}
	return false
}

var providerClient=&http.Client{Timeout:10*time.Minute,CheckRedirect:func(req *http.Request,via []*http.Request)error{
	if len(via)>=4 || !providerURL(req.URL) || req.URL.Hostname()!=via[0].URL.Hostname() { return errors.New("Недопустимое перенаправление провайдера") }
	return nil
}}

func providerGET(ctx context.Context,client *http.Client, location string)(*http.Response,error){
	u,err:=url.Parse(location)
	if err!=nil || !providerURL(u) { return nil,errors.New("Недоверенный адрес провайдера") }
	req,err:=http.NewRequestWithContext(ctx,http.MethodGet,location,nil)
	if err!=nil { return nil,err }
	req.Header.Set("User-Agent",providerUA)
	req.Header.Set("Accept-Encoding","identity")
	resp,err:=client.Do(req)
	if err!=nil { return nil,err }
	if resp.StatusCode!=200 { resp.Body.Close();return nil,fmt.Errorf("Провайдер вернул HTTP %d",resp.StatusCode) }
	return resp,nil
}

func providerJSON(ctx context.Context,client *http.Client,location string,out any)error{
	ctx,cancel:=context.WithTimeout(ctx,25*time.Second);defer cancel()
	resp,err:=providerGET(ctx,client,location)
	if err!=nil { return err }
	defer resp.Body.Close()
	b,err:=io.ReadAll(io.LimitReader(resp.Body,(4<<20)+1))
	if err!=nil { return err }
	if len(b)>4<<20 { return errors.New("Превышен размер ответа провайдера") }
	return json.Unmarshal(b,out)
}

type coreDownload struct {
	URL string
	Size int64
	SHA256 string
	Build string
}

type paperBuild struct {
	ID int `json:"id"`
	Channel string `json:"channel"`
	Downloads map[string]struct{
		URL string `json:"url"`
		Size int64 `json:"size"`
		Checksums struct{SHA256 string `json:"sha256"`} `json:"checksums"`
	} `json:"downloads"`
}

func paperArtifact(builds []paperBuild)(coreDownload,error){
	var result coreDownload
	best:=0
	for _,b:=range builds {
		d,ok:=b.Downloads["server:default"]
		u,err:=url.Parse(d.URL)
		hash,hashErr:=hex.DecodeString(d.Checksums.SHA256)
		if b.Channel!="STABLE" || b.ID<=best || !ok || err!=nil || !providerURL(u) || u.Hostname()!="fill-data.papermc.io" || d.Size<=0 || d.Size>maxJarSize || hashErr!=nil || len(hash)!=sha256.Size { continue }
		best=b.ID
		result=coreDownload{URL:d.URL,Size:d.Size,SHA256:strings.ToLower(d.Checksums.SHA256),Build:fmt.Sprint(b.ID)}
	}
	if best==0 { return result,errors.New("Нет стабильной сборки Paper с проверяемой контрольной суммой") }
	return result,nil
}

type fabricVersion struct { Version string `json:"version"`; Stable bool `json:"stable"` }
func stableFabric(versions []fabricVersion)string{
	for _,v:=range versions { if v.Stable && providerVersion.MatchString(v.Version) { return v.Version } }
	return ""
}

func resolveCore(ctx context.Context,profile,version string)(coreDownload,error){
	if !providerVersion.MatchString(version) { return coreDownload{},errors.New("Недопустимая версия Minecraft") }
	switch profile {
	case "paper":
		var builds []paperBuild
		if err:=providerJSON(ctx,providerClient,"https://fill.papermc.io/v3/projects/paper/versions/"+url.PathEscape(version)+"/builds",&builds);err!=nil { return coreDownload{},err }
		return paperArtifact(builds)
	case "fabric":
		var loaders []struct{Loader fabricVersion `json:"loader"`}
		var installers []fabricVersion
		if err:=providerJSON(ctx,providerClient,"https://meta.fabricmc.net/v2/versions/loader/"+url.PathEscape(version),&loaders);err!=nil { return coreDownload{},err }
		if err:=providerJSON(ctx,providerClient,"https://meta.fabricmc.net/v2/versions/installer",&installers);err!=nil { return coreDownload{},err }
		var list []fabricVersion
		for _,item:=range loaders { list=append(list,item.Loader) }
		loader,installer:=stableFabric(list),stableFabric(installers)
		if loader==""||installer=="" { return coreDownload{},errors.New("Не найдены стабильные версии Fabric") }
		return coreDownload{URL:"https://meta.fabricmc.net/v2/versions/loader/"+url.PathEscape(version)+"/"+url.PathEscape(loader)+"/"+url.PathEscape(installer)+"/server/jar",Build:loader+" / "+installer},nil
	default: return coreDownload{},errors.New("Неизвестное ядро")
	}
}

// A bounded, exclusive download. Paper has a publisher SHA-256; Fabric's
// generated launcher is HTTPS-only and the computed digest is local evidence.
func downloadCore(ctx context.Context,client *http.Client,item coreDownload,dir,name string,progress func(int64,int64))(string,error){
	if item.Size<0||item.Size>maxJarSize { return "",errors.New("Недопустимый размер ядра") }
	if item.SHA256!="" { b,e:=hex.DecodeString(item.SHA256);if e!=nil||len(b)!=sha256.Size||item.Size<=0 { return "",errors.New("Некорректная контрольная сумма") } }
	root,err:=os.OpenRoot(dir)
	if err!=nil { return "",err }
	defer root.Close()
	if _,exists,err:=regularSize(root,name);err!=nil||exists { return "",errors.New("Существующее ядро не будет заменено") }
	resp,err:=providerGET(ctx,client,item.URL)
	if err!=nil { return "",err }
	defer resp.Body.Close()
	total:=item.Size
	if total==0 && resp.ContentLength>0 { total=resp.ContentLength }
	if total>maxJarSize || (item.Size>0 && resp.ContentLength>=0 && resp.ContentLength!=item.Size) { return "",errors.New("Размер ядра не совпадает") }
	if total>0 { if err:=requireSpace(dir,uint64(total));err!=nil { return "",err } }
	tmp:=".core-"+id()+".part"
	f,err:=root.OpenFile(tmp,os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600)
	if err!=nil { return "",err }
	defer root.Remove(tmp)
	defer f.Close()
	h:=sha256.New()
	progress(0,total)
	n,err:=io.Copy(&downloadProgress{writer:io.MultiWriter(f,h),progress:progress,total:total},io.LimitReader(resp.Body,maxJarSize+1))
	if err!=nil { return "",err }
	if n<=0||n>maxJarSize||(total>0&&n!=total) { return "",errors.New("Некорректный размер ядра") }
	digest:=hex.EncodeToString(h.Sum(nil))
	if item.SHA256!=""&&!strings.EqualFold(digest,item.SHA256) { return "",errors.New("SHA-256 ядра не совпадает") }
	if err:=ctx.Err();err!=nil { return "",err }
	if err:=f.Sync();err!=nil { return "",err }
	if err:=f.Close();err!=nil { return "",err }
	if err:=root.Link(tmp,name);err!=nil { return "",errors.New("Не удалось опубликовать ядро без перезаписи") }
	return digest,nil
}

func (a *App) installAlternativeMinecraft(ctx context.Context,job *InstallJob,req InstallRequest,s *Server)error{
	a.stage(job,"Получение версии Minecraft и требований Java")
	version,details,err:=minecraftDetails(ctx,req.Version)
	if err!=nil { return err }
	if err:=a.pinVersion(job,version);err!=nil { return err }
	java,err:=checkJava(ctx,req.Tool,version,details)
	if err!=nil { return err }
	a.stage(job,"Получение стабильной сборки "+req.Profile)
	item,err:=resolveCore(ctx,req.Profile,version)
	if err!=nil { return err }
	name:=req.Profile+".jar"
	a.stage(job,"Загрузка "+req.Profile+" "+item.Build)
	digest,err:=downloadCore(ctx,providerClient,item,s.Directory,name,a.progress(job))
	if err!=nil { return err }
	provenance,err:=json.MarshalIndent(map[string]any{"profile":req.Profile,"minecraft":version,"build":item.Build,"url":item.URL,"sha256":digest,"publisher_checksum":item.SHA256!=""},"","  ")
	if err!=nil { return err }
	if err:=createInitialFile(s.Directory,"hostforge-core.json",string(provenance));err!=nil { return err }
	if err:=createInitialFile(s.Directory,"eula.txt","eula=true\n");err!=nil { return err }
	if err:=createInitialFile(s.Directory,"server.properties",fmt.Sprintf("server-port=%d\nonline-mode=true\nenable-rcon=false\n",req.Port));err!=nil { return err }
	if err:=os.Mkdir(filepath.Join(s.Directory,map[string]string{"paper":"plugins","fabric":"mods"}[req.Profile]),0700);err!=nil { return err }
	s.Executable,s.Version,s.MinecraftProfile=java,version,req.Profile
	s.Args=[]string{fmt.Sprintf("-Xmx%dM",req.Memory),"-jar",name,"nogui"}
	return nil
}
