package incus

import (
	"context"
	"testing"
)

func TestDemoConnectorOSVariantsAndIncusOSAPI(t *testing.T) {
	ctx := context.Background()

	// Ubuntu demo host is NOT IncusOS.
	ub := NewDemoConnectorWithOS("ub01", true, "ubuntu")
	if info, err := ub.DetectIncusOS(ctx); err != nil || info.IsIncusOS {
		t.Fatalf("ubuntu host should not report IsIncusOS=true: %+v err=%v", info, err)
	}
	if si, _ := ub.GetServerInfo(ctx); si.Environment.OSName != "Ubuntu" {
		t.Fatalf("expected Ubuntu, got %s", si.Environment.OSName)
	}

	// Debian demo host reports Debian 13 (trixie).
	deb := NewDemoConnectorWithOS("deb01", false, "debian")
	if si, _ := deb.GetServerInfo(ctx); si.Environment.OSName != "Debian GNU/Linux" {
		t.Fatalf("expected Debian GNU/Linux, got %s", si.Environment.OSName)
	}

	// IncusOS demo host implements full /os/1.0 API simulation.
	ios := NewDemoConnectorWithOS("incusos01", true, "incusos")
	info, err := ios.DetectIncusOS(ctx)
	if err != nil || !info.IsIncusOS || info.OSVersion == "" {
		t.Fatalf("expected IsIncusOS=true, got %+v err=%v", info, err)
	}
	if _, err := ios.GetIncusOSUpdate(ctx); err != nil {
		t.Fatalf("GetIncusOSUpdate: %v", err)
	}
	if _, err := ios.TriggerIncusOSUpdateCheck(ctx); err != nil {
		t.Fatalf("TriggerIncusOSUpdateCheck: %v", err)
	}
	if _, err := ios.GetIncusOSSecurity(ctx); err != nil {
		t.Fatalf("GetIncusOSSecurity: %v", err)
	}
	if err := ios.UpdateIncusOSLogging(ctx, map[string]any{"config": map[string]any{"syslog": map[string]any{"address": "syslog.example.com:6514", "protocol": "tls"}}}); err != nil {
		t.Fatalf("UpdateIncusOSLogging: %v", err)
	}
	apps, err := ios.ListIncusOSApplications(ctx)
	if err != nil || len(apps) < 2 {
		t.Fatalf("expected IncusOS apps, got %+v err=%v", apps, err)
	}
	if err := ios.IncusOSApplicationAction(ctx, "incus", "restart"); err != nil {
		t.Fatalf("IncusOSApplicationAction: %v", err)
	}
}
