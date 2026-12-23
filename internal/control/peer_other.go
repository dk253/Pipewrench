//go:build !darwin && !linux && !windows

package control

import "net"

func peerAllowed(net.Conn) bool { return true }
