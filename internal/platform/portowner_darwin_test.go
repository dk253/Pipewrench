//go:build darwin

package platform

import (
	"net"
	"os"
	"testing"
)

func TestParseLsof(t *testing.T) {
	got := parseLsof([]byte("p123\nccom.docker.backend\nn127.0.0.1:5672\np456\ncother\n"))
	if got.PID != 123 || got.Name != "com.docker.backend" {
		t.Fatalf("got %+v", got)
	}
	if (parseLsof(nil) != OwnerInfo{}) {
		t.Fatal("empty should be zero")
	}
}

func TestPortOwnerSelf(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	port := ln.Addr().(*net.TCPAddr).Port
	info, err := PortOwnerInfo(port)
	if err != nil {
		t.Skipf("lsof unavailable: %v", err)
	}
	if info.PID != os.Getpid() || info.Name != AppName {
		t.Fatalf("got %+v", info)
	}
}
