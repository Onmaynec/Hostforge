package main

import (
	"syscall"
	"unsafe"
)

var processMemoryInfo = syscall.NewLazyDLL("psapi.dll").NewProc("GetProcessMemoryInfo")

type memoryCounters struct {
	Size uint32
	PageFaultCount uint32
	PeakWorkingSetSize uintptr
	WorkingSetSize uintptr
	QuotaPeakPagedPoolUsage uintptr
	QuotaPagedPoolUsage uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage uintptr
	PagefileUsage uintptr
	PeakPagefileUsage uintptr
}

func processMemory(pid int) (uint64,error) {
	p,err:=syscall.OpenProcess(0x0400|0x0010,false,uint32(pid))
	if err!=nil { return 0,err }
	defer syscall.CloseHandle(p)
	var counters memoryCounters
	counters.Size=uint32(unsafe.Sizeof(counters))
	n,_,err:=processMemoryInfo.Call(uintptr(p),uintptr(unsafe.Pointer(&counters)),uintptr(counters.Size))
	if n==0 { return 0,err }
	return uint64(counters.WorkingSetSize),nil
}
