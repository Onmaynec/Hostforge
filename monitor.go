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
	Memory *uint64 `json:"memory_bytes,omitempty"`
	DiskFree *uint64 `json:"disk_free_bytes,omitempty"`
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
	HistoryError string `json:"history_error,omitempty"`
	SampledAt time.Time `json:"sampled_at"`
}

func (a *App) monitorAPI(w http.ResponseWriter,r *http.Request) {
	if r.Method!="GET" { http.Error(w,"Метод запроса не поддерживается",405);return }
	parts:=strings.Split(strings.TrimPrefix(r.URL.Path,"/api/servers/"),"/")
	if len(parts)!=2 || parts[1]!="monitor" { http.Error(w,"Ресурс не найден",404);return }
	a.mu.Lock()
	var s Server
	for _,candidate:=range a.servers {
		if candidate.ID==parts[0] { s=candidate;break }
	}
	rt:=a.running[s.ID]
	a.mu.Unlock()
	if s.ID=="" { http.Error(w,"Сервер не найден",404);return }
	reply(w,a.collectMonitor(s,rt))
}

func (a *App) collectMonitor(s Server,rt *Runtime) Monitor {
	m:=Monitor{PortStatus:"not-checked",GameStatus:GameStatus{State:"not-checked"},SampledAt:time.Now().UTC(),History:[]MonitorSample{}}
	if free,err:=diskFree(s.Directory);err==nil { m.DiskFree=&free }
	if rt!=nil {
		m.Running,m.PID,m.Uptime=true,rt.cmd.Process.Pid,int64(time.Since(rt.started).Seconds())
		if mem,err:=processMemory(m.PID);err==nil { m.Memory=&mem }
		if s.Game=="minecraft" && s.Port>0 { m.GameStatus,m.PortStatus=minecraftStatus(s.Port) }
		if s.Game=="cs2" && s.Port>0 { m.GameStatus=cs2Status(s.Port) }
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	current:=false
	for _,candidate:=range a.servers {
		if candidate.ID==s.ID { current=true;break }
	}
	if !current || a.running[s.ID]!=rt {
		m.Running,m.PID,m.Uptime,m.Memory,m.PortStatus=false,0,0,nil,"not-checked"
		m.GameStatus=GameStatus{State:"not-checked"}
		return m
	}
	a.loadHistory(s.ID)
	if m.Running && !a.shuttingDown { a.recordSample(s.ID,MonitorSample{At:m.SampledAt,State:m.GameStatus.State,Players:m.GameStatus.Players,Memory:m.Memory,DiskFree:m.DiskFree}) }
	m.History=append([]MonitorSample{},a.monitorHistory[s.ID]...)
	m.HistoryError=a.monitorErrors[s.ID]
	return m
}

func (a *App) monitorScheduler() {
	ticker:=time.NewTicker(30*time.Second)
	defer ticker.Stop()
	for range ticker.C {
		a.mu.Lock()
		if a.shuttingDown { a.mu.Unlock();return }
		type target struct { server Server; rt *Runtime }
		targets:=[]target{}
		for _,s:=range a.servers {
			if rt:=a.running[s.ID];rt!=nil { targets=append(targets,target{s,rt}) }
		}
		a.mu.Unlock()
		for _,t:=range targets { a.collectMonitor(t.server,t.rt) }
	}
}

func localPortStatus(port int) string {
	address:=net.JoinHostPort("127.0.0.1",strconv.Itoa(port))
	conn,err:=net.DialTimeout("tcp4",address,250*time.Millisecond)
	if err!=nil { return "unreachable" }
	conn.Close()
	return "reachable"
}
