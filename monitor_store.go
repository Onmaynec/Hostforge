package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

const monitorLimit=240
const monitorInterval=30*time.Second

func (a *App) monitorPath(ident string) string {
	return filepath.Join(a.root,"monitor",ident+".json")
}

func (a *App) loadHistory(ident string) {
	if a.monitorHistory==nil { a.monitorHistory=make(map[string][]MonitorSample) }
	if a.monitorErrors==nil { a.monitorErrors=make(map[string]string) }
	if a.monitorBlocked==nil { a.monitorBlocked=make(map[string]bool) }
	if _,loaded:=a.monitorHistory[ident];loaded { return }
	a.monitorHistory[ident]=[]MonitorSample{}
	if !validID(ident) { return }
	path:=a.monitorPath(ident)
	st,err:=os.Lstat(path)
	if os.IsNotExist(err) { return }
	if err!=nil || !st.Mode().IsRegular() || st.Size()>256<<10 {
		a.monitorBlocked[ident]=true
		a.monitorErrors[ident]="История диагностики недоступна; исходный файл не изменён"
		return
	}
	content,err:=os.ReadFile(path)
	var samples []MonitorSample
	if err==nil { err=json.Unmarshal(content,&samples) }
	if err==nil && (len(samples)>monitorLimit || samples==nil) { err=errors.New("Недопустимый размер истории") }
	for i,s:=range samples {
		switch s.State {
		case "responding","no-response","invalid-response","not-checked":
		default: err=errors.New("Недопустимое состояние")
		}
		if s.At.IsZero() || (i>0 && !s.At.After(samples[i-1].At)) || (s.Players!=nil && *s.Players<0) { err=errors.New("Недопустимое измерение") }
	}
	if err!=nil {
		a.monitorBlocked[ident]=true
		a.monitorErrors[ident]="История диагностики повреждена; исходный файл не изменён"
		return
	}
	a.monitorHistory[ident]=samples
}

func (a *App) recordSample(ident string,s MonitorSample) {
	a.loadHistory(ident)
	h:=a.monitorHistory[ident]
	if len(h)>0 && s.At.Sub(h[len(h)-1].At)<monitorInterval { return }
	h=append(h,s)
	if len(h)>monitorLimit { h=append([]MonitorSample(nil),h[len(h)-monitorLimit:]...) }
	a.monitorHistory[ident]=h
	if a.monitorBlocked[ident] || !validID(ident) { return }
	if err:=a.writeHistory(ident,h);err!=nil {
		a.monitorErrors[ident]="Не удалось сохранить историю: "+err.Error()
	} else { delete(a.monitorErrors,ident) }
}

func (a *App) writeHistory(ident string,samples []MonitorSample) error {
	path:=a.monitorPath(ident)
	dir:=filepath.Dir(path)
	if err:=os.MkdirAll(dir,0700);err!=nil { return err }
	b,err:=json.Marshal(samples)
	if err!=nil { return err }
	f,err:=os.CreateTemp(dir,".monitor-*")
	if err!=nil { return err }
	defer os.Remove(f.Name())
	if _,err=f.Write(b);err==nil { err=f.Sync() }
	if closeErr:=f.Close();err==nil { err=closeErr }
	if err!=nil { return err }
	return os.Rename(f.Name(),path)
}
