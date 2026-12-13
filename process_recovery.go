package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

const recoveryLimit=32<<10

type processEvidence struct {
	Start string `json:"start"`
	Image string `json:"image"`
	Boot string `json:"boot,omitempty"`
}

type recoveryRecord struct {
	Schema int `json:"schema"`
	Platform string `json:"platform"`
	Recorded time.Time `json:"recorded"`
	PID int `json:"pid,omitempty"`
	Evidence processEvidence `json:"evidence"`
}

type RecoveryState struct {
	State string `json:"state"`
	PID int `json:"pid,omitempty"`
	Blocked bool `json:"blocked"`
}

func (a *App) recoveryPath(ident string) string { return filepath.Join(a.root,ident+".process.json") }

func (a *App) readRecovery(ident string) (*recoveryRecord,error) {
	if !validID(ident) { return nil,nil }
	p:=a.recoveryPath(ident)
	st,err:=os.Lstat(p)
	if os.IsNotExist(err) { return nil,nil }
	if err!=nil { return nil,err }
	if !st.Mode().IsRegular() || st.Size()>recoveryLimit { return nil,errors.New("Недоступная запись процесса") }
	f,err:=os.Open(p)
	if err!=nil { return nil,err }
	defer f.Close()
	opened,err:=f.Stat()
	if err!=nil { return nil,err }
	if !os.SameFile(st,opened) { return nil,errors.New("Запись процесса изменилась") }
	b,err:=io.ReadAll(io.LimitReader(f,recoveryLimit+1))
	if err!=nil { return nil,err }
	var rec recoveryRecord
	if len(b)>recoveryLimit || json.Unmarshal(b,&rec)!=nil || rec.Schema!=1 || rec.Recorded.IsZero() ||
		rec.PID<0 || uint64(rec.PID)>uint64(1<<31-1) || rec.Platform=="" {
		return nil,errors.New("Повреждённая запись процесса")
	}
	return &rec,nil
}

// The durable intent is created before starting any child. A crash before
// identity capture therefore leaves a conservative, unresolved launch marker.
func (a *App) beginRecovery(ident string) (recoveryRecord,error) {
	rec:=recoveryRecord{Schema:1,Platform:runtime.GOOS,Recorded:time.Now().UTC()}
	if !validID(ident) { return rec,errors.New("Неверный идентификатор сервера") }
	b,err:=json.Marshal(rec)
	if err!=nil { return rec,err }
	f,err:=os.OpenFile(a.recoveryPath(ident),os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600)
	if err!=nil { return rec,err }
	if _,err=f.Write(b);err==nil { err=f.Sync() }
	if closeErr:=f.Close();err==nil { err=closeErr }
	// A partial marker is deliberately retained on error.
	return rec,err
}

func (a *App) saveRecovery(ident string,rec recoveryRecord) error {
	b,err:=json.Marshal(rec)
	if err!=nil { return err }
	if len(b)>recoveryLimit { return errors.New("Запись процесса слишком велика") }
	f,err:=os.CreateTemp(a.root,".process-*")
	if err!=nil { return err }
	defer os.Remove(f.Name())
	if _,err=f.Write(b);err==nil { err=f.Sync() }
	if closeErr:=f.Close();err==nil { err=closeErr }
	if err!=nil { return err }
	return os.Rename(f.Name(),a.recoveryPath(ident))
}

// classifyRecovery is read-only. Even an absent or different PID is not
// evidence that all descendants have stopped.
func classifyRecovery(rec recoveryRecord, current processEvidence, observation string) string {
	if rec.Platform!=runtime.GOOS || rec.PID<=0 { return "unknown" }
	if observation=="absent" { return "absent" }
	if observation!="observed" || rec.Evidence.Start=="" || rec.Evidence.Image=="" ||
		current.Start=="" || current.Image=="" { return "unknown" }
	if rec.Evidence.Boot!=current.Boot || rec.Evidence.Start!=current.Start || rec.Evidence.Image!=current.Image { return "different" }
	return "candidate"
}

func (a *App) recoveryState(s Server) RecoveryState {
	if a.running[s.ID]!=nil { return RecoveryState{State:"managed"} }
	rec,err:=a.readRecovery(s.ID)
	if err!=nil { return RecoveryState{State:"unavailable",Blocked:true} }
	if rec==nil { return RecoveryState{State:"none"} }
	out:=RecoveryState{State:"unknown",PID:rec.PID,Blocked:true}
	if rec.Platform==runtime.GOOS && rec.PID>0 {
		evidence,observation:=inspectProcess(rec.PID)
		out.State=classifyRecovery(*rec,evidence,observation)
	}
	return out
}

func (a *App) recoveryAPI(w http.ResponseWriter,r *http.Request,s Server) {
	state:=a.recoveryState(s)
	if r.Method==http.MethodGet { reply(w,state);return }
	if r.Method!=http.MethodPost { http.Error(w,"Метод запроса не поддерживается",405);return }
	if a.shuttingDown || a.running[s.ID]!=nil || a.restarts[s.ID]!=nil || state.State=="candidate" {
		http.Error(w,"Нельзя снять блокировку: процесс может оставаться активным",409);return
	}
	var req struct { ConfirmStopped bool `json:"confirm_stopped"` }
	if json.NewDecoder(http.MaxBytesReader(w,r.Body,4096)).Decode(&req)!=nil || !req.ConfirmStopped {
		http.Error(w,"Подтвердите завершение всех связанных процессов вручную",400);return
	}
	if state.Blocked {
		// Preserve the previous marker for manual inspection. No process is signalled.
		p:=a.recoveryPath(s.ID)
		st,err:=os.Lstat(p)
		if err!=nil || !st.Mode().IsRegular() {
			http.Error(w,"Запись недоступна или является ссылкой; проверьте хранилище вручную",409);return
		}
		if err:=os.Rename(p,p+".resolved-"+id());err!=nil {
			http.Error(w,"Не удалось сохранить прежнюю запись",500);return
		}
	}
	reply(w,a.recoveryState(s))
}
