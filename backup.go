package main

import (
	"context"
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const maxBackupBytes int64 = 128 << 30
const maxBackupEntries = 200000

type BackupJob struct {
	State string `json:"state"`
	Kind string `json:"kind"`
	Path string `json:"path,omitempty"`
	Bytes int64 `json:"bytes"`
	Files int `json:"files"`
	Error string `json:"error,omitempty"`
	Source string `json:"-"`
	Automatic bool `json:"automatic,omitempty"`
	Warning string `json:"warning,omitempty"`
	Pruned int `json:"pruned,omitempty"`
	FinishedAt string `json:"finished_at,omitempty"`
}

type BackupFile struct {
	ID string `json:"id"`
	Path string `json:"path"`
	Size int64 `json:"size"`
	Created string `json:"created"`
	Automatic bool `json:"automatic,omitempty"`
	Health string `json:"health"`
	LastCheck *ArchiveHealth `json:"last_check,omitempty"`
}

func canonicalPath(path string) (string,error) {
	abs,err := filepath.Abs(path)
	if err != nil {
		return "",err
	}
	resolved,err := filepath.EvalSymlinks(abs)
	if err == nil {
		return resolved,nil
	}
	if !os.IsNotExist(err) {
		return "",err
	}
	parent := filepath.Dir(abs)
	if parent == abs {
		return "",err
	}
	resolved,err = canonicalPath(parent)
	if err != nil {
		return "",err
	}
	return filepath.Join(resolved,filepath.Base(abs)),nil
}

func containsPath(parent, child string) bool {
	a,err := canonicalPath(parent)
	if err != nil {
		a,err = filepath.Abs(parent)
	}
	if err != nil {
		return false
	}
	b,err := canonicalPath(child)
	if err != nil {
		b,err = filepath.Abs(child)
	}
	if err != nil {
		return false
	}
	rel,err := filepath.Rel(a,b)
	return err == nil && filepath.IsLocal(rel)
}

func overlap(a, b string) bool {
	return containsPath(a, b) || containsPath(b, a)
}

func (a *App) storageConflict(s Server) bool {
	s = defaults(s)
	for _, job := range a.jobs {
		if (job.State == "running" || job.State == "cancelling") && (overlap(s.BackupDirectory,job.Directory) || (job.SourceDirectory!="" && overlap(s.BackupDirectory,job.SourceDirectory))) {
			return true
		}
	}
	for _, other := range a.servers {
		if other.ID == s.ID {
			continue
		}
		other = defaults(other)
		if a.running[other.ID] != nil || a.restarts[other.ID] != nil || a.recoveryState(other).Blocked || packagePending(other) {
			if overlap(s.BackupDirectory, other.Directory) || overlap(s.BackupDirectory, other.BackupDirectory) {
				return true
			}
		}
	}
	for _, job := range a.backups {
		if job.State == "running" {
			return true
		}
	}
	return false
}

func (a *App) launchConflict(s Server) bool {
	for _, job := range a.jobs {
		if (job.State == "running" || job.State == "cancelling") && (overlap(s.Directory,job.Directory) || (job.SourceDirectory!="" && overlap(s.Directory,job.SourceDirectory))) {
			return true
		}
	}
	for _, other := range a.servers {
		if other.ID != s.ID && (a.running[other.ID] != nil || a.restarts[other.ID] != nil || a.recoveryState(other).Blocked || packagePending(other)) && overlap(s.Directory, other.Directory) {
			return true
		}
	}
	for _, job := range a.backups {
		if job.State == "running" && (overlap(defaults(s).BackupDirectory, job.Source) || overlap(s.Directory, job.Source) || overlap(s.Directory, job.Path)) {
			return true
		}
	}
	return false
}

func (a *App) backupList(s Server) ([]BackupFile, error) {
	dir := filepath.Join(a.root, "backups", s.ID)
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return []BackupFile{}, nil
	}
	if err != nil {
		return nil, err
	}
	files := []BackupFile{}
	root,rootErr:=a.openBackupRoot(s.ID)
	if rootErr==nil { defer root.Close() }
	for _, entry := range entries {
		ident := strings.TrimSuffix(entry.Name(), ".zip")
		if !strings.HasSuffix(entry.Name(), ".zip") || !validID(ident) {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		health:="unavailable"
		var last *ArchiveHealth
		if rootErr==nil { health,last=archiveHealth(root,ident,info) }
		files=append(files,BackupFile{ID:ident,Path:filepath.Join(dir,entry.Name()),Size:info.Size(),Created:info.ModTime().UTC().Format(time.RFC3339Nano),Automatic:rootErr==nil && isAutomatic(root,ident),Health:health,LastCheck:last})
	}
	sort.Slice(files,func(i,j int)bool{
		a,_:=time.Parse(time.RFC3339Nano,files[i].Created)
		b,_:=time.Parse(time.RFC3339Nano,files[j].Created)
		if a.Equal(b) { return files[i].ID>files[j].ID }
		return a.After(b)
	})
	return files, nil
}

func (a *App) backupAPI(w http.ResponseWriter, r *http.Request, s Server, action string) {
	s = defaults(s)
	if action == "backups" && r.Method == "GET" {
		files, err := a.backupList(s)
		if err != nil {
			http.Error(w, "Ошибка: "+err.Error(), 500)
			return
		}
		var total int64
		for _,f:=range files { total+=f.Size }
		reply(w, map[string]any{"total_bytes":total,"keep_automatic":s.BackupKeep,"backups":files, "job":a.backups[s.ID], "source":s.BackupDirectory, "next_backup":nextBackup(s, files), "retry_at":retryAt(a.backupRetry[s.ID])})
		return
	}
	if r.Method != "POST" && !(action=="backups" && r.Method=="DELETE") {
		http.Error(w, "Метод запроса не поддерживается", 405)
		return
	}
	if a.shuttingDown || a.busy(s) || a.storageConflict(s) {
		http.Error(w, "Сначала остановите затронутые серверы и дождитесь завершения операций с файлами", 409)
		return
	}
	if action=="backups" && r.Method=="DELETE" {
		a.deleteBackup(w,r,s)
		return
	}
	if action == "backups" {
		j, err := a.startBackup(s, false)
		if err != nil {
			http.Error(w, "Ошибка: "+err.Error(), 400)
			return
		}
		reply(w, j)
		return
	}
	var req struct { ID string `json:"id"` }
	if json.NewDecoder(http.MaxBytesReader(w,r.Body,4096)).Decode(&req) != nil || !validID(req.ID) {
		http.Error(w, "Неверный идентификатор резервной копии", 400)
		return
	}
	source := filepath.Join(a.root, "backups", s.ID, req.ID+".zip")
	if st, err := os.Lstat(source); err != nil || !st.Mode().IsRegular() {
		http.Error(w, "Резервная копия не найдена", 404)
		return
	}
	if action == "verify-backup" {
		reply(w, a.queueBackup(s, "verify", source, source, false))
		return
	}
	dest := filepath.Join(a.root, "restored", s.ID, id())
	j := a.queueBackup(s, "restore", source, dest, false)
	reply(w,j)
}

func (a *App) startBackup(s Server, automatic bool) (*BackupJob, error) {
	source, err := filepath.EvalSymlinks(defaults(s).BackupDirectory)
	if err != nil {
		return nil, errors.New("Папка для резервного копирования не существует")
	}
	if st, err := os.Stat(source); err != nil || !st.IsDir() {
		return nil, errors.New("Источником резервной копии должна быть папка")
	}
	if containsPath(source, filepath.Join(a.root,"backups")) || containsPath(source, filepath.Join(a.root,"restored")) {
		return nil, errors.New("Папка для копирования содержит хранилище Hostforge; выберите более конкретную папку")
	}
	dest := filepath.Join(a.root, "backups", s.ID, id()+".zip")
	return a.queueBackup(s, "backup", source, dest, automatic), nil
}

func (a *App) queueBackup(s Server, kind, source, dest string, automatic bool) *BackupJob {
	j := &BackupJob{State:"running", Kind:kind, Path:dest, Source:source, Automatic:automatic}
	if a.backups == nil {
		a.backups = make(map[string]*BackupJob)
	}
	a.backups[s.ID] = j
	go a.runBackup(j, source, dest)
	return j
}

func (a *App) runBackup(job *BackupJob, source, dest string) {
	progress := func(bytes int64, files int) {
		a.mu.Lock()
		job.Bytes, job.Files = bytes, files
		a.mu.Unlock()
	}
	var err, healthErr error
	if job.Kind == "backup" {
		err = createBackup(source,dest,progress)
	} else if job.Kind == "verify" {
		err, healthErr = a.verifyBackup(source,progress)
	} else {
		err = restoreBackup(source,dest,progress)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	job.FinishedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if healthErr!=nil { job.Warning="Результат проверки не сохранён: "+healthErr.Error() }
	if err != nil {
		job.State, job.Error = "failed", "Ошибка операции с файлами: "+err.Error()
		if job.Automatic {
			for ident, current := range a.backups {
				if current == job {
					if a.backupRetry == nil { a.backupRetry = make(map[string]time.Time) }
					a.backupRetry[ident] = time.Now().Add(15*time.Minute)
				}
			}
		}
	} else {
		job.State = "complete"
		if job.Kind == "backup" {
			for ident, current := range a.backups {
				if current==job {
					delete(a.backupRetry,ident)
					if job.Automatic {
						for _,s:=range a.servers {
							if s.ID!=ident { continue }
							if err:=a.markAutomatic(s,archiveID(dest));err!=nil {
								job.Warning="Копия создана, но не отмечена для ротации: "+err.Error()
							} else {
								job.Pruned,err=a.pruneAutomatic(s,archiveID(dest))
								if err!=nil { job.Warning="Копия создана, ротация выполнена не полностью: "+err.Error() }
							}
							break
						}
					}
				}
			}
		}
	}
}

func measureBackup(source string) (uint64,error) {
	var size uint64
	var count int
	err := filepath.WalkDir(source,func(path string,d os.DirEntry,walkErr error) error {
		if walkErr != nil { return walkErr }
		info,err := d.Info()
		if err != nil { return err }
		if !info.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("Неподдерживаемый тип файла: %s",path)
		}
		if count >= maxBackupEntries { return errors.New("Превышен лимит количества элементов резервной копии") }
		count++
		if info.Mode().IsRegular() {
			if uint64(info.Size()) > uint64(maxBackupBytes)-size { return errors.New("Превышен лимит размера резервной копии") }
			size += uint64(info.Size())
		}
		return nil
	})
	return size,err
}

func createBackup(source, dest string, progress func(int64,int)) error {
	return createBackupContext(context.Background(),source,dest,progress)
}

type cancelledReader struct { ctx context.Context; reader io.Reader }
func (r cancelledReader) Read(p []byte) (int,error) {
	if err:=r.ctx.Err();err!=nil { return 0,err }
	return r.reader.Read(p)
}

func createBackupContext(ctx context.Context,source,dest string,progress func(int64,int)) error {
	if err:=ctx.Err();err!=nil { return err }
	resolved,err := canonicalPath(source)
	if err != nil { return err }
	source = resolved
	resolved,err = canonicalPath(dest)
	if err != nil { return err }
	dest = resolved
	if containsPath(source,dest) {
		return errors.New("Архив нельзя создавать внутри копируемой папки")
	}
	if err := os.MkdirAll(filepath.Dir(dest),0700); err != nil {
		return err
	}
	size,err := measureBackup(source)
	if err != nil { return err }
	if err := requireSpace(filepath.Dir(dest),size+size/100+(16<<20)); err != nil { return err }
	f, err := os.OpenFile(dest+".part",os.O_WRONLY|os.O_CREATE|os.O_EXCL,0600)
	if err != nil {
		return err
	}
	defer os.Remove(dest+".part")
	defer f.Close()
	z := zip.NewWriter(f)
	var bytes int64
	var files int
	err = filepath.WalkDir(source, func(path string, d os.DirEntry, walkErr error) error {
		if ctx.Err()!=nil { return ctx.Err() }
		if walkErr != nil {
			return walkErr
		}
		if path == source {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("Неподдерживаемый тип файла: %s", path)
		}
		if files >= maxBackupEntries || (!info.IsDir() && info.Size() > maxBackupBytes-bytes) {
			return errors.New("Превышен лимит размера или количества элементов резервной копии")
		}
		rel, err := filepath.Rel(source,path)
		if err != nil || !filepath.IsLocal(rel) {
			return errors.New("Неверный путь в резервной копии")
		}
		h, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		h.Name = filepath.ToSlash(rel)
		if info.IsDir() {
			h.Name += "/"
		} else {
			h.Method = zip.Deflate
		}
		w, err := z.CreateHeader(h)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			src, err := os.Open(path)
			if err != nil {
				return err
			}
			n, err := io.Copy(w,io.LimitReader(cancelledReader{ctx,src},info.Size()+1))
			src.Close()
			if err != nil {
				return err
			}
			if n != info.Size() {
				return fmt.Errorf("Файл изменился во время копирования: %s",path)
			}
			bytes += n
		}
		files++
		progress(bytes,files)
		return nil
	})
	closeErr := z.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err:=ctx.Err();err!=nil { return err }
	// Do not publish an archive that fails the same namespace checks as restore.
	zcheck, err := zip.OpenReader(dest+".part")
	if err != nil {
		if zcheck != nil { zcheck.Close() }
		return err
	}
	_, err = validateArchive(&zcheck.Reader)
	closeErr = zcheck.Close()
	if err != nil { return err }
	if closeErr != nil { return closeErr }
	if err := ctx.Err(); err != nil { return err }
	return os.Rename(dest+".part",dest)
}

