package main

import (
	"encoding/json"
	"net/http"
	"runtime"
	"time"
)

// The report uses an explicit allowlist; never serialize Server, jobs or logs.
func (a *App) diagnosticsAPI(w http.ResponseWriter, r *http.Request, s Server) {
	if r.Method != http.MethodPost {
		http.Error(w, "Метод запроса не поддерживается", 405)
		return
	}
	var req struct {
		Platform bool `json:"platform"`
		State bool `json:"state"`
		Archives bool `json:"archives"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w,r.Body,4096))
	d.DisallowUnknownFields()
	if err := d.Decode(&req); err != nil || (!req.Platform && !req.State && !req.Archives) {
		http.Error(w, "Выберите данные для диагностики", 400)
		return
	}
	result := map[string]any{"schema":1,"generated_at":time.Now().UTC().Format(time.RFC3339)}
	if req.Platform {
		result["platform"] = map[string]string{"os":runtime.GOOS,"architecture":runtime.GOARCH,"go":runtime.Version()}
	}
	if req.State {
		game := s.Game
		if game != "minecraft" && game != "cs2" { game = "custom" }
		result["state"] = map[string]any{"game":game,"running":a.running[s.ID]!=nil,"restart_pending":a.restarts[s.ID]!=nil,"busy":a.busy(s)}
	}
	if req.Archives {
		files, err := a.backupList(s)
		if err != nil {
			http.Error(w, "Не удалось прочитать список архивов", 500)
			return
		}
		var total int64
		health:=map[string]int{"passed":0,"failed":0,"changed":0,"unchecked":0,"unavailable":0}
		for _, f := range files { total += f.Size; health[f.Health]++ }
		result["archives"] = map[string]any{"count":len(files),"total_bytes":total,"health":health}
	}
	reply(w,result)
}
