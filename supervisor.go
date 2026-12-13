package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

type Runtime struct {
    publicError string
	cmd          *exec.Cmd
	output       *rotatingLog
	stdin        io.WriteCloser
	tree         processTree
	supervision  string
	started      time.Time
	deadline     time.Time
	attempt      int
	stopping     bool
}

type RestartTask struct {
	timer   *time.Timer
	at      time.Time
	attempt int
}

func (a *App) setExit(serverID, message string) {
	if a.lastExit == nil {
		a.lastExit = make(map[string]string)
	}
	a.lastExit[serverID] = message
}

func (a *App) startServer(s Server, attempt int) error {
	if a.shuttingDown || a.busy(s) || a.launchConflict(s) {
		return errors.New("Сервер уже запущен или занят другой операцией")
	}
	if err:=publicPortConflict(a.servers,s);err!=nil { return err }
	if err := checkPort(s.Game, s.Port); err != nil {
		return err
	}
	l, err := openRotatingLog(filepath.Join(a.root, s.ID+".log"), logLimit, logHistory)
	if err != nil {
		return err
	}
	publicError:=""
    if s.Game=="minecraft" {
        if err:=a.publicStartupError(s);err!=nil { publicError=err.Error() }
    }
    cmd := exec.Command(s.Executable, s.Args...)
	cmd.Dir = s.Directory
	cmd.Stdout, cmd.Stderr = l, l
	cmd.WaitDelay = 3 * time.Second
	prepareProcess(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		l.Close()
		return err
	}
	rec, err := a.beginRecovery(s.ID)
	if err != nil { stdin.Close(); l.Close(); return fmt.Errorf("Не удалось записать намерение запуска: %w",err) }
	if err := cmd.Start(); err != nil {
		os.Remove(a.recoveryPath(s.ID))
		stdin.Close()
		l.Close()
		return err
	}
	tree, warning := attachProcess(cmd)
	rec.PID=cmd.Process.Pid
	if ev,state:=inspectProcess(rec.PID);state=="observed" { rec.Evidence=ev }
	if err:=a.saveRecovery(s.ID,rec);err!=nil { fmt.Fprintf(l,"\\n[hostforge] Не удалось сохранить идентичность процесса: %v\\n",err) }
	rt := &Runtime{publicError:publicError,cmd: cmd, output: l, stdin: stdin, tree: tree, started: time.Now(), attempt: attempt, supervision: tree.label()}
	if warning != nil {
		rt.supervision = "Только основной процесс: " + warning.Error()
		fmt.Fprintf(l, "\n[hostforge] %s\n", rt.supervision)
	}
	if a.running == nil {
		a.running = make(map[string]*Runtime)
	}
	a.running[s.ID] = rt
	if attempt == 0 {
		delete(a.lastExit, s.ID)
	}
	go a.waitServer(s, rt)
	return nil
}

func (a *App) waitServer(s Server, rt *Runtime) {
	err := rt.cmd.Wait()
	a.mu.Lock()
	defer a.mu.Unlock()
	rt.tree.close()
	rt.output.Close()
	if a.running[s.ID] != rt {
		return
	}
	a.disablePublic(s.ID)
    delete(a.running, s.ID)
	markerErr:=os.Remove(a.recoveryPath(s.ID))
	exit := "Процесс завершился штатно"
	if err != nil {
		exit = fmt.Sprintf("Процесс завершился с ошибкой: %v", err)
	}
	if markerErr!=nil && !os.IsNotExist(markerErr) { exit += "; не удалось удалить запись процесса" }
	a.setExit(s.ID, exit)
	s = defaults(s)
	if !a.shuttingDown && !rt.stopping && (s.RestartPolicy == "always" || (s.RestartPolicy == "on-failure" && err != nil)) {
		a.scheduleRestart(s, rt.attempt+1)
	}
}

func (a *App) scheduleRestart(s Server, attempt int) {
	s = defaults(s)
	if attempt > s.RestartLimit {
		a.setExit(s.ID, a.lastExit[s.ID]+"; достигнут лимит перезапусков")
		return
	}
	if a.restarts == nil {
		a.restarts = make(map[string]*RestartTask)
	}
	delay := time.Duration(s.RestartDelay) * time.Second
	task := &RestartTask{at: time.Now().Add(delay), attempt: attempt}
	a.restarts[s.ID] = task
	task.timer = time.AfterFunc(delay, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.restarts[s.ID] != task {
			return
		}
		delete(a.restarts, s.ID)
		if err := a.startServer(s, attempt); err != nil {
			a.setExit(s.ID, "Ошибка перезапуска: "+err.Error())
			a.scheduleRestart(s, attempt+1)
		}
	})
}

func (a *App) processAPI(w http.ResponseWriter, s Server, action string) {
	if action == "start" {
		if err := a.startServer(s, 0); err != nil {
			http.Error(w, "Ошибка: "+err.Error(), 409)
			return
		}
		reply(w, map[string]bool{"ok": true})
		return
	}
	if a.recoveryState(s).Blocked { http.Error(w,"Оставшийся процесс не управляется Hostforge; проверьте его вручную",409);return }
	a.disablePublic(s.ID)
    if task := a.restarts[s.ID]; task != nil {
		task.timer.Stop()
		delete(a.restarts, s.ID)
		a.setExit(s.ID, "Автоматический перезапуск отменён")
		reply(w, map[string]bool{"ok": true})
		return
	}
	if rt := a.running[s.ID]; rt != nil {
		if action == "force-stop" {
			rt.stopping = true
			if err := rt.tree.kill(rt.cmd.Process); err != nil {
				http.Error(w, "Ошибка: "+err.Error(), 409)
				return
			}
		} else if !rt.stopping {
			command := ""
			switch s.Game {
			case "minecraft":
				command = "stop"
			case "cs2":
				command = "quit"
			}
			if command == "" {
				http.Error(w, "Для этой игры нет команды штатной остановки; используйте принудительное завершение", 400)
				return
			}
			if _, err := io.WriteString(rt.stdin, command+"\n"); err != nil {
				http.Error(w, "Ошибка: "+err.Error(), 409)
				return
			}
			rt.stopping = true
			rt.deadline = time.Now().Add(time.Duration(defaults(s).StopTimeout) * time.Second)
		}
	}
	reply(w, map[string]bool{"ok": true})
}

func (a *App) beginShutdown() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.shuttingDown = true
    for _,g:=range a.publicGateways { g.disable() }
	for serverID, task := range a.restarts {
		task.timer.Stop()
		delete(a.restarts, serverID)
	}
	for _, job := range a.jobs {
		if job.State == "running" {
			job.State = "cancelling"
			job.cancel()
		}
	}
	for _, s := range a.servers {
		rt := a.running[s.ID]
		if rt == nil || rt.stopping {
			continue
		}
		command := ""
		if s.Game == "minecraft" {
			command = "stop"
		} else if s.Game == "cs2" {
			command = "quit"
		}
		if command != "" {
			if _, err := io.WriteString(rt.stdin, command+"\n"); err == nil {
				rt.stopping = true
				rt.deadline = time.Now().Add(time.Duration(defaults(s).StopTimeout)*time.Second)
			}
		}
	}
	log.Println("Запрошено завершение Hostforge. Ожидаем процессы и операции с файлами. Оставшиеся процессы остановите в панели; повторное нажатие Ctrl+C немедленно завершит программу.")
}