func restoreBackup(source,dest string,progress func(int64,int)) error {
	return restoreBackupContext(context.Background(),source,dest,progress)
}

func restoreBackupContext(ctx context.Context,source,dest string,progress func(int64,int)) error {
	if err:=ctx.Err();err!=nil { return err }
	z, err := zip.OpenReader(source)
	if z != nil {
		defer z.Close()
	}
	if err != nil {
		return err
	}
	declared, err := validateArchive(&z.Reader)
	if err != nil { return err }
	if err := ctx.Err(); err != nil { return err }
	if err := os.MkdirAll(filepath.Dir(dest),0700); err != nil {
		return err
	}
	if err := requireSpace(filepath.Dir(dest),declared+(16<<20)); err != nil { return err }
	if err := os.Mkdir(dest,0700); err != nil {
		return err
	}
	success := false
	defer func(){ if !success { os.RemoveAll(dest) } }()
	var bytes int64
	for i, entry := range z.File {
		if err:=ctx.Err();err!=nil { return err }
		path := filepath.Join(dest, filepath.FromSlash(entry.Name))
		if entry.Mode().IsDir() {
			if err := os.MkdirAll(path,0700); err != nil {
				return err
			}
		} else {
			if err := os.MkdirAll(filepath.Dir(path),0700); err != nil {
				return err
			}
			src, err := entry.Open()
			if err != nil {
				return err
			}
			f, err := os.OpenFile(path,os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600|entry.Mode().Perm()&0100)
			if err != nil {
				src.Close()
				return err
			}
			h := crc32.NewIEEE()
			n, err := io.Copy(io.MultiWriter(f,h),io.LimitReader(cancelledReader{ctx,src},int64(entry.UncompressedSize64)+1))
			src.Close()
			closeErr := f.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
			if uint64(n) != entry.UncompressedSize64 || h.Sum32() != entry.CRC32 {
				return errors.New("Размер или CRC32 содержимого архива не совпадает с заявленным")
			}
			bytes += n
		}
		progress(bytes,i+1)
	}
	if err:=ctx.Err();err!=nil { return err }
	success = true
	return nil
}

func (a *App) deleteBackup(w http.ResponseWriter,r *http.Request,s Server) {
	var req struct { ID string `json:"id"`; Confirm bool `json:"confirm"` }
	if json.NewDecoder(http.MaxBytesReader(w,r.Body,4096)).Decode(&req)!=nil || !validID(req.ID) || !req.Confirm {
		http.Error(w,"Подтвердите удаление выбранного архива",400)
		return
	}
	files,err:=a.backupList(s)
	if err!=nil { http.Error(w,"Ошибка чтения архивов: "+err.Error(),500);return }
	if len(files)<2 { http.Error(w,"Последнюю резервную копию удалять нельзя",409);return }
	root,err:=a.openBackupRoot(s.ID)
	if err!=nil { http.Error(w,"Не удалось открыть хранилище архивов",400);return }
	defer root.Close()
	name:=req.ID+".zip"
	if _,exists,err:=regularSize(root,name);err!=nil || !exists {
		http.Error(w,"Архив не найден или является ссылкой",404)
		return
	}
	if err:=removeArchive(root,req.ID);err!=nil { http.Error(w,"Не удалось удалить архив: "+err.Error(),500);return }
	reply(w,map[string]bool{"ok":true})
}
