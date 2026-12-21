package meter

import "testing"

// Adapters only: up Ethernet, Wi-Fi or cellular interfaces, not loopback,
// tunnels or bridges, whose traffic an adapter already counted.
func TestNetBytes(t *testing.T) {
	net, ok := NetBytes()
	if !ok {
		t.Fatal("routing sysctl unreadable")
	}
	if len(net) == 0 {
		t.Skip("no adapter up")
	}
	for id, c := range net {
		t.Logf("interface %s: %d bytes in, %d out", id, c[0], c[1])
	}
}
