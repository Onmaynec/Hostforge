package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

const manifestURL = "https://piston-meta.mojang.com/mc/game/version_manifest_v2.json"
const steamURL = "https://steamcdn-a.akamaihd.net/client/installer/steamcmd.zip"
const maxJarSize = 1024 * 1024 * 1024

type InstallRequest struct {
	Name string `json:"name"`
	Game string `json:"game"`
	Profile string `json:"profile,omitempty"`
	Version string `json:"version"`
	Tool string `json:"tool"`
	Port int `json:"port"`
	Memory int `json:"memory"`
	Consent bool `json:"consent"`
}

type InstallJob struct {
	ID string `json:"id"`
	Name string `json:"name"`
	Game string `json:"game"`
	State string `json:"state"`
	Stage string `json:"stage"`
	Bytes int64 `json:"bytes"`
	Total int64 `json:"total"`
	Directory string `json:"directory"`
	Error string `json:"error,omitempty"`
	ServerID string `json:"server_id,omitempty"`
	Log string `json:"log,omitempty"`
	Kind string `json:"kind,omitempty"`
	Resumable bool `json:"resumable,omitempty"`
	TargetJar string `json:"target_jar,omitempty"`
	SourceServerID string `json:"source_server_id,omitempty"`
	SourceDirectory string `json:"source_directory,omitempty"`
	request InstallRequest
	persist bool
	cancel context.CancelFunc
}

type VersionEntry struct {
	ID string `json:"id"`
	Type string `json:"type"`
	URL string `json:"url"`
	SHA1 string `json:"sha1"`
}

type versionManifest struct {
	Latest struct {
		Release string `json:"release"`
	} `json:"latest"`
	Versions []VersionEntry `json:"versions"`
}

type artifact struct {
	URL string `json:"url"`
	SHA1 string `json:"sha1"`
	Size int64 `json:"size"`
}

type versionDetails struct {
	JavaVersion struct {
		MajorVersion int `json:"majorVersion"`
	} `json:"javaVersion"`
	Downloads struct {
		Server artifact `json:"server"`
	} `json:"downloads"`
}

func trustedURL(u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	switch u.Hostname() {
	case "piston-meta.mojang.com", "piston-data.mojang.com", "launchermeta.mojang.com", "launcher.mojang.com", "steamcdn-a.akamaihd.net":
		return true
	}
	return false
}

var installClient = &http.Client{
	Timeout: 45 * time.Minute,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !trustedURL(req.URL) {
			return errors.New("Перенаправление на недоверенный адрес загрузки")
		}
		return nil
	},
}

func openDownload(ctx context.Context, client *http.Client, location string) (*http.Response, error) {
	u, err := url.Parse(location)
	if err != nil || !trustedURL(u) {
		return nil, errors.New("Недоверенный адрес загрузки")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("Сервер загрузки вернул HTTP %d", resp.StatusCode)
	}
	return resp, nil
}

func metadata(ctx context.Context, location, digest string, target any) error {
	resp, err := openDownload(ctx, installClient, location)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	const limit = 8 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return err
	}
	if len(data) > limit {
		return errors.New("Размер метаданных превышает допустимый лимит")
	}
	sum := sha1.Sum(data)
	if digest != "" && !strings.EqualFold(digest, hex.EncodeToString(sum[:])) {
		return errors.New("Контрольная сумма метаданных не совпадает")
	}
	return json.Unmarshal(data, target)
}

