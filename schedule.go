package main

import "time"

func setBackupSchedule(s *Server, old Server, now time.Time) {
	s.BackupScheduleFrom = old.BackupScheduleFrom
	if s.BackupInterval == 0 {
		s.BackupScheduleFrom = ""
	} else if s.BackupInterval != old.BackupInterval || s.BackupDirectory != old.BackupDirectory || s.BackupScheduleFrom == "" {
		s.BackupScheduleFrom = now.UTC().Format(time.RFC3339Nano)
	}
}

func nextBackup(s Server, files []BackupFile) *time.Time {
	if s.BackupInterval == 0 {
		return nil
	}
	start, _ := time.Parse(time.RFC3339Nano, s.BackupScheduleFrom)
	for _, f := range files {
		if t, err := time.Parse(time.RFC3339, f.Created); err == nil && t.After(start) {
			start = t
		}
	}
	due := start.Add(time.Duration(s.BackupInterval)*time.Hour)
	return &due
}

func retryAt(t time.Time) *time.Time {
	if t.IsZero() || !t.After(time.Now()) {
		return nil
	}
	return &t
}

func (a *App) backupScheduler() {
	ticker := time.NewTicker(30*time.Second)
	defer ticker.Stop()
	for {
		a.scheduleBackups(time.Now())
		a.mu.Lock()
		closing := a.shuttingDown
		a.mu.Unlock()
		if closing {
			return
		}
		<-ticker.C
	}
}

func (a *App) scheduleBackups(now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.shuttingDown {
		return
	}
	for _, s := range a.servers {
		if s.BackupInterval == 0 || a.busy(s) || a.storageConflict(s) || now.Before(a.backupRetry[s.ID]) {
			continue
		}
		files, err := a.backupList(s)
		if err == nil {
			due := nextBackup(s, files)
			if due == nil || now.Before(*due) {
				continue
			}
			_, err = a.startBackup(s, true)
		}
		if a.backupRetry == nil {
			a.backupRetry = make(map[string]time.Time)
		}
		a.backupRetry[s.ID] = now.Add(15*time.Minute)
		if err != nil {
			if a.backups == nil {
				a.backups = make(map[string]*BackupJob)
			}
			a.backups[s.ID] = &BackupJob{State:"failed", Kind:"backup", Automatic:true, Error:"Ошибка резервного копирования по расписанию: "+err.Error()}
			continue
		}
		return
	}
}
