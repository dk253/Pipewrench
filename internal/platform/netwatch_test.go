package platform

import "testing"

func TestFingerprint(t *testing.T) {
	base := []ifaceSample{
		{Name: "lo0", Up: true, Loopback: true, Addrs: []string{"127.0.0.1/8"}},
		{Name: "en0", Up: true, Addrs: []string{"192.168.1.5/24", "fe80::1/64"}},
	}
	fp := fingerprint(base)

	// Order and link-local / loopback changes don't matter.
	same := []ifaceSample{
		{Name: "en0", Up: true, Addrs: []string{"fe80::2/64", "192.168.1.5/24"}},
		{Name: "lo0", Up: true, Loopback: true, Addrs: []string{"127.0.0.1/8", "::1/128"}},
	}
	if fingerprint(same) != fp {
		t.Fatalf("expected equal:\n%s\n%s", fp, fingerprint(same))
	}

	// VPN comes up.
	vpn := append([]ifaceSample{{Name: "utun3", Up: true, Addrs: []string{"10.8.0.2/32"}}}, base...)
	if fingerprint(vpn) == fp {
		t.Fatal("VPN interface should change fingerprint")
	}

	// IP change.
	moved := []ifaceSample{{Name: "en0", Up: true, Addrs: []string{"10.0.0.7/24"}}}
	if fingerprint(moved) == fp {
		t.Fatal("address change should change fingerprint")
	}

	// Down interfaces without addresses are ignored.
	noise := append([]ifaceSample{{Name: "awdl0", Up: false}}, base...)
	if fingerprint(noise) != fp {
		t.Fatal("down, address-less interface should be ignored")
	}
}

func TestSampleInterfaces(t *testing.T) {
	if fingerprint(sampleInterfaces()) == "" {
		t.Log("no non-loopback interfaces (fine in some sandboxes)")
	}
}
