package compose

import "testing"

func TestBuildExecutionPlanOrderingAndCycleDetection(t *testing.T) {
	valid := `
services:
  web:
    image: nginx:1.27-alpine
    depends_on:
      - api
    ports:
      - "127.0.0.1:8080:80"
  api:
    image: ghcr.io/acme/api:1.2
    volumes:
      - appdata:/data
volumes:
  appdata: {}
`
	steps, err := BuildExecutionPlan(valid, "default", "gptstage0")
	if err != nil {
		t.Fatalf("BuildExecutionPlan failed: %v", err)
	}
	if len(steps) != 2 || steps[0].Service != "api" || steps[1].Service != "web" {
		t.Fatalf("expected api before web, got %+v", steps)
	}

	cyclic := `
services:
  a:
    image: alpine:3.20
    depends_on: [b]
  b:
    image: alpine:3.20
    depends_on: [a]
`
	if _, err := BuildExecutionPlan(cyclic, "default", "gptstage0"); err == nil {
		t.Fatal("expected cycle detection error")
	}
}