func download(ctx context.Context, client *http.Client, item artifact, dest string, limit int64, progress func(int64, int64)) error {
	if item.Size < 0 || item.Size > limit {
		return errors.New("Недопустимый размер загрузки")
	}
	resp, err := openDownload(ctx, client, item.URL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	total := item.Size
	if total == 0 && resp.ContentLength > 0 {
		total = resp.ContentLength
	}
	if total > limit {
		return errors.New("Размер загрузки превышает допустимый лимит")
	}
	if total > 0 {
		if err := requireSpace(filepath.Dir(dest),uint64(total)); err != nil { return err }
	}
	f, err := os.OpenFile(dest+".part", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer os.Remove(dest+".part")
	defer f.Close()
	h := sha1.New()
	writer := io.MultiWriter(f, h)
	var n int64
	buf := make([]byte, 64*1024)
	progress(0, total)
	for {
		read, readErr := resp.Body.Read(buf)
		if read > 0 {
			n += int64(read)
			if n > limit || (item.Size > 0 && n > item.Size) {
				return errors.New("Загрузка превышает ожидаемый размер")
			}
			if _, err = writer.Write(buf[:read]); err != nil {
				return err
			}
			progress(n, total)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if item.Size > 0 && item.Size != n {
		return errors.New("Размер загруженного файла не совпадает")
	}
	if item.SHA1 != "" && !strings.EqualFold(item.SHA1, hex.EncodeToString(h.Sum(nil))) {
		return errors.New("Контрольная сумма загруженного файла не совпадает")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(dest+".part", dest)
}

func validateInstall(req *InstallRequest) error {
	req.Name = strings.TrimSpace(req.Name)
	req.Version = strings.TrimSpace(req.Version)
	req.Tool = strings.TrimSpace(req.Tool)
	if req.Name == "" || len(req.Name) > 128 || !req.Consent || req.Port < 1 || req.Port > 65535 {
		return errors.New("Укажите название, допустимый порт и подтвердите согласие")
	}
	switch req.Game {
	case "minecraft":
		if req.Profile!="" && req.Profile!="vanilla" && req.Profile!="paper" && req.Profile!="fabric" { return errors.New("Неизвестное ядро Minecraft") }
		if req.Memory < 512 || req.Memory > 65536 || len(req.Version) > 64 || req.Version == "" {
			return errors.New("Выберите версию и объём памяти от 512 до 65536 МиБ")
		}
	case "cs2":
		if req.Profile!="" { return errors.New("Профиль Minecraft не применяется к CS2") }
		if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
			return errors.New("Для установки CS2 требуется Windows или Linux")
		}
	default:
		return errors.New("Установка этой игры не поддерживается")
	}
	if req.Tool != "" && !filepath.IsAbs(req.Tool) {
		return errors.New("Путь к инструменту должен быть абсолютным")
	}
	return nil
}

func (a *App) installAPI(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/minecraft/versions" && r.Method == "GET" {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		var manifest versionManifest
		if err := metadata(ctx, manifestURL, "", &manifest); err != nil {
			http.Error(w, "Ошибка: "+err.Error(), 502)
			return
		}
		versions := []string{}
		for _, v := range manifest.Versions {
			if v.Type == "release" {
				versions = append(versions, v.ID)
			}
		}
		reply(w, map[string]any{"latest": manifest.Latest.Release, "versions": versions})
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if r.URL.Path == "/api/install" {
		switch r.Method {
		case "GET":
			out := []InstallJob{}
			for _, j := range a.jobs {
				out = append(out, *j)
			}
			sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
			reply(w, out)
		case "POST":
			if a.shuttingDown {
				http.Error(w, "Hostforge завершает работу", 409)
				return
			}
			var req InstallRequest
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&req); err != nil {
				http.Error(w, "Неверные параметры установки", 400)
				return
			}
			if err := validateInstall(&req); err != nil {
				http.Error(w, "Ошибка: "+err.Error(), 400)
				return
			}
			for _, j := range a.jobs {
				if j.State == "running" || j.State == "cancelling" {
					http.Error(w, "Уже выполняется другая установка", 409)
					return
				}
			}
			if err:=publicPortConflict(a.servers,Server{Port:req.Port});err!=nil { http.Error(w,err.Error(),409);return }
			if err := checkPort(req.Game, req.Port); err != nil {
				http.Error(w, "Ошибка: "+err.Error(), 409)
				return
			}
			if len(a.jobs) >= maxInstallJobs {
				http.Error(w, "История заданий заполнена; уберите завершённые записи", 409)
				return
			}
			ident := id()
			dir := filepath.Join(a.root, "installations", ident)
			if a.launchConflict(Server{ID:ident, Directory:dir, BackupDirectory:dir}) {
				http.Error(w, "Папка установки пересекается с активным сервером или операцией с файлами", 409)
				return
			}
			ctx, cancel := context.WithCancel(context.Background())
			job := &InstallJob{ID: ident, Name: req.Name, Game: req.Game, Kind:"install", State: "running", Stage: "Подготовка", Directory: dir, cancel: cancel, request:req, persist:true}
			if err:=a.saveJob(job);err!=nil {
				cancel()
				http.Error(w,"Не удалось сохранить задание: "+err.Error(),500)
				return
			}
			if a.jobs == nil {
				a.jobs = make(map[string]*InstallJob)
			}
			a.jobs[ident] = job
			go a.runInstall(ctx, job, req)
			reply(w, job)
		default:
			http.Error(w, "Метод запроса не поддерживается", 405)
		}
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/install/"), "/")
	if len(parts)>0 {
		if job:=a.jobs[parts[0]];job!=nil {
			if r.Method=="DELETE" && len(parts)==1 {
				if job.State=="running" || job.State=="cancelling" {
					http.Error(w,"Сначала отмените операцию и дождитесь её завершения",409)
					return
				}
				if err:=os.Remove(a.jobPath(job.ID));err!=nil && !os.IsNotExist(err) {
					http.Error(w,"Не удалось убрать запись: "+err.Error(),500)
					return
				}
				delete(a.jobs,job.ID)
				reply(w,map[string]bool{"ok":true})
				return
			}
			if r.Method=="POST" && len(parts)==2 {
				switch parts[1] {
				case "cancel":
					if job.State=="running" {
						job.State="cancelling"
						job.cancel()
						a.persistJob(job)
					}
					reply(w,job)
					return
				case "resume":
					a.resumeInstall(w,r,job)
					return
				}
			}
		}
	}
	http.Error(w, "Ресурс не найден", http.StatusNotFound)
}

func (a *App) stage(job *InstallJob, stage string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	job.Stage, job.Bytes, job.Total = stage, 0, 0
}

func (a *App) progress(job *InstallJob) func(int64, int64) {
	return func(n, total int64) {
		a.mu.Lock()
		job.Bytes, job.Total = n, total
		a.mu.Unlock()
	}
}

func (a *App) runInstall(ctx context.Context, job *InstallJob, req InstallRequest) {
	defer job.cancel()
	s := Server{ID: job.ID, Name: req.Name, Game: req.Game, Directory: job.Directory, Port: req.Port}
	err := ctx.Err()
	if err==nil { err=ensureInstallDir(a.root,job.Directory) }
	if err == nil {
		switch req.Game {
		case "minecraft":
			if req.Profile=="paper" || req.Profile=="fabric" { err=a.installAlternativeMinecraft(ctx,job,req,&s) } else { err = a.installMinecraft(ctx, job, req, &s) }
		case "cs2":
			err = a.installCS2(ctx, job, req, &s)
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if ctx.Err()!=nil {
		job.State,job.Stage,job.Resumable="cancelled","Отменено",resumableInstall(req)
		a.persistJob(job)
		return
	}
	if err==nil {
		for _, existing:=range a.servers {
			if existing.ID==s.ID { err=errors.New("Запись сервера уже существует");break }
		}
	}
	if err==nil { err=publicPortConflict(a.servers,s) }
	if err==nil {
		a.servers=append(a.servers,s)
		err=a.save()
		if err!=nil { a.servers=a.servers[:len(a.servers)-1] }
	}
	if err!=nil {
		job.State,job.Error,job.Resumable="failed","Ошибка установки: "+err.Error(),resumableInstall(req)
	} else {
		job.State,job.Stage,job.ServerID,job.Resumable="complete","Готов к запуску",s.ID,false
	}
	a.persistJob(job)
}

func toolPath(path, fallback string) (string, error) {
	if path == "" {
		var err error
		path, err = exec.LookPath(fallback)
		if err != nil {
			return "", err
		}
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return "", fmt.Errorf("Инструмент не найден: %s", path)
	}
	return path, nil
}

var javaVersionPattern = regexp.MustCompile(`(?m)(?:java|openjdk) version "([0-9]+)(?:\.([0-9]+))?`)

func javaMajor(output string) int {
	match := javaVersionPattern.FindStringSubmatch(output)
	if len(match) == 0 {
		return 0
	}
	major, _ := strconv.Atoi(match[1])
	if major == 1 {
		major, _ = strconv.Atoi(match[2])
	}
	return major
}

func minecraftDetails(ctx context.Context,wanted string) (string,versionDetails,error) {
	metaCtx, metaCancel := context.WithTimeout(ctx, 30*time.Second)
	defer metaCancel()
	var manifest versionManifest
	if err := metadata(metaCtx, manifestURL, "", &manifest); err != nil {
		return "",versionDetails{},err
	}
	version := wanted
	if version == "latest" {
		version = manifest.Latest.Release
	}
	var selected VersionEntry
	for _, v := range manifest.Versions {
		if v.Type == "release" && v.ID == version {
			selected = v
			break
		}
	}
	if selected.ID == "" || !validSHA1(selected.SHA1) {
		return "",versionDetails{},errors.New("Версия не найдена или отсутствует контрольная сумма метаданных")
	}
	var details versionDetails
	if err := metadata(metaCtx, selected.URL, selected.SHA1, &details); err != nil {
		return "",versionDetails{},err
	}
	item := details.Downloads.Server
	if item.Size <= 0 || item.Size > maxJarSize || !validSHA1(item.SHA1) {
		return "",versionDetails{},errors.New("Для этой версии нет проверяемой загрузки сервера")
	}
	return version,details,nil
}

func checkJava(ctx context.Context,tool,version string,details versionDetails) (string,error) {
	java, err := toolPath(tool, "java")
	if err != nil {
		return "",errors.New("Java не найдена; установите Java или укажите её исполняемый файл")
	}
	validation, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	output, err := exec.CommandContext(validation, java, "-version").CombinedOutput()
	major := javaMajor(string(output))
	if err != nil || major == 0 {
		return "",errors.New("Не удалось определить версию Java")
	}
	if required := details.JavaVersion.MajorVersion; required > 0 && major != required {
		return "",fmt.Errorf("Minecraft %s требует Java %d; обнаружена Java %d", version, required, major)
	}
	return java,nil
}

func (a *App) pinVersion(job *InstallJob, version string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	job.request.Version=version
	return a.saveJob(job)
}

func (a *App) installMinecraft(ctx context.Context, job *InstallJob, req InstallRequest, s *Server) error {
	a.stage(job,"Получение сведений о версии Minecraft")
	version,details,err:=minecraftDetails(ctx,req.Version)
	if err!=nil { return err }
	if err:=a.pinVersion(job,version);err!=nil { return err }
	a.stage(job,"Проверка Java")
	java,err:=checkJava(ctx,req.Tool,version,details)
	if err!=nil { return err }
	a.stage(job,"Загрузка и проверка server.jar")
	if err:=resumableDownload(ctx,installClient,details.Downloads.Server,filepath.Join(s.Directory,"server.jar"),a.progress(job));err!=nil { return err }
	if err:=createInitialFile(s.Directory,"eula.txt","eula=true\n");err!=nil { return err }
	if err:=createInitialFile(s.Directory,"server.properties",fmt.Sprintf("server-port=%d\nonline-mode=true\nenable-rcon=false\nprevent-proxy-connections=false\n",req.Port));err!=nil { return err }
	s.Executable,s.Version=java,version
	s.MinecraftProfile="vanilla"
	s.Args=[]string{fmt.Sprintf("-Xmx%dM",req.Memory),"-jar","server.jar","nogui"}
	return nil
}

func (a *App) resumeInstall(w http.ResponseWriter,r *http.Request,j *InstallJob) {
	if a.shuttingDown || !j.Resumable || !resumableInstall(j.request) || j.Kind!="install" || (j.Game!="minecraft" && j.Game!="cs2") || j.State=="running" || j.State=="cancelling" || j.State=="complete" {
		http.Error(w,"Продолжение этого задания недоступно",409)
		return
	}
	if j.Game=="cs2" {
		var req struct { ConfirmStopped bool `json:"confirm_stopped"` }
		if json.NewDecoder(http.MaxBytesReader(w,r.Body,4096)).Decode(&req)!=nil || !req.ConfirmStopped {
			http.Error(w,"Подтвердите завершение всех процессов SteamCMD перед продолжением",400)
			return
		}
	}
	for _,s:=range a.servers {
		if s.ID==j.ID {
			http.Error(w,"Сервер уже зарегистрирован",409)
			return
		}
	}
	if a.activeInstall() || a.launchConflict(Server{ID:j.ID,Directory:j.Directory,BackupDirectory:j.Directory}) {
		http.Error(w,"Другая операция использует папку или установщик",409)
		return
	}
	if err:=publicPortConflict(a.servers,Server{Port:j.request.Port});err!=nil { http.Error(w,err.Error(),409);return }
	if err:=checkPort(j.Game,j.request.Port);err!=nil {
		http.Error(w,"Ошибка: "+err.Error(),409)
		return
	}
	ctx,cancel:=context.WithCancel(context.Background())
	previous:=*j
	j.State,j.Stage,j.Error,j.Resumable,j.cancel="running","Продолжение загрузки","",false,cancel
	if err:=a.saveJob(j);err!=nil {
		cancel()
		*j=previous
		http.Error(w,"Не удалось сохранить задание: "+err.Error(),500)
		return
	}
	go a.runInstall(ctx,j,j.request)
	reply(w,j)
}

func (a *App) activeInstall() bool {
	for _, j:=range a.jobs {
		if j.State=="running" || j.State=="cancelling" { return true }
	}
	return false
}

func extractSteamCMD(archive, directory string) (string, error) {
	z, err := zip.OpenReader(archive)
	if err != nil {
		if z != nil { z.Close() }
		return "", err
	}
	defer z.Close()
	for _, entry := range z.File {
		if entry.Name != "steamcmd.exe" || !entry.Mode().IsRegular() || entry.UncompressedSize64 > 32<<20 {
			continue
		}
		src, err := entry.Open()
		if err != nil {
			return "", err
		}
		defer src.Close()
		dest := filepath.Join(directory, "steamcmd.exe")
		f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
		if err != nil {
			return "", err
		}
		n, err := io.Copy(f, io.LimitReader(src, (32<<20)+1))
		closeErr := f.Close()
		if err != nil {
			return "", err
		}
		if closeErr != nil {
			return "", closeErr
		}
		if n == 0 || n > 32<<20 || uint64(n) != entry.UncompressedSize64 {
			return "", errors.New("Некорректный архив SteamCMD")
		}
		return dest, nil
	}
	return "", errors.New("В архиве отсутствует steamcmd.exe")
}

type installOutput struct {
	a *App
	job *InstallJob
}

func (o installOutput) Write(p []byte) (int, error) {
	o.a.mu.Lock()
	defer o.a.mu.Unlock()
	var b bytes.Buffer
	b.WriteString(o.job.Log)
	b.Write(p)
	data := b.Bytes()
	if len(data) > 16384 {
		data = data[len(data)-16384:]
	}
	o.job.Log = string(data)
	return len(p), nil
}

func (a *App) installCS2(ctx context.Context, job *InstallJob, req InstallRequest, s *Server) error {
	a.stage(job, "Поиск SteamCMD")
	name := "steamcmd"
	if runtime.GOOS == "windows" {
		name = "steamcmd.exe"
	}
	steam, err := toolPath(req.Tool, name)
	if err != nil {
		if req.Tool != "" || runtime.GOOS != "windows" {
			return errors.New("SteamCMD не найден; установите его или укажите исполняемый файл")
		}
		a.stage(job, "Загрузка SteamCMD с серверов Valve")
		tools := filepath.Join(job.Directory, "steamcmd-"+id())
		if err := os.Mkdir(tools, 0700); err != nil {
			return err
		}
		archive := filepath.Join(tools, "steamcmd.zip")
		if err := download(ctx, installClient, artifact{URL: steamURL}, archive, 64<<20, a.progress(job)); err != nil {
			return err
		}
		steam, err = extractSteamCMD(archive, tools)
		if err != nil {
			return err
		}
		os.Remove(archive)
	}
	a.stage(job, "SteamCMD: установка приложения 730")
	installDir := filepath.Join(job.Directory, "server")
	if err := ensureInstallDir(a.root,installDir); err != nil {
		return err
	}
	cmd := exec.Command(steam, "+force_install_dir", installDir, "+login", "anonymous", "+app_update", "730", "validate", "+quit")
	cmd.Dir = filepath.Dir(steam)
	out := installOutput{a, job}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = 5*time.Second
	a.mu.Lock()
	job.Log=""
	a.mu.Unlock()
	if err := runSteamProcess(ctx,cmd,out); err != nil {
		return fmt.Errorf("Ошибка SteamCMD: %w", err)
	}
	bin := filepath.Join(installDir, "game", "cs2.sh")
	if runtime.GOOS == "windows" {
		bin = filepath.Join(installDir, "game", "bin", "win64", "cs2.exe")
	}
	a.mu.Lock()
	steamLog := job.Log
	a.mu.Unlock()
	if !strings.Contains(steamLog, "Success! App '730' fully installed.") && !strings.Contains(steamLog, "Success! App '730' already up to date.") {
		return errors.New("SteamCMD не подтвердил успешную установку; проверьте журнал установки")
	}
	st, err := os.Lstat(bin)
	if err != nil || !st.Mode().IsRegular() {
		return errors.New("После работы SteamCMD не найден исполняемый файл CS2; проверьте журнал установки")
	}
	s.Executable, s.Directory, s.Version = bin, filepath.Dir(bin), "730"
	s.BackupDirectory = installDir
	s.Args = []string{"-dedicated", "-console", "-port", strconv.Itoa(req.Port), "+map", "de_dust2"}
	return nil
}

func runSteamProcess(ctx context.Context,cmd *exec.Cmd,out io.Writer) error {
	if err:=ctx.Err();err!=nil { return err }
	prepareProcess(cmd)
	if err:=cmd.Start();err!=nil { return err }
	tree,warning:=attachProcess(cmd)
	if warning!=nil { fmt.Fprintln(out,"Предупреждение: SteamCMD отслеживается только как основной процесс:",warning) }
	done:=make(chan struct{})
	joined:=make(chan struct{})
	go func(){
		defer close(joined)
		select {
		case <-ctx.Done():
			if err:=tree.kill(cmd.Process);err!=nil { cmd.Process.Kill() }
		case <-done:
		}
	}()
	err:=cmd.Wait()
	close(done)
	<-joined
	tree.close()
	if ctx.Err()!=nil { return ctx.Err() }
	return err
}
