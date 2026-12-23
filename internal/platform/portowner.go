package platform

import (
	"errors"
	"os"
)

// OwnerInfo identifies the process listening on a port.
type OwnerInfo struct {
	PID  int    `json:"pid"`
	Name string `json:"name"`
}

// ErrUnsupported is returned for features not available on this OS.
var ErrUnsupported = errors.New("not supported on this platform")

// PortOwner returns the name of the process listening on TCP port (any
// address), or "" if none was found.
func PortOwner(port int) (string, error) {
	info, err := PortOwnerInfo(port)
	return info.Name, err
}

// PortOwnerInfo returns the PID and name of the process listening on TCP
// port. A zero OwnerInfo means nothing was found.
func PortOwnerInfo(port int) (OwnerInfo, error) {
	info, err := portOwnerInfo(port)
	if err == nil && info.PID != 0 && info.PID == os.Getpid() {
		info.Name = AppName
	}
	return info, err
}
