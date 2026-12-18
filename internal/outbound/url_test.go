package outbound

import "testing"

func TestCheckBlocksMetadataAllowsLoopback(t *testing.T) {
	blocked := []string{
		"http://169.254.169.254/latest/meta-data",
		"http://169.254.1.1/",
		"http://[fe80::1]/",
		"http://metadata.google.internal/",
		"http://100.100.100.200/",
		"http://0.0.0.0/",
	}
	for _, raw := range blocked {
		if err := Check(raw); err == nil {
			t.Errorf("expected block for %s", raw)
		}
	}
	allowed := []string{
		"http://127.0.0.1:8080/hook",
		"http://10.1.0.5/hook",
		"https://192.168.1.20/hook",
	}
	for _, raw := range allowed {
		if err := Check(raw); err != nil {
			t.Errorf("expected allow for %s: %v", raw, err)
		}
	}
}
