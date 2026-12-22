package main

import (
	"strconv"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func systemMemory() int64 {
	// MEMORYSTATUSEX
	status := struct {
		length, load                                                   uint32
		total, avail, totalPage, availPage, totalVirtual, availVirtual uint64
		availExtended                                                  uint64
	}{}
	status.length = uint32(unsafe.Sizeof(status))
	proc := windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")
	if ok, _, _ := proc.Call(uintptr(unsafe.Pointer(&status))); ok == 0 {
		return 0
	}
	return int64(status.total)
}

// platformVersion is the version of Windows' universal API contract
// ("19.0.0"), by which Chrome tells Windows 11 (13 and later) from 10.
func platformVersion() string {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\WindowsRuntime\WellKnownContracts`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer key.Close()
	v, _, err := key.GetIntegerValue("Windows.Foundation.UniversalApiContract")
	if err != nil {
		return ""
	}
	return strconv.FormatUint(v>>16, 10) + "." + strconv.FormatUint(v&0xffff, 10) + ".0"
}

func systemLanguages() []string {
	langs, _ := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	return langs
}
