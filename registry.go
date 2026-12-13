package main

import (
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

func validID(value string) bool {
	b, err := hex.DecodeString(value)
	return err == nil && len(b) == 16 && value == strings.ToLower(value)
}

func defaults(s Server) Server {
	if s.RestartPolicy == "" {
		s.RestartPolicy = "never"
	}
	if s.RestartLimit == 0 {
		s.RestartLimit = 3
	}
	if s.RestartDelay == 0 {
		s.RestartDelay = 5
	}
	if s.StopTimeout == 0 {
		s.StopTimeout = 30
	}
	if s.BackupDirectory == "" {
		s.BackupDirectory = s.Directory
	}
	return s
}

func validateRecord(s *Server, checkFiles bool) error {
	*s = defaults(*s)
	s.Name = strings.TrimSpace(s.Name)
	if s.Name == "" || len(s.Name) > 128 || !filepath.IsAbs(s.Executable) || !filepath.IsAbs(s.Directory) || !filepath.IsAbs(s.BackupDirectory) || len(s.Args) > 128 || s.Port < 0 || s.Port > 65535 {
		return errors.New("Недопустимое название, путь, аргументы или порт")
	}
	if s.Game != "minecraft" && s.Game != "cs2" && s.Game != "custom" {
		return errors.New("Неподдерживаемая игра")
	}
	if !validMinecraftProfile(*s) { return errors.New("Недопустимый профиль Minecraft") }
	if s.RestartPolicy != "never" && s.RestartPolicy != "on-failure" && s.RestartPolicy != "always" {
		return errors.New("Недопустимая политика перезапуска")
	}
	if s.RestartLimit < 1 || s.RestartLimit > 20 || s.RestartDelay < 1 || s.RestartDelay > 300 || s.StopTimeout < 5 || s.StopTimeout > 300 {
		return errors.New("Лимит перезапусков: 1–20, задержка: 1–300 с, время ожидания остановки: 5–300 с")
	}
		if s.BackupKeep<0 || s.BackupKeep>100 { return errors.New("Хранение автоматических архивов: 0–100 копий") }
	if s.BackupInterval < 0 || s.BackupInterval > 720 {
		return errors.New("Интервал копирования: 0–720 часов")
	}
	if err:=validatePublicSettings(*s);err!=nil { return err }
    if !checkFiles {
		if s.BackupInterval > 0 {
			if _, err := time.Parse(time.RFC3339Nano, s.BackupScheduleFrom); err != nil {
				return errors.New("Недопустимая дата начала расписания копирования")
			}
		}
		return nil
	}
	for _, dir := range []string{s.Directory, s.BackupDirectory} {
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			return fmt.Errorf("Папка не существует: %s", dir)
		}
	}
	if st, err := os.Stat(s.Executable); err != nil || !st.Mode().IsRegular() {
		return errors.New("Исполняемый файл не существует")
	}
	return nil
}

func decodeRecord(w http.ResponseWriter, r *http.Request, s *Server) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
	if err := d.Decode(s); err != nil {
		return errors.New("Некорректная запись сервера")
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return errors.New("Ожидается одна запись JSON")
	}
	return validateRecord(s, true)
}

func (a *App) loadRegistry() error {
	p := filepath.Join(a.root, "servers.json")
	f, err := os.Open(p)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	const maxRegistry = 16 << 20
	b, err := io.ReadAll(io.LimitReader(f, maxRegistry+1))
	if err != nil {
		return err
	}
	if len(b) > maxRegistry {
		return errors.New("Размер реестра превышает 16 МиБ")
	}
	var records []Server
	if err := json.Unmarshal(b, &records); err != nil {
		return err
	}
	seen := make(map[string]bool)
	for i := range records {
		s := &records[i]
		if !validID(s.ID) || seen[s.ID] {
			return errors.New("Некорректный или повторяющийся идентификатор сервера")
		}
		seen[s.ID] = true
		if err := validateRecord(s, false); err != nil {
			return fmt.Errorf("Сервер %s: %w", s.ID, err)
		}
	}
	for _,s:=range records { if err:=publicPortConflict(records,s);err!=nil { return fmt.Errorf("Сервер %s: %w",s.ID,err) } }
    a.servers = records
	return nil
}

func (a *App) busy(s Server) bool {
	if a.running[s.ID] != nil || a.restarts[s.ID] != nil || a.recoveryState(s).Blocked || packagePending(s) {
		return true
	}
	for _,job:=range a.jobs {
		if ((job.Kind=="update" && job.ServerID==s.ID) || (job.Kind=="cs2-stage" && job.SourceServerID==s.ID)) && (job.State=="running" || job.State=="cancelling") { return true }
	}
	j := a.backups[s.ID]
	return j != nil && j.State == "running"
}

