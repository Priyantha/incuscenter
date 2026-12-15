package compose

import (
	"testing"
)

func TestAnalyzeWithOptionsDotEnvProfilesAndSecrets(t *testing.T) {
	rawYAML := `
services:
  web:
    image: nginx:${NGINX_TAG:-1.27-alpine}
    environment:
      - APP_ENV=${APP_ENV}
    ports:
      - "8080:80"
  debug:
    image: busybox:latest
    profiles:
      - debug
configs:
  app_conf:
    content: "server_name example.com;"
secrets:
  db_pass:
    environment: DB_PASSWORD
`
	dotenv := `
# Production overrides
APP_ENV=production
DB_PASSWORD="super-secret-value"
`
	res, err := AnalyzeWithOptions(rawYAML, Options{
		DotEnv:         dotenv,
		ActiveProfiles: nil,
	})
	if err != nil {
		t.Fatalf("AnalyzeWithOptions failed: %v", err)
	}
	if len(res.Services) != 1 || res.Services[0].Name != "web" {
		t.Fatalf("expected only 'web' service (debug filtered by profile), got %+v", res.Services)
	}
	if res.Services[0].Image != "nginx:1.27-alpine" {
		t.Fatalf("expected default substitution nginx:1.27-alpine, got %q", res.Services[0].Image)
	}
	if len(res.Variables) != 0 {
		t.Fatalf("expected 0 unresolved variables, got %v", res.Variables)
	}

	// Now activate the 'debug' profile and confirm both services are included
	res2, err := AnalyzeWithOptions(rawYAML, Options{
		DotEnv:         dotenv,
		ActiveProfiles: []string{"debug"},
	})
	if err != nil {
		t.Fatalf("AnalyzeWithOptions(debug) failed: %v", err)
	}
	if len(res2.Services) != 2 {
		t.Fatalf("expected 2 services when debug profile active, got %d", len(res2.Services))
	}
}
