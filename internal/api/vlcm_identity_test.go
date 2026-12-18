// Resolver-only identity tests for vLCM per-member SSH selection.
// No SSH commands, updates, or evacuations are performed.
package api

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"incuscenter/internal/incus"
)

type identityProbe struct {
	*vlcmSSHStubConnector
	unavailable bool
}

func (p *identityProbe) GetServerInfo(ctx context.Context) (*incus.ServerInfo, error) {
	if p.unavailable {
		return nil, fmt.Errorf("identity unavailable")
	}
	return p.vlcmSSHStubConnector.GetServerInfo(ctx)
}

func TestVLCMIdentity(t *testing.T) {
	for _, test := range []string{"unique", "duplicate_name", "missing_info", "empty_name"} {
		t.Run(test, func(t *testing.T) {
			ctx := context.Background()
			c := paritySetup(t, http.NotFound)
			base, _, err := c.s.collector.GetConnector(ctx, "target")
			if err != nil {
				t.Fatal(err)
			}
			add := func(id, endpoint string) *identityProbe {
				_, err := c.s.collector.CreateHost(ctx, incus.HostRecord{ID: id, Name: id, TransportType: incus.TransportSSHUnix, Endpoint: endpoint, Enabled: true}, incus.HostCredentials{})
				if err != nil {
					t.Fatal(err)
				}
				p := &identityProbe{vlcmSSHStubConnector: &vlcmSSHStubConnector{Connector: base, serverName: "node1"}}
				c.s.collector.RegisterConnector(id, p)
				c.s.collector.PollHost(ctx, id)
				return p
			}
			const wanted = "https://192.0.2.2:8443"
			if test == "duplicate_name" {
				add("cluster-a", "https://192.0.2.1:8443")
			}
			b := add("cluster-b", wanted)
			if test == "missing_info" {
				b.unavailable = true
			}
			if test == "empty_name" {
				b.serverName = ""
			}
			executor, id, err := c.s.resolveMemberSSHConnector(ctx, "node1", wanted)
			t.Logf("target=cluster-b selected=%q err=%v", id, err)
			if test == "unique" && (err != nil || id != "cluster-b") {
				t.Fatal("valid target rejected")
			}
			if test == "duplicate_name" && (err != nil || id != "cluster-b") {
				t.Fatal("selected a different cluster despite explicit URL")
			}
			if (test == "missing_info" || test == "empty_name") && (err == nil || executor != nil) {
				t.Error("expected refusal when fresh identity cannot be verified")
			}
		})
	}
}
