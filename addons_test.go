package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMinecraftProfiles(t *testing.T) {
	s:=Server{Game:"minecraft",MinecraftProfile:"paper"}
	if !validMinecraftProfile(s)||addonFolder(s)!="plugins" { t.Fatal(s) }
	s.MinecraftProfile="fabric"
	if !validMinecraftProfile(s)||addonFolder(s)!="mods" { t.Fatal(s) }
	s.Game="cs2"
	if validMinecraftProfile(s)||addonFolder(s)!="" { t.Fatal(s) }
	s.Game="minecraft";s.MinecraftProfile="unknown"
	if validMinecraftProfile(s) { t.Fatal("unknown profile") }
	for _,name:=range []string{"../bad.jar","a/b.jar","a\\b.jar","CON.jar","a.jar.disabled",".hidden.jar"} { if validAddonName(name) { t.Fatal(name) } }
}

func TestAddonsToggleAndConflict(t *testing.T) {
	s:=testRecord(t,t.TempDir());s.Game="minecraft";s.MinecraftProfile="fabric"
	dir:=filepath.Join(s.Directory,"mods")
	if err:=os.Mkdir(dir,0700);err!=nil { t.Fatal(err) }
	path:=filepath.Join(dir,"example.jar")
	if err:=os.WriteFile(path,[]byte("fixture"),0600);err!=nil { t.Fatal(err) }
	a:=App{root:t.TempDir(),token:"secret",servers:[]Server{s}}
	p:="/api/servers/"+s.ID+"/addons"
	if w:=request(&a,"GET",p,"");w.Code!=200 { t.Fatal(w.Code,w.Body.String()) }
	body:=`{"name":"example.jar","enable":false,"confirm":true}`
	a.running=map[string]*Runtime{s.ID:{}}
	if w:=request(&a,"POST",p,body);w.Code!=409 { t.Fatal(w.Code,w.Body.String()) }
	delete(a.running,s.ID)
	if w:=request(&a,"POST",p,body);w.Code!=200 { t.Fatal(w.Code,w.Body.String()) }
	if _,err:=os.Stat(path);!os.IsNotExist(err) { t.Fatal("enabled file remains",err) }
	if data,err:=os.ReadFile(path+".disabled");err!=nil||string(data)!="fixture" { t.Fatal(string(data),err) }
	if w:=request(&a,"POST",p,`{"name":"example.jar","enable":true,"confirm":true}`);w.Code!=200 { t.Fatal(w.Code,w.Body.String()) }
	if err:=os.WriteFile(path+".disabled",[]byte("other"),0600);err!=nil { t.Fatal(err) }
	if w:=request(&a,"POST",p,body);w.Code!=409 { t.Fatal(w.Code,w.Body.String()) }
	if data,err:=os.ReadFile(path+".disabled");err!=nil||string(data)!="other" { t.Fatal("overwritten",err) }
}

func TestAddonsSymlinkFolder(t *testing.T) {
	s:=testRecord(t,t.TempDir());s.Game="minecraft";s.MinecraftProfile="paper"
	if err:=os.Symlink(t.TempDir(),filepath.Join(s.Directory,"plugins"));err!=nil { t.Skip(err) }
	root,_,err:=openAddonRoot(s)
	if root!=nil { root.Close() }
	if err==nil { t.Fatal("symlink accepted") }
}
