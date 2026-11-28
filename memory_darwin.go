package main

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func processMemory(pid int) (uint64,error) {
	ctx,cancel:=context.WithTimeout(context.Background(),time.Second)
	defer cancel()
	b,err:=exec.CommandContext(ctx,"/bin/ps","-p",strconv.Itoa(pid),"-o","rss=").Output()
	if err!=nil { return 0,err }
	kib,err:=strconv.ParseUint(strings.TrimSpace(string(b)),10,64)
	return kib*1024,err
}