func (a *App) registryAPI(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case "GET":
		type item struct {
			Server
            PublicStatus PublicState `json:"public_status"`
			Recovery RecoveryState `json:"recovery"`
			PackagePending bool `json:"package_pending"`
			Running bool `json:"running"`
			Stopping bool `json:"stopping"`
			StopOverdue bool `json:"stop_overdue"`
			Restarting bool `json:"restarting"`
			RestartAttempt int `json:"restart_attempt"`
			RestartAt string `json:"restart_at,omitempty"`
			StartedAt string `json:"started_at,omitempty"`
			PID int `json:"pid,omitempty"`
			Supervision string `json:"supervision,omitempty"`
			BackupBusy bool `json:"backup_busy"`
			UpdateBusy bool `json:"update_busy"`
			CanUpdate bool `json:"can_update"`
			CanStageCS2 bool `json:"can_stage_cs2"`
			LastExit string `json:"last_exit,omitempty"`
		}
		out := []item{}
		for _, s := range a.servers {
			it := item{Server: defaults(s), LastExit: a.lastExit[s.ID], Recovery:a.recoveryState(s), PackagePending:packagePending(s)}
			if rt := a.running[s.ID]; rt != nil {
				it.Running, it.Stopping, it.PID = true, rt.stopping, rt.cmd.Process.Pid
				it.StopOverdue = rt.stopping && !rt.deadline.IsZero() && time.Now().After(rt.deadline)
				it.StartedAt, it.RestartAttempt = rt.started.Format(time.RFC3339), rt.attempt
				it.Supervision = rt.supervision
			}
			if task := a.restarts[s.ID]; task != nil {
				it.Restarting, it.RestartAttempt, it.RestartAt = true, task.attempt, task.at.Format(time.RFC3339)
			}
			if job := a.backups[s.ID]; job != nil {
				it.BackupBusy = job.State == "running"
			}
			for _,job:=range a.jobs {
				if ((job.Kind=="update" && job.ServerID==s.ID) || (job.Kind=="cs2-stage" && job.SourceServerID==s.ID)) && (job.State=="running" || job.State=="cancelling") { it.UpdateBusy=true;break }
			}
			it.PublicStatus=a.publicState(s)
            it.CanUpdate=a.managedMinecraft(s)
			it.CanStageCS2=a.managedCS2(s)
			out = append(out, it)
		}
		reply(w, out)
	case "POST":
		var s Server
		if err := decodeRecord(w, r, &s); err != nil {
			http.Error(w, "Ошибка: "+err.Error(), 400)
			return
		}
		s.ID, s.Version = id(), ""
        s.Public=nil
        if err:=publicPortConflict(a.servers,s);err!=nil { http.Error(w,err.Error(),409);return }
		s.PreviousJar,s.PreviousVersion="",""
		setBackupSchedule(&s, Server{}, time.Now())
		a.servers = append(a.servers, s)
		if err := a.save(); err != nil {
			a.servers = a.servers[:len(a.servers)-1]
			http.Error(w, "Ошибка: "+err.Error(), 500)
			return
		}
		reply(w, s)
	default:
		http.Error(w, "Метод запроса не поддерживается", 405)
	}
}

func (a *App) recordAPI(w http.ResponseWriter, r *http.Request, i int) {
	old := a.servers[i]
	if r.Method == "GET" {
		reply(w, defaults(old))
		return
	}
	if r.Method != "PUT" && r.Method != "DELETE" {
		http.Error(w, "Метод запроса не поддерживается", 405)
		return
	}
	if a.busy(old) {
		http.Error(w, "Сначала остановите сервер и дождитесь завершения операций с файлами", 409)
		return
	}
	if r.Method == "PUT" {
		var s Server
		if err := decodeRecord(w, r, &s); err != nil {
			http.Error(w, "Ошибка: "+err.Error(), 400)
			return
		}
		s.ID, s.Version = old.ID, old.Version
        s.Public=old.Public
        if old.Public!=nil && (s.MinecraftProfile!=old.MinecraftProfile || s.Game!=old.Game || s.Port!=old.Port || s.Directory!=old.Directory || s.Executable!=old.Executable || strings.Join(s.Args,"\x00")!=strings.Join(old.Args,"\x00")) {
            http.Error(w,"Сначала отключите внешний туннель и сбросьте привязку публичного шлюза",409);return
        }
        if err:=publicPortConflict(a.servers,s);err!=nil { http.Error(w,err.Error(),409);return }
		setBackupSchedule(&s, defaults(old), time.Now())
		s.PreviousJar,s.PreviousVersion=old.PreviousJar,old.PreviousVersion
		if s.MinecraftProfile != old.MinecraftProfile && (s.MinecraftProfile=="paper" || s.MinecraftProfile=="fabric" || old.MinecraftProfile=="paper" || old.MinecraftProfile=="fabric") {
			s.Version,s.PreviousJar,s.PreviousVersion = "","",""
		}
		if s.Game != old.Game || (s.Game != "minecraft" && s.Executable != old.Executable) || s.Directory != old.Directory || jarName(s.Args)!=jarName(old.Args) {
			s.Version,s.PreviousJar,s.PreviousVersion = "","",""
		}
		a.servers[i] = s
		if err := a.save(); err != nil {
			a.servers[i] = old
			http.Error(w, "Ошибка: "+err.Error(), 500)
			return
		}
		if s.BackupScheduleFrom != old.BackupScheduleFrom { delete(a.backupRetry, s.ID) }
		reply(w, s)
		return
	}
	if old.Public!=nil { http.Error(w,"Перед удалением записи выключите внешний туннель и сбросьте привязку шлюза",409);return }
    previous := a.servers
	next := append([]Server{}, previous[:i]...)
	next = append(next, previous[i+1:]...)
	a.servers = next
	if err := a.save(); err != nil {
		a.servers = previous
		http.Error(w, "Ошибка: "+err.Error(), 500)
		return
	}
	delete(a.lastExit, old.ID)
	delete(a.backups, old.ID)
	delete(a.backupRetry, old.ID)
	delete(a.monitorHistory,old.ID)
	delete(a.monitorErrors,old.ID)
	delete(a.monitorBlocked,old.ID)
	reply(w, map[string]bool{"ok": true})
}
