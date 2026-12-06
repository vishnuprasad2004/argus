package perfaudit

import (
	"runtime"
	"syscall"
	"testing"
	"unsafe"
)

func TestAuditEnvironment(t *testing.T) {
	// MEMORYSTATUSEX, Windows API; read-only physical memory inventory.
	var status struct {
		Length, Load                                                                                         uint32
		TotalPhys, AvailPhys, TotalPageFile, AvailPageFile, TotalVirtual, AvailVirtual, AvailExtendedVirtual uint64
	}
	status.Length = uint32(unsafe.Sizeof(status))
	proc := syscall.NewLazyDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")
	ok, _, err := proc.Call(uintptr(unsafe.Pointer(&status)))
	if ok == 0 {
		t.Logf("memory unavailable: %v", err)
	} else {
		t.Logf("physical_total=%d physical_available=%d", status.TotalPhys, status.AvailPhys)
	}
	t.Logf("Go=%s OS=%s ARCH=%s NumCPU=%d GOMAXPROCS=%d", runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), runtime.GOMAXPROCS(0))
}
