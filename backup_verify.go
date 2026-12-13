package main

import (
	"archive/zip"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// validateArchive checks the complete namespace before reading or extracting data.
func validateArchive(z *zip.Reader) (uint64, error) {
	if len(z.File) > maxBackupEntries {
		return 0, errors.New("Превышен лимит количества элементов резервной копии")
	}
	type node struct {
		name string
		dir, explicit bool
	}
	nodes := make(map[string]node)
	var total uint64
	for _, entry := range z.File {
		name := strings.TrimSuffix(entry.Name, "/")
		dir := entry.Mode().IsDir()
		if name == "" || len(name) > 4096 || !utf8.ValidString(name) || path.Clean(name) != name ||
			!filepath.IsLocal(filepath.FromSlash(name)) || name == "." ||
			strings.ContainsAny(name, "\\:<>|\"?*") ||
			dir != strings.HasSuffix(entry.Name, "/") {
			return 0, errors.New("Небезопасный путь в архиве")
		}
		if !dir && !entry.Mode().IsRegular() {
			return 0, errors.New("Неподдерживаемый тип файла в архиве")
		}
		if dir && (entry.UncompressedSize64 != 0 || entry.CRC32 != 0) {
			return 0, errors.New("Каталог в архиве содержит данные")
		}
		parts := strings.Split(name, "/")
		if len(parts) > 128 {
			return 0, errors.New("Превышена допустимая глубина архива")
		}
		for i, part := range parts {
			if part == "" || part == "." || part == ".." || strings.TrimRight(part, " .") != part {
				return 0, errors.New("Небезопасный путь в архиве")
			}
			for _, c := range part {
				if c < 32 || c == 127 {
					return 0, errors.New("Недопустимый символ в пути архива")
				}
			}
			stem := strings.ToUpper(strings.TrimRight(strings.SplitN(part, ".", 2)[0], " "))
			if stem == "CON" || stem == "PRN" || stem == "AUX" || stem == "NUL" ||
				stem == "CONIN$" || stem == "CONOUT$" ||
				((strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) &&
					strings.Contains("123456789¹²³", strings.TrimPrefix(strings.TrimPrefix(stem,"COM"),"LPT")) &&
					len([]rune(stem)) == 4) {
				return 0, errors.New("Зарезервированное имя в архиве")
			}
			prefix := strings.Join(parts[:i+1], "/")
			key := strings.ToLower(prefix)
			last := i == len(parts)-1
			wantDir := !last || dir
			if old, exists := nodes[key]; exists {
				if old.name != prefix || old.dir != wantDir || (last && old.explicit) {
					return 0, errors.New("Повторяющийся или конфликтующий путь в архиве")
				}
				if last { old.explicit = true; nodes[key] = old }
			} else {
				if len(nodes) >= maxBackupEntries {
					return 0, errors.New("Превышен лимит путей архива")
				}
				nodes[key] = node{prefix, wantDir, last}
			}
		}
		if entry.UncompressedSize64 > uint64(maxBackupBytes)-total {
			return 0, errors.New("Превышен лимит размера резервной копии")
		}
		total += entry.UncompressedSize64
	}
	return total, nil
}

// verifyArchive reads every entry, including empty files, and validates CRC32
// independently of archive/zip's reader. Nothing is extracted or modified.
func verifyArchive(z *zip.Reader, progress func(int64, int)) error {
	if _, err := validateArchive(z); err != nil { return err }
	var bytes int64
	for i, entry := range z.File {
		src, err := entry.Open()
		if err != nil { return err }
		h := crc32.NewIEEE()
		n, err := io.Copy(h, io.LimitReader(src, int64(entry.UncompressedSize64)+1))
		closeErr := src.Close()
		if err != nil { return err }
		if closeErr != nil { return closeErr }
		if uint64(n) != entry.UncompressedSize64 || h.Sum32() != entry.CRC32 {
			return fmt.Errorf("Контрольная сумма или размер элемента %d не совпадает", i+1)
		}
		bytes += n
		progress(bytes, i+1)
	}
	return nil
}

func (a *App) verifyBackup(source string, progress func(int64, int)) (error,error) {
	root, err := a.openBackupRoot(filepath.Base(filepath.Dir(source)))
	if err != nil { return err,nil }
	defer root.Close()
	name := filepath.Base(source)
	ident:=archiveID(name)
	if !validID(ident) { return errors.New("Неверный идентификатор архива"),nil }
	before, err := root.Lstat(name)
	if err != nil { return err,nil }
	if !before.Mode().IsRegular() { return errors.New("Ожидался обычный ZIP-файл"),nil }
	f, err := root.Open(name)
	if err != nil { return err,nil }
	defer f.Close()
	opened, err := f.Stat()
	if err != nil { return err,nil }
	if !os.SameFile(before, opened) || before.Size() != opened.Size() || !before.ModTime().Equal(opened.ModTime()) {
		return errors.New("Архив изменился перед проверкой"),nil
	}
	z, checkErr := zip.NewReader(f, opened.Size())
	if checkErr == nil { checkErr=verifyArchive(z, progress) }
	after, err := root.Lstat(name)
	if err != nil { return err,nil }
	if !after.Mode().IsRegular() || !os.SameFile(opened, after) || opened.Size() != after.Size() || !opened.ModTime().Equal(after.ModTime()) {
		return errors.New("Архив изменился во время проверки"),nil
	}
	result:="passed"
	if checkErr!=nil { result="failed" }
	h:=ArchiveHealth{Schema:1,Result:result,CheckedAt:time.Now().UTC(),Size:opened.Size(),Modified:opened.ModTime().UTC()}
	return checkErr,writeArchiveHealth(root,ident,h)
}
