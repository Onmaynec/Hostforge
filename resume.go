package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

func validSHA1(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == sha1.Size
}

func regularSize(root *os.Root, name string) (int64, bool, error) {
	st, err := root.Lstat(name)
	if os.IsNotExist(err) { return 0,false,nil }
	if err != nil { return 0,false,err }
	if !st.Mode().IsRegular() { return 0,false,errors.New("Ожидался обычный файл, а не ссылка") }
	return st.Size(),true,nil
}

func verifyJar(root *os.Root, name string, item artifact) error {
	size,exists,err := regularSize(root,name)
	if err != nil { return err }
	if !exists || size != item.Size { return errors.New("Размер JAR не совпадает") }
	f,err := root.Open(name)
	if err != nil { return err }
	defer f.Close()
	h:=sha1.New()
	n,err:=io.Copy(h,io.LimitReader(f,item.Size+1))
	if err!=nil { return err }
	if n!=item.Size || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)),item.SHA1) {
		return errors.New("Контрольная сумма JAR не совпадает")
	}
	return nil
}

func resumableDownload(ctx context.Context, client *http.Client, item artifact, dest string, progress func(int64,int64)) error {
	u,err:=url.Parse(item.URL)
	if err!=nil || !trustedURL(u) || item.Size<1 || item.Size>maxJarSize || !validSHA1(item.SHA1) {
		return errors.New("Недопустимые метаданные загрузки JAR")
	}
	root,err:=os.OpenRoot(filepath.Dir(dest))
	if err!=nil { return err }
	defer root.Close()
	name:=filepath.Base(dest)
	part:=name+"."+strings.ToLower(item.SHA1)+".part"
	if _,exists,err:=regularSize(root,name);err!=nil { return err } else if exists {
		if err:=verifyJar(root,name,item);err!=nil { return fmt.Errorf("Существующий JAR не заменён: %w",err) }
		progress(item.Size,item.Size)
		return ctx.Err()
	}
	offset,_,err:=regularSize(root,part)
	if err!=nil { return err }
	if offset>item.Size {
		if err:=root.Remove(part);err!=nil { return err }
		offset=0
	}
	if offset<item.Size {
		req,err:=http.NewRequestWithContext(ctx,http.MethodGet,item.URL,nil)
		if err!=nil { return err }
		req.Header.Set("Accept-Encoding","identity")
		if offset>0 { req.Header.Set("Range",fmt.Sprintf("bytes=%d-",offset)) }
		resp,err:=client.Do(req)
		if err!=nil { return err }
		defer resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusOK:
			offset=0
		case http.StatusPartialContent:
			expected:=fmt.Sprintf("bytes %d-%d/%d",offset,item.Size-1,item.Size)
			if offset==0 || resp.Header.Get("Content-Range")!=expected {
				return errors.New("Сервер вернул неожиданный диапазон байтов")
			}
		default:
			return fmt.Errorf("Сервер загрузки вернул HTTP %d",resp.StatusCode)
		}
		if enc:=resp.Header.Get("Content-Encoding");enc!="" && enc!="identity" { return errors.New("Неожиданное кодирование загрузки") }
		if resp.ContentLength>=0 && resp.ContentLength!=item.Size-offset {
			return errors.New("Размер ответа не соответствует метаданным")
		}
		if err:=requireSpace(filepath.Dir(dest),uint64(item.Size-offset));err!=nil { return err }
		flags:=os.O_CREATE|os.O_WRONLY
		if offset==0 { flags|=os.O_TRUNC } else { flags|=os.O_APPEND }
		f,err:=root.OpenFile(part,flags,0600)
		if err!=nil { return err }
		if st,err:=f.Stat();err!=nil || !st.Mode().IsRegular() || st.Size()!=offset {
			f.Close()
			return errors.New("Частичная загрузка изменилась")
		}
		progress(offset,item.Size)
		written,readErr:=io.Copy(&downloadProgress{writer:f,progress:progress,n:offset,total:item.Size},io.LimitReader(resp.Body,item.Size-offset+1))
		syncErr:=f.Sync()
		closeErr:=f.Close()
		if written>item.Size-offset { root.Remove(part);return errors.New("Загрузка превышает ожидаемый размер") }
		if readErr!=nil { return readErr }
		if syncErr!=nil { return syncErr }
		if closeErr!=nil { return closeErr }
		if written!=item.Size-offset { return errors.New("Загрузка прервана: недостающие байты сохранены") }
	}
	if err:=ctx.Err();err!=nil { return err }
	if err:=verifyJar(root,part,item);err!=nil { root.Remove(part);return err }
	if _,exists,err:=regularSize(root,name);err!=nil { return err } else if exists {
		return errors.New("Конечный файл уже существует и не был заменён")
	}
	if err:=root.Rename(part,name);err!=nil { return err }
	progress(item.Size,item.Size)
	return nil
}

type downloadProgress struct {
	writer io.Writer
	progress func(int64,int64)
	n,total int64
}

func (w *downloadProgress) Write(p []byte) (int,error) {
	n,err:=w.writer.Write(p)
	w.n+=int64(n)
	w.progress(w.n,w.total)
	return n,err
}
