package main

import (
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type MonitorSample struct {
	At time.Time `json:"at"`
	State string `json:"state"`
	Players *int `json:"players"`
}

type Monitor struct {
	Running bool `json:"running"`
	PID int `json:"pid,omitempty"`
	Uptime int64 `json:"uptime_seconds"`
	Memory *uint64 `json:"memory_bytes"`
	DiskFree *uint64 `json:"disk_free_bytes"`
	PortStatus string `json:"port_status"`
	GameStatus GameStatus `json:"game_status"`
	History []MonitorSample `json:"history"`
	SampledAt time.Time `json:"sampled_at"`
}

func (a *App) monitorAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method!="GET" {
		http.Error(w,"Метод запроса не поддерживается",405)
		return
	}
	parts:=strings.Split(strings.TrimPrefix(r.URL.Path,"/api/servers/"),"/")
	if len(parts)!=2 || parts[1]!="monitor" {
		http.Error(w,"Ресурс не найден",404)
		return
	}
	a.mu.Lock()
	var s Server
	for _, candidate:=range a.servers {
		if candidate.ID==parts[0] {
			s=candidate
			break
		}
	}
	rt:=a.running[s.ID]
	m:=Monitor{PortStatus:"not-checked",GameStatus:GameStatus{State:"not-checked"},SampledAt:time.Now().UTC()}
	if rt!=nil {
		m.Running,m.PID,m.Uptime=true,rt.cmd.Process.Pid,int64(time.Since(rt.started).Seconds())
	}
	a.mu.Unlock()
	if s.ID=="" {
		http.Error(w,"Сервер не найден",404)
		return
	}
	if free,err:=diskFree(s.Directory);err==nil {
		m.DiskFree=&free
	}
	if rt!=nil {
		if mem,err:=processMemory(m.PID);err==nil {
			m.Memory=&mem
		}
		if s.Game=="minecraft" && s.Port>0 {
			m.GameStatus,m.PortStatus=minecraftStatus(s.Port)
		}
		if s.Game=="cs2" && s.Port>0 { m.GameStatus=cs2Status(s.Port) }
		a.mu.Lock()
		current:=a.running[s.ID]==rt
		a.mu.Unlock()
		if !current {
			m.Running,m.PID,m.Uptime,m.Memory,m.PortStatus=false,0,0,nil,"not-checked"
			m.GameStatus=GameStatus{State:"not-checked"}
		}
	}
	a.mu.Lock()
	if a.running[s.ID]==rt {
		h:=a.monitorHistory[s.ID]
		if m.Running && (len(h)==0 || time.Since(h[len(h)-1].At)>=3*time.Second) {
			if len(h)>=20 { h=append([]MonitorSample(nil),h[len(h)-19:]...) }
			h=append(h,MonitorSample{At:m.SampledAt,State:m.GameStatus.State,Players:m.GameStatus.Players})
			if a.monitorHistory==nil { a.monitorHistory=make(map[string][]MonitorSample) }
			a.monitorHistory[s.ID]=h
		}
		m.History=append([]MonitorSample{},h...)
	}
	a.mu.Unlock()
	reply(w,m)
}

func localPortStatus(port int) string {
	address:=net.JoinHostPort("127.0.0.1",strconv.Itoa(port))
	conn,err:=net.DialTimeout("tcp4",address,250*time.Millisecond)
	if err!=nil { return "unreachable" }
	conn.Close()
	return "reachable"
}
