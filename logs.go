package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
)

const logLimit int64 = 4 << 20
const logHistory = 3

type rotatingLog struct {
	mu sync.Mutex
	path string
	file *os.File
	size int64
	limit int64
	history int
}

func archivePath(path string, index int) string {
	if index == 0 {
		return path
	}
	return path+"."+strconv.Itoa(index)
}

func trimLog(path string, limit int64) error {
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return errors.New("Журнал не является обычным файлом")
	}
	if st.Size() <= limit {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".log-trim-*")
	if err != nil {
		f.Close()
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = f.Seek(-limit, io.SeekEnd)
	if err == nil {
		_, err = io.CopyN(tmp, f, limit)
	}
	f.Close()
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func openRotatingLog(path string, limit int64, history int) (*rotatingLog, error) {
	if limit < 1 || history < 1 {
		return nil, errors.New("Недопустимые лимиты ротации журналов")
	}
	for i := 0; i <= history; i++ {
		if err := trimLog(archivePath(path, i), limit); err != nil {
			return nil, err
		}
	}
	l := &rotatingLog{path: path, limit: limit, history: history}
	if err := l.open(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *rotatingLog) open() error {
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.file, l.size = f, st.Size()
	return nil
}

func (l *rotatingLog) rotate() error {
	if err := l.file.Close(); err != nil {
		l.file = nil
		return err
	}
	l.file = nil
	last := archivePath(l.path, l.history)
	if err := os.Remove(last); err != nil && !os.IsNotExist(err) {
		return err
	}
	for i := l.history-1; i >= 0; i-- {
		if err := os.Rename(archivePath(l.path, i), archivePath(l.path, i+1)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return l.open()
}

func (l *rotatingLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return 0, os.ErrClosed
	}
	total := 0
	for len(p) > 0 {
		if l.size >= l.limit {
			if err := l.rotate(); err != nil {
				return total, err
			}
		}
		n := int64(len(p))
		if room := l.limit-l.size; n > room {
			n = room
		}
		written, err := l.file.Write(p[:int(n)])
		total += written
		l.size += int64(written)
		p = p[written:]
		if err != nil {
			return total, err
		}
		if int64(written) != n {
			return total, io.ErrShortWrite
		}
	}
	return total, nil
}

func (l *rotatingLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}

func readLog(path string, archive int) (string, []int, error) {
	archives := []int{}
	for i := 0; i <= logHistory; i++ {
		st, err := os.Lstat(archivePath(path, i))
		if err == nil && st.Mode().IsRegular() {
			archives = append(archives, i)
		}
	}
	target := archivePath(path, archive)
	if st,err := os.Lstat(target); err == nil && !st.Mode().IsRegular() {
		return "",nil,errors.New("Некорректный файл журнала")
	}
	f, err := os.Open(target)
	if os.IsNotExist(err) {
		return "", archives, nil
	}
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return "", nil, errors.New("Некорректный файл журнала")
	}
	if st.Size() > 65536 {
		if _, err := f.Seek(-65536, io.SeekEnd); err != nil {
			return "", nil, err
		}
	}
	b, err := io.ReadAll(io.LimitReader(f, 65536))
	return string(b), archives, err
}

func (a *App) logAPI(w http.ResponseWriter, r *http.Request, s Server) {
	index := 0
	if value := r.URL.Query().Get("archive"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 || n > logHistory {
			http.Error(w, "Неверный номер архива журнала", 400)
			return
		}
		index = n
	}
	if rt := a.running[s.ID]; rt != nil {
		rt.output.mu.Lock()
		defer rt.output.mu.Unlock()
	}
	log, archives, err := readLog(filepath.Join(a.root, s.ID+".log"), index)
	if err != nil {
		http.Error(w, "Ошибка журнала: "+fmt.Sprint(err), 500)
		return
	}
	reply(w, map[string]any{"log":log, "archives":archives, "archive":index})
}
