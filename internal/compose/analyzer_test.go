package compose

import "testing"

func TestAnalyzeComposeSafetyRules(t *testing.T) {
	sample := `
services:
  api:
    image: registry.example.org/team/api:2
    volumes: ["appdata:/data"]
    unknown_knob: true
  web:
    image: registry.example.org/team/web:1
    ports: ["127.0.0.1:8080:80"]
    volumes: ["/var/run/docker.sock:/var/run/docker.sock"]
    depends_on:
      api:
        condition: service_healthy
volumes:
  appdata: {}
`
	res, err := Analyze(sample)
	if err != nil {
		t.Fatalf("Analyze failed: %v", err)
	}
	if res.Status != "blocked" {
		t.Fatalf("expected status=blocked, got %q", res.Status)
	}
	if res.Summary.Block < 3 {
		t.Fatalf("expected at least 3 blocking findings (unknown_knob, docker.sock, service_healthy), got %d", res.Summary.Block)
	}
	if res.Summary.Pin != 2 {
		t.Fatalf("expected 2 image pin findings, got %d", res.Summary.Pin)
	}
	if res.Summary.Translate < 1 {
		t.Fatalf("expected named volume appdata:/data to translate, got %d", res.Summary.Translate)
	}
	if res.Summary.Confirm < 1 {
		t.Fatalf("expected localhost port to require confirmation, got %d", res.Summary.Confirm)
	}
}
