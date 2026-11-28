package main

import (
	"syscall"
	"unsafe"
)

var getDiskFree = kernel.NewProc("GetDiskFreeSpaceExW")

func diskFree(path string) (uint64,error) {
	p,err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0,err
	}
	var available uint64
	n,_,err := getDiskFree.Call(uintptr(unsafe.Pointer(p)),uintptr(unsafe.Pointer(&available)),0,0)
	if n==0 {
		return 0,err
	}
	return available,nil
}
