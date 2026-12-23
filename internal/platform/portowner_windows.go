//go:build windows

package platform

import (
	"encoding/binary"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	iphlpapi                = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetExtendedTcpTable = iphlpapi.NewProc("GetExtendedTcpTable")
)

const (
	tcpTableOwnerPIDListener = 3
	errInsufficientBuffer    = 122
	afInet                   = 2
	afInet6                  = 23
	row4Size                 = 24 // MIB_TCPROW_OWNER_PID
	row6Size                 = 56 // MIB_TCP6ROW_OWNER_PID
)

func portOwnerInfo(port int) (OwnerInfo, error) {
	for _, af := range []uint32{afInet, afInet6} {
		pid, err := findListenerPID(af, port)
		if err != nil {
			return OwnerInfo{}, err
		}
		if pid != 0 {
			return OwnerInfo{PID: int(pid), Name: processName(pid)}, nil
		}
	}
	return OwnerInfo{}, nil
}

func findListenerPID(af uint32, port int) (uint32, error) {
	var size uint32
	buf := make([]byte, 16*1024)
	for {
		size = uint32(len(buf)) //nolint:gosec // buffer is a few KB
		r, _, _ := procGetExtendedTcpTable.Call(
			uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), //nolint:gosec // Win32 API call with Go-owned buffers
			0, uintptr(af), tcpTableOwnerPIDListener, 0)
		if r == 0 {
			break
		}
		if r == errInsufficientBuffer {
			buf = make([]byte, size+1024)
			continue
		}
		return 0, windows.Errno(r)
	}
	n := binary.LittleEndian.Uint32(buf[0:4])
	rowSize, portOff, pidOff := row4Size, 8, 20
	if af == afInet6 {
		rowSize, portOff, pidOff = row6Size, 20, 52
	}
	for i := 0; i < int(n); i++ {
		off := 4 + i*rowSize
		if off+rowSize > len(buf) {
			break
		}
		row := buf[off : off+rowSize]
		raw := binary.LittleEndian.Uint32(row[portOff : portOff+4])
		p := int((raw&0xff)<<8 | (raw>>8)&0xff) // port is in network byte order in the low 16 bits
		if p == port {
			return binary.LittleEndian.Uint32(row[pidOff : pidOff+4]), nil
		}
	}
	return 0, nil
}

func processName(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h) //nolint:errcheck // best effort
	buf := make([]uint16, windows.MAX_PATH)
	n := uint32(len(buf)) //nolint:gosec // MAX_PATH
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return ""
	}
	return strings.TrimSuffix(filepath.Base(windows.UTF16ToString(buf[:n])), ".exe")
}
