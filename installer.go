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
			return errors.New("untrusted download redirect")
		}
		return nil
	},
}

func openDownload(ctx context.Context, client *http.Client, location string) (*http.Response, error) {
	u, err := url.Parse(location)
	if err != nil || !trustedURL(u) {
		return nil, errors.New("untrusted download URL")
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
		return nil, fmt.Errorf("download returned HTTP %d", resp.StatusCode)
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
		return errors.New("metadata exceeds size limit")
	}
	sum := sha1.Sum(data)
	if digest != "" && !strings.EqualFold(digest, hex.EncodeToString(sum[:])) {
		return errors.New("metadata checksum mismatch")
	}
	return json.Unmarshal(data, target)
}

func download(ctx context.Context, client *http.Client, item artifact, dest string, limit int64, progress func(int64, int64)) error {
	if item.Size < 0 || item.Size > limit {
		return errors.New("invalid download size")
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
		return errors.New("download exceeds size limit")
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
				return errors.New("download exceeds expected size")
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
		return errors.New("download size mismatch")
	}
	if item.SHA1 != "" && !strings.EqualFold(item.SHA1, hex.EncodeToString(h.Sum(nil))) {
		return errors.New("download checksum mismatch")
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
		return errors.New("name, valid port and explicit consent are required")
	}
	switch req.Game {
	case "minecraft":
		if req.Memory < 512 || req.Memory > 65536 || len(req.Version) > 64 || req.Version == "" {
			return errors.New("select a release and 512–65536 MiB of memory")
		}
	case "cs2":
		if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
			return errors.New("CS2 installation requires Windows or Linux")
		}
	default:
		return errors.New("unsupported installer")
	}
	if req.Tool != "" && !filepath.IsAbs(req.Tool) {
		return errors.New("tool path must be absolute")
	}
	return nil
}

