package compose

import (
	"context"
	"testing"
)

func TestProtocolAwareDuplicatePorts(t *testing.T) {
	for _, ports := range []string{
		"['31053:53/tcp', '31053:53/udp']",
		"[{target: 53, published: '31053'}, {target: 53, published: '31053', protocol: udp}]",
	} {
		filename := writeCompose(t, "services: {worker: {image: busybox:1.37.0, ports: "+ports+"}}")
		if _, err := Load(context.Background(), Options{Filename: filename}); err != nil {
			t.Fatalf("valid mixed protocol rejected: %v", err)
		}
	}
	for _, ports := range []string{
		"['31053:53/udp', '31053:54/udp']",
		"['31053:53', {target: 54, published: '31053', protocol: tcp}]",
		"[{target: 53, published: '31053', protocol: udp}, {target: 54, published: '31053', protocol: udp}]",
	} {
		filename := writeCompose(t, "services: {worker: {image: busybox:1.37.0, ports: "+ports+"}}")
		if _, err := Load(context.Background(), Options{Filename: filename}); err == nil {
			t.Fatalf("same protocol duplicate accepted: %s", ports)
		}
	}
}
