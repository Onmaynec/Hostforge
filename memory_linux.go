package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

func processMemory(pid int) (uint64,error) {
	content,err:=os.ReadFile(fmt.Sprintf("/proc/%d/statm",pid))
	if err!=nil { return 0,err }
	fields:=strings.Fields(string(content))
	if len(fields)<2 { return 0,errors.New("Не удалось прочитать объём памяти процесса") }
	pages,err:=strconv.ParseUint(fields[1],10,64)
	return pages*uint64(os.Getpagesize()),err
}
