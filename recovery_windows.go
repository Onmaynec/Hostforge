package main

import (
	"strconv"
	"syscall"
	"unsafe"
)

var recoveryTimes=kernel.NewProc("GetProcessTimes")
var recoveryImage=kernel.NewProc("QueryFullProcessImageNameW")

func inspectProcess(pid int) (processEvidence,string) {
	// PROCESS_QUERY_LIMITED_INFORMATION only; never request termination rights.
	h,err:=syscall.OpenProcess(0x1000,false,uint32(pid))
	if err==syscall.Errno(87) { return processEvidence{},"absent" }
	if err!=nil { return processEvidence{},"unknown" }
	defer syscall.CloseHandle(h)
	var created,exited,kernelTime,userTime syscall.Filetime
	ok,_,_:=recoveryTimes.Call(uintptr(h),uintptr(unsafe.Pointer(&created)),uintptr(unsafe.Pointer(&exited)),uintptr(unsafe.Pointer(&kernelTime)),uintptr(unsafe.Pointer(&userTime)))
	if ok==0 { return processEvidence{},"unknown" }
	if exited.HighDateTime!=0 || exited.LowDateTime!=0 { return processEvidence{},"absent" }
	buf:=make([]uint16,32768)
	size:=uint32(len(buf))
	ok,_,_ = recoveryImage.Call(uintptr(h),0,uintptr(unsafe.Pointer(&buf[0])),uintptr(unsafe.Pointer(&size)))
	if ok==0 || size==0 || size>uint32(len(buf)) { return processEvidence{},"unknown" }
	start:=uint64(created.HighDateTime)<<32|uint64(created.LowDateTime)
	if start==0 { return processEvidence{},"unknown" }
	return processEvidence{Start:strconv.FormatUint(start,10),Image:syscall.UTF16ToString(buf[:size])},"observed"
}
