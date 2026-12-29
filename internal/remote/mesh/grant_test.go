package mesh

import (
	"crypto/rand"
	"strings"
	"testing"
)

func newGrant() Grant {
	return Grant{Epoch: rand.Text(), Name: rand.Text(), Secret: rand.Text(), Bootstrap: "tcp://9.9.9.9:11010", Address: HostIP}
}

func TestGrant(t *testing.T) {
	g := newGrant()
	for _, addr := range []string{HostIP, "10.134.56.2", "10.134.56.254"} {
		g.Address = addr
		for _, stun := range []string{"", "8.8.8.8:3478", "8.8.8.8:3478,8.8.4.4:3478"} {
			g.STUN = stun
			if err := Validate(g); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, addr := range []string{"", "10.134.56.0", "10.134.56.255", "10.134.55.2", "10.134.56.1/24", "::ffff:10.134.56.2"} {
		g.Address = addr
		if err := Validate(g); err == nil {
			t.Errorf("accepted virtual address %q", addr)
		}
	}

	g.Address = HostIP
	for _, field := range []*string{&g.Epoch, &g.Name, &g.Secret} {
		orig := *field
		for _, bad := range []string{"", orig[:25], orig + "A", "a" + orig[1:], orig[:25] + "\n", orig[:25] + "1"} {
			*field = bad
			if err := Validate(g); err == nil || strings.Contains(err.Error(), g.Name) && g.Name != "" {
				t.Fatal("accepted or disclosed an invalid grant")
			}
		}
		*field = orig
	}
	g.Epoch = g.Secret
	if err := Validate(g); err == nil {
		t.Fatal("accepted shared secret as epoch")
	}
	if err := Validate(Grant{}); err == nil {
		t.Fatal("accepted empty grant")
	}
}

func TestEndpoint(t *testing.T) {
	valid := newGrant().Bootstrap
	for _, addr := range []string{
		"0.1.1.1", "10.1.1.1", "127.0.0.1", "100.64.0.1", "100.100.100.200", "168.63.129.16", "169.254.169.254",
		"172.16.0.1", "192.0.0.9", "192.0.2.3", "192.88.99.1", "192.168.2.3", "198.18.0.1", "198.51.100.1",
		"203.0.113.1", "224.0.0.1", "240.0.0.1", "255.255.255.255", "[::1]", "[::ffff:8.8.8.8]", "example.org", "u@8.8.8.8",
	} {
		if ValidateEndpoint("tcp://"+addr+":80", "") == nil || ValidateEndpoint(valid, addr+":3478") == nil {
			t.Errorf("accepted non-public or ambiguous host %q", addr)
		}
	}
	for _, s := range []string{"", "8.8.8.8:11010", "udp://8.8.8.8:80", "tcp://8.8.8.8", valid + "/", valid + "?q", valid + "#test", valid + "\n", "tcp://8.8.8.8:0", "tcp://8.8.8.8:01", "tcp://8.8.8.8:65536"} {
		if ValidateEndpoint(s, "") == nil {
			t.Errorf("accepted malformed bootstrap %q", s)
		}
	}
	for _, s := range []string{"9.9.9.9:11010", "9.9.9.9:3478", "tcp://8.8.8.8:3478", "8.8.8.8:0", "8.8.8.8:3478,", "8.8.8.8:3,8.8.8.8:4", "8.8.8.8:3,8.8.4.4:4,1.1.1.1:5"} {
		if ValidateEndpoint(valid, s) == nil {
			t.Errorf("accepted invalid STUN %q", s)
		}
	}
}
