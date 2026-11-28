package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

const configLimit = 256 << 10

type ConfigDocument struct {
	Path string `json:"path"`
	Location string `json:"location"`
	Content string `json:"content"`
	Revision string `json:"revision"`
	Exists bool `json:"exists"`
	Editable bool `json:"editable"`
	Warnings []string `json:"warnings"`
}

func configTarget(s Server) (string, string, error) {
	switch s.Game {
	case "minecraft":
		return s.Directory, "server.properties", nil
	case "cs2":
		return defaults(s).BackupDirectory, filepath.Join("game","csgo","cfg","server.cfg"), nil
	default:
		return "", "", errors.New("Для этой игры редактор конфигурации недоступен")
	}
}

func readConfig(root *os.Root, name string) (ConfigDocument, os.FileMode, error) {
	d := ConfigDocument{Path:filepath.ToSlash(name), Revision:"missing", Warnings:[]string{}}
	dir := filepath.Dir(name)
	for dir != "." {
		st, err := root.Lstat(dir)
		if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return d, 0, errors.New("Папка конфигурации отсутствует или является ссылкой")
		}
		dir = filepath.Dir(dir)
	}
	st, err := root.Lstat(name)
	if os.IsNotExist(err) {
		return d, 0600, nil
	}
	if err != nil {
		return d, 0, err
	}
	if !st.Mode().IsRegular() {
		return d, 0, errors.New("Настройки должны быть обычным файлом, а не ссылкой")
	}
	f, err := root.Open(name)
	if err != nil {
		return d, 0, err
	}
	defer f.Close()
	if actual, err := f.Stat(); err != nil || !actual.Mode().IsRegular() || !os.SameFile(st, actual) {
		return d, 0, errors.New("Файл конфигурации изменился при чтении")
	}
	content, err := io.ReadAll(io.LimitReader(f,configLimit+1))
	if err != nil {
		return d, 0, err
	}
	if len(content)>configLimit || !utf8.Valid(content) || strings.ContainsRune(string(content),0) {
		return d, 0, errors.New("Редактор поддерживает текст UTF-8 размером до 256 КиБ без нулевых байтов")
	}
	hash := sha256.Sum256(content)
	d.Exists, d.Content, d.Revision = true, string(content), hex.EncodeToString(hash[:])
	return d, st.Mode().Perm(), nil
}

func configWarnings(s Server, content string) []string {
	warnings := []string{}
	if s.Game != "minecraft" {
		return warnings
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(content,"\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line,"#") || strings.HasPrefix(line,"!") {
			continue
		}
		key, value, ok := strings.Cut(line,"=")
		if !ok {
			continue
		}
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		switch key {
		case "server-port","max-players","view-distance","simulation-distance","online-mode","white-list","enforce-whitelist","pvp","enable-rcon":
		default:
			continue
		}
		if seen[key] {
			warnings = append(warnings, "Повторяющийся параметр: "+key)
		}
		seen[key]=true
		switch key {
		case "server-port":
			n, err := strconv.Atoi(value)
			if err != nil || n<1 || n>65535 {
				warnings=append(warnings,"server-port: ожидается целое число от 1 до 65535")
			} else if s.Port != 0 && n != s.Port {
				warnings=append(warnings,"server-port отличается от порта проверки Hostforge")
			}
		case "max-players","view-distance","simulation-distance":
			if n, err := strconv.Atoi(value); err != nil || n<0 {
				warnings=append(warnings,key+": ожидается неотрицательное целое число")
			}
		default:
			if value!="true" && value!="false" {
				warnings=append(warnings,key+": ожидается true или false")
			}
		}
	}
	return warnings
}

func writeConfig(root *os.Root, name, content string, mode os.FileMode, revision string) error {
	temp := filepath.Join(filepath.Dir(name),".hostforge-"+id()+".tmp")
	f, err := root.OpenFile(temp,os.O_CREATE|os.O_EXCL|os.O_WRONLY,mode)
	if err != nil { return err }
	defer root.Remove(temp)
	_, err = io.WriteString(f,content)
	if err == nil { err=f.Sync() }
	if closeErr:=f.Close(); err==nil { err=closeErr }
	if err!=nil { return err }
	current, _, err:=readConfig(root,name)
	if err!=nil { return err }
	if current.Revision!=revision { return errConfigConflict }
	return root.Rename(temp,name)
}

var errConfigConflict = errors.New("Файл изменился после открытия. Загрузите его заново, прежде чем сохранять")

func (a *App) configAPI(w http.ResponseWriter, r *http.Request, s Server) {
	if r.Method!="GET" && r.Method!="PUT" {
		http.Error(w,"Метод запроса не поддерживается",405)
		return
	}
	base, name, err := configTarget(s)
	if err!=nil {
		http.Error(w,err.Error(),400)
		return
	}
	root, err:=os.OpenRoot(base)
	if err!=nil {
		http.Error(w,"Не удалось открыть папку конфигурации: "+err.Error(),400)
		return
	}
	defer root.Close()
	d, mode, err:=readConfig(root,name)
	if err!=nil {
		http.Error(w,"Не удалось прочитать конфигурацию: "+err.Error(),400)
		return
	}
	affected:=s
	affected.Directory, affected.BackupDirectory=base,base
	d.Location=filepath.Join(base,name)
	d.Editable=!a.shuttingDown && !a.busy(s) && !a.launchConflict(affected) && !a.storageConflict(affected)
	d.Warnings=configWarnings(s,d.Content)
	if r.Method=="GET" {
		reply(w,d)
		return
	}
	if !d.Editable {
		http.Error(w,"Остановите затронутые серверы и дождитесь завершения операций с файлами",409)
		return
	}
	var req struct {
		Content string `json:"content"`
		Revision string `json:"revision"`
		Location string `json:"location"`
		ConfirmWarnings bool `json:"confirm_warnings"`
	}
	dec:=json.NewDecoder(http.MaxBytesReader(w,r.Body,configLimit*6+4096))
	var extra any
	if dec.Decode(&req)!=nil || dec.Decode(&extra)!=io.EOF || len(req.Content)>configLimit || !utf8.ValidString(req.Content) || strings.ContainsRune(req.Content,0) {
		http.Error(w,"Некорректный текст конфигурации или превышен лимит 256 КиБ",400)
		return
	}
	if d.Revision!=req.Revision || d.Location!=req.Location {
		http.Error(w,errConfigConflict.Error(),409)
		return
	}
	warnings:=configWarnings(s,req.Content)
	if len(warnings)>0 && !req.ConfirmWarnings {
		http.Error(w,fmt.Sprintf("Проверьте параметры перед сохранением:\n%s",strings.Join(warnings,"\n")),422)
		return
	}
	if err:=writeConfig(root,name,req.Content,mode,req.Revision); err!=nil {
		status:=500
		if errors.Is(err,errConfigConflict) { status=409 }
		http.Error(w,"Не удалось сохранить конфигурацию: "+err.Error(),status)
		return
	}
	hash:=sha256.Sum256([]byte(req.Content))
	d.Content,d.Revision,d.Exists,d.Warnings=req.Content,hex.EncodeToString(hash[:]),true,warnings
	reply(w,d)
}