func (a *App) installAPI(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/minecraft/versions" && r.Method == "GET" {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		var manifest versionManifest
		if err := metadata(ctx, manifestURL, "", &manifest); err != nil {
			http.Error(w, err.Error(), 502)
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
				http.Error(w, "Hostforge is shutting down", 409)
				return
			}
			var req InstallRequest
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&req); err != nil {
				http.Error(w, "invalid installation request", 400)
				return
			}
			if err := validateInstall(&req); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			for _, j := range a.jobs {
				if j.State == "running" || j.State == "cancelling" {
					http.Error(w, "An installation is already active", 409)
					return
				}
			}
			if err := checkPort(req.Game, req.Port); err != nil {
				http.Error(w, err.Error(), 409)
				return
			}
			if len(a.jobs) >= 30 {
				a.jobs = make(map[string]*InstallJob)
			}
			ctx, cancel := context.WithCancel(context.Background())
			ident := id()
			dir := filepath.Join(a.root, "installations", ident)
			job := &InstallJob{ID: ident, Name: req.Name, Game: req.Game, State: "running", Stage: "Preparing", Directory: dir, cancel: cancel}
			if a.jobs == nil {
				a.jobs = make(map[string]*InstallJob)
			}
			a.jobs[ident] = job
			go a.runInstall(ctx, job, req)
			reply(w, job)
		default:
			http.Error(w, "Method not allowed", 405)
		}
		return
	}
	if r.Method == "POST" {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/install/"), "/")
		if len(parts) == 2 && parts[1] == "cancel" {
			if job := a.jobs[parts[0]]; job != nil {
				if job.State == "running" {
					job.State = "cancelling"
					job.cancel()
				}
				reply(w, job)
				return
			}
		}
	}
	http.NotFound(w, r)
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
	if err == nil {
		err = os.MkdirAll(filepath.Dir(job.Directory), 0700)
	}
	if err == nil {
		err = os.Mkdir(job.Directory, 0700)
	}
	if err == nil {
		switch req.Game {
		case "minecraft":
			err = a.installMinecraft(ctx, job, req, &s)
		case "cs2":
			err = a.installCS2(ctx, job, req, &s)
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if ctx.Err() != nil {
		job.State, job.Stage = "cancelled", "Cancelled"
		return
	}
	if err == nil {
		a.servers = append(a.servers, s)
		err = a.save()
		if err != nil {
			a.servers = a.servers[:len(a.servers)-1]
		}
	}
	if err != nil {
		job.State, job.Error = "failed", err.Error()
		return
	}
	job.State, job.Stage, job.ServerID = "complete", "Ready to start", s.ID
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
		return "", fmt.Errorf("tool not found: %s", path)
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

func (a *App) installMinecraft(ctx context.Context, job *InstallJob, req InstallRequest, s *Server) error {
	a.stage(job, "Resolving Minecraft release")
	metaCtx, metaCancel := context.WithTimeout(ctx, 30*time.Second)
	defer metaCancel()
	var manifest versionManifest
	if err := metadata(metaCtx, manifestURL, "", &manifest); err != nil {
		return err
	}
	version := req.Version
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
	if selected.ID == "" || len(selected.SHA1) != 40 {
		return errors.New("release not found or missing metadata checksum")
	}
	var details versionDetails
	if err := metadata(metaCtx, selected.URL, selected.SHA1, &details); err != nil {
		return err
	}
	item := details.Downloads.Server
	if item.Size <= 0 || len(item.SHA1) != 40 {
		return errors.New("no verifiable server download for this version")
	}
	a.stage(job, "Checking Java")
	java, err := toolPath(req.Tool, "java")
	if err != nil {
		return errors.New("Java not found; install Java or select its executable")
	}
	validation, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	output, err := exec.CommandContext(validation, java, "-version").CombinedOutput()
	major := javaMajor(string(output))
	if err != nil || major == 0 {
		return errors.New("could not determine Java version")
	}
	if required := details.JavaVersion.MajorVersion; required > 0 && major != required {
		return fmt.Errorf("Minecraft %s requires Java %d; found Java %d", version, required, major)
	}
	a.stage(job, "Downloading and verifying server.jar")
	if err := download(ctx, installClient, item, filepath.Join(s.Directory, "server.jar"), maxJarSize, a.progress(job)); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(s.Directory, "eula.txt"), []byte("eula=true\n"), 0600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(s.Directory, "server.properties"), []byte(fmt.Sprintf("server-port=%d\n", req.Port)), 0600); err != nil {
		return err
	}
	s.Executable, s.Version = java, version
	s.Args = []string{fmt.Sprintf("-Xmx%dM", req.Memory), "-jar", "server.jar", "nogui"}
	return nil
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
			return "", errors.New("invalid SteamCMD archive")
		}
		return dest, nil
	}
	return "", errors.New("steamcmd.exe missing from archive")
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
	a.stage(job, "Finding SteamCMD")
	name := "steamcmd"
	if runtime.GOOS == "windows" {
		name = "steamcmd.exe"
	}
	steam, err := toolPath(req.Tool, name)
	if err != nil {
		if req.Tool != "" || runtime.GOOS != "windows" {
			return errors.New("SteamCMD not found; install it or select its executable")
		}
		a.stage(job, "Downloading SteamCMD from Valve")
		tools := filepath.Join(job.Directory, "steamcmd")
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
	a.stage(job, "SteamCMD: installing app 730")
	installDir := filepath.Join(job.Directory, "server")
	if err := os.Mkdir(installDir, 0700); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, steam, "+force_install_dir", installDir, "+login", "anonymous", "+app_update", "730", "validate", "+quit")
	cmd.Dir = filepath.Dir(steam)
	out := installOutput{a, job}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = 5*time.Second
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("SteamCMD failed: %w", err)
	}
	bin := filepath.Join(installDir, "game", "cs2.sh")
	if runtime.GOOS == "windows" {
		bin = filepath.Join(installDir, "game", "bin", "win64", "cs2.exe")
	}
	a.mu.Lock()
	steamLog := job.Log
	a.mu.Unlock()
	if !strings.Contains(steamLog, "Success! App '730' fully installed.") && !strings.Contains(steamLog, "Success! App '730' already up to date.") {
		return errors.New("SteamCMD did not report a successful installation; inspect install output")
	}
	st, err := os.Stat(bin)
	if err != nil || !st.Mode().IsRegular() {
		return errors.New("CS2 executable not found after SteamCMD; inspect install output")
	}
	s.Executable, s.Directory, s.Version = bin, filepath.Dir(bin), "730"
	s.BackupDirectory = installDir
	s.Args = []string{"-dedicated", "-console", "-port", strconv.Itoa(req.Port), "+map", "de_dust2"}
	return nil
}
