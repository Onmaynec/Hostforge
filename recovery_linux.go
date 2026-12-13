package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func linuxStart(data string) string {
	end:=strings.LastIndex(data,")")
	if end<0 { return "" }
	fields:=strings.Fields(data[end+1:])
	if len(fields)<=19 { return "" }
	if _,err:=strconv.ParseUint(fields[19],10,64);err!=nil { return "" }
	return fields[19]
}

func inspectProcess(pid int) (processEvidence,string) {
	dir:=filepath.Join("/proc",strconv.Itoa(pid))
	b,err:=os.ReadFile(filepath.Join(dir,"stat"))
	if os.IsNotExist(err) { return processEvidence{},"absent" }
	if err!=nil { return processEvidence{},"unknown" }
	start:=linuxStart(string(b))
	image,err:=os.Readlink(filepath.Join(dir,"exe"))
	if err!=nil || start=="" || image=="" { return processEvidence{},"unknown" }
	boot,err:=os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err!=nil || strings.TrimSpace(string(boot))=="" { return processEvidence{},"unknown" }
	again,err:=os.ReadFile(filepath.Join(dir,"stat"))
	if err!=nil || linuxStart(string(again))!=start { return processEvidence{},"unknown" }
	return processEvidence{Start:start,Image:image,Boot:strings.TrimSpace(string(boot))},"observed"
}
