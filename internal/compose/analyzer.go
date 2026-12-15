// Package compose parses Docker Compose YAML into a non-destructive Incus translation plan (CP01–CP06, CP10).
// No Incus resources are ever created during analysis.
package compose

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Decision classifies how a Compose field maps to Incus 7.x.
type Decision string

const (
	DecisionPin       Decision = "pin"       // Must resolve tag to pinned platform digest
	DecisionTranslate Decision = "translate" // Direct translation to Incus config/devices
	DecisionConfirm   Decision = "confirm"   // Requires explicit operator confirmation (e.g. localhost ports, env vars)
	DecisionBlock     Decision = "block"     // Unsupported or unsafe; blocks execution until resolved
)

// Finding describes the translation decision for a single Compose field path.
type Finding struct {
	Service  string   `json:"service"`
	Path     string   `json:"path"`
	Value    string   `json:"value"`
	Decision Decision `json:"decision"`
	Reason   string   `json:"reason"`
}

// ServiceSummary summarizes one Compose service for preview in the UI.
type ServiceSummary struct {
	Name       string   `json:"name"`
	Image      string   `json:"image"`
	Entrypoint string   `json:"entrypoint,omitempty"`
	Command    string   `json:"command,omitempty"`
	Volumes    []string `json:"volumes"`
	Ports      []string `json:"ports"`
	EnvVars    []string `json:"env_vars"`
	Variables  []string `json:"variables"` // ${VAR} placeholders requiring explicit input (CP02)
}

// AnalysisResult is the complete, non-destructive plan produced from a Compose file.
type AnalysisResult struct {
	Status       string           `json:"status"` // "ready", "needs_confirmation", "blocked"
	Services     []ServiceSummary `json:"services"`
	NamedVolumes []string         `json:"named_volumes"`
	Networks     []string         `json:"networks"`
	Variables    []string         `json:"variables"`
	Findings     []Finding        `json:"findings"`
	Summary      struct {
		Pin       int `json:"pin"`
		Translate int `json:"translate"`
		Confirm   int `json:"confirm"`
		Block     int `json:"block"`
	} `json:"summary"`
}

var varRegex = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?:[:\-?][^}]*)?\}`)

var knownServiceKeys = map[string]bool{
	"image": true, "container_name": true, "command": true, "entrypoint": true,
	"environment": true, "env_file": true, "ports": true, "expose": true,
	"volumes": true, "networks": true, "depends_on": true, "restart": true,
	"healthcheck": true, "deploy": true, "working_dir": true, "user": true,
	"labels": true, "configs": true, "secrets": true, "build": true,
	"privileged": true, "network_mode": true, "profiles": true,
}

// Analyze parses a Docker Compose YAML document and returns a structured translation plan (CP01).
func Analyze(rawYAML string) (*AnalysisResult, error) {
	if strings.TrimSpace(rawYAML) == "" {
		return nil, fmt.Errorf("compose YAML is empty")
	}

	var doc map[string]any
	if err := yaml.Unmarshal([]byte(rawYAML), &doc); err != nil {
		return nil, fmt.Errorf("invalid YAML syntax: %w", err)
	}

	res := &AnalysisResult{
		Services:     []ServiceSummary{},
		NamedVolumes: []string{},
		Networks:     []string{},
		Variables:    []string{},
		Findings:     []Finding{},
	}

	// Collect ${VAR} interpolations across the document (CP02 — never silently use portal env).
	varSet := make(map[string]bool)
	for _, m := range varRegex.FindAllStringSubmatch(rawYAML, -1) {
		if len(m) > 1 {
			varSet[m[1]] = true
		}
	}
	for v := range varSet {
		res.Variables = append(res.Variables, v)
	}
	sort.Strings(res.Variables)
	if len(res.Variables) > 0 {
		res.Findings = append(res.Findings, Finding{
			Service:  "*",
			Path:     "variables",
			Value:    strings.Join(res.Variables, ", "),
			Decision: DecisionConfirm,
			Reason:   "Explicit input required for Compose variables; IncusCenter never reads portal server environment variables (CP02).",
		})
	}

	// Top-level named volumes
	declaredVolumes := make(map[string]bool)
	if vols, ok := doc["volumes"].(map[string]any); ok {
		for k := range vols {
			declaredVolumes[k] = true
			res.NamedVolumes = append(res.NamedVolumes, k)
		}
		sort.Strings(res.NamedVolumes)
	}

	// Top-level networks
	if nets, ok := doc["networks"].(map[string]any); ok {
		for k := range nets {
			res.Networks = append(res.Networks, k)
		}
		sort.Strings(res.Networks)
	}

	servicesRaw, ok := doc["services"].(map[string]any)
	if !ok || len(servicesRaw) == 0 {
		return nil, fmt.Errorf("compose file must contain a non-empty 'services' mapping")
	}

	svcNames := make([]string, 0, len(servicesRaw))
	for name := range servicesRaw {
		svcNames = append(svcNames, name)
	}
	sort.Strings(svcNames)

	for _, svcName := range svcNames {
		svcMap, ok := servicesRaw[svcName].(map[string]any)
		if !ok {
			res.Findings = append(res.Findings, Finding{
				Service:  svcName,
				Path:     "services." + svcName,
				Decision: DecisionBlock,
				Reason:   "Service definition must be a YAML mapping.",
			})
			continue
		}

		sum := ServiceSummary{
			Name:      svcName,
			Volumes:   []string{},
			Ports:     []string{},
			EnvVars:   []string{},
			Variables: []string{},
		}

		// Detect unknown keys first (CP01)
		keys := make([]string, 0, len(svcMap))
		for k := range svcMap {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if !knownServiceKeys[k] {
				res.Findings = append(res.Findings, Finding{
					Service:  svcName,
					Path:     fmt.Sprintf("services.%s.%s", svcName, k),
					Value:    fmt.Sprintf("%v", svcMap[k]),
					Decision: DecisionBlock,
					Reason:   "Unknown or unsupported Compose field; blocked to prevent partial silent translation (CP01).",
				})
			}
		}

		// build -> block (CP10)
		if b, exists := svcMap["build"]; exists {
			res.Findings = append(res.Findings, Finding{
				Service:  svcName,
				Path:     fmt.Sprintf("services.%s.build", svcName),
				Value:    fmt.Sprintf("%v", b),
				Decision: DecisionBlock,
				Reason:   "Host image builds are not supported on the direct Incus OCI route; build and push to a registry or use a Docker VM (CP10).",
			})
		}

		// privileged -> block (AP06 / CP10)
		if priv, ok := svcMap["privileged"].(bool); ok && priv {
			res.Findings = append(res.Findings, Finding{
				Service:  svcName,
				Path:     fmt.Sprintf("services.%s.privileged", svcName),
				Value:    "true",
				Decision: DecisionBlock,
				Reason:   "Privileged containers are blocked by default security policy; evaluate an Incus VM instead.",
			})
		}

		// network_mode: host -> block
		if nm, ok := svcMap["network_mode"].(string); ok && nm != "" {
			res.Findings = append(res.Findings, Finding{
				Service:  svcName,
				Path:     fmt.Sprintf("services.%s.network_mode", svcName),
				Value:    nm,
				Decision: DecisionBlock,
				Reason:   fmt.Sprintf("network_mode=%q cannot be mapped safely to isolated Incus networks.", nm),
			})
		}

		// image -> pin (RG05)
		if img, ok := svcMap["image"].(string); ok && strings.TrimSpace(img) != "" {
			sum.Image = strings.TrimSpace(img)
			res.Findings = append(res.Findings, Finding{
				Service:  svcName,
				Path:     fmt.Sprintf("services.%s.image", svcName),
				Value:    sum.Image,
				Decision: DecisionPin,
				Reason:   "Verify registry access and resolve tag to an immutable platform SHA-256 digest before deploy (RG05).",
			})
		} else if _, hasBuild := svcMap["build"]; !hasBuild {
			res.Findings = append(res.Findings, Finding{
				Service:  svcName,
				Path:     fmt.Sprintf("services.%s.image", svcName),
				Decision: DecisionBlock,
				Reason:   "Missing 'image' reference.",
			})
		}

		// entrypoint & command (CP03)
		if ep, exists := svcMap["entrypoint"]; exists {
			sum.Entrypoint = formatCmd(ep)
			res.Findings = append(res.Findings, Finding{
				Service:  svcName,
				Path:     fmt.Sprintf("services.%s.entrypoint", svcName),
				Value:    sum.Entrypoint,
				Decision: DecisionTranslate,
				Reason:   "Maps to Incus oci.entrypoint while preserving argument boundaries (CP03).",
			})
		}
		if cmd, exists := svcMap["command"]; exists {
			sum.Command = formatCmd(cmd)
			res.Findings = append(res.Findings, Finding{
				Service:  svcName,
				Path:     fmt.Sprintf("services.%s.command", svcName),
				Value:    sum.Command,
				Decision: DecisionTranslate,
				Reason:   "Combined carefully with image entrypoint into oci.entrypoint (CP03).",
			})
		}

		// environment (AP03)
		switch env := svcMap["environment"].(type) {
		case []any:
			for _, item := range env {
				s := fmt.Sprintf("%v", item)
				sum.EnvVars = append(sum.EnvVars, s)
			}
		case map[string]any:
			for k, v := range env {
				sum.EnvVars = append(sum.EnvVars, fmt.Sprintf("%s=%v", k, v))
			}
		}
		if len(sum.EnvVars) > 0 {
			res.Findings = append(res.Findings, Finding{
				Service:  svcName,
				Path:     fmt.Sprintf("services.%s.environment", svcName),
				Value:    fmt.Sprintf("%d variables", len(sum.EnvVars)),
				Decision: DecisionTranslate,
				Reason:   "Translates to Incus environment.* keys (keep secrets in vault references, AP08).",
			})
		}

		// volumes (CP05, CP10)
		if volList, ok := svcMap["volumes"].([]any); ok {
			for i, rawVol := range volList {
				vs := fmt.Sprintf("%v", rawVol)
				sum.Volumes = append(sum.Volumes, vs)
				vPath := fmt.Sprintf("services.%s.volumes[%d]", svcName, i)
				if strings.Contains(vs, "docker.sock") {
					res.Findings = append(res.Findings, Finding{
						Service:  svcName,
						Path:     vPath,
						Value:    vs,
						Decision: DecisionBlock,
						Reason:   "Mounting docker.sock requires Docker Engine; deploy this workload inside an Incus VM instead (CP10).",
					})
					continue
				}
				src := strings.SplitN(vs, ":", 2)[0]
				if strings.HasPrefix(src, ".") || strings.HasPrefix(src, "/") {
					res.Findings = append(res.Findings, Finding{
						Service:  svcName,
						Path:     vPath,
						Value:    vs,
						Decision: DecisionConfirm,
						Reason:   "Host bind mount detected; confirm approved host path or convert to an independent Incus custom volume (DN03, CP05).",
					})
				} else if declaredVolumes[src] {
					res.Findings = append(res.Findings, Finding{
						Service:  svcName,
						Path:     vPath,
						Value:    vs,
						Decision: DecisionTranslate,
						Reason:   fmt.Sprintf("Maps named volume %q to an independent Incus filesystem volume preserved on container replacement (DN01, CP05).", src),
					})
				} else {
					res.Findings = append(res.Findings, Finding{
						Service:  svcName,
						Path:     vPath,
						Value:    vs,
						Decision: DecisionBlock,
						Reason:   fmt.Sprintf("Volume %q is not declared in top-level 'volumes:'; undeclared external volumes are never created silently (CP05).", src),
					})
				}
			}
		}

		// ports (CP04)
		if portList, ok := svcMap["ports"].([]any); ok {
			for i, rawPort := range portList {
				ps := fmt.Sprintf("%v", rawPort)
				sum.Ports = append(sum.Ports, ps)
				pPath := fmt.Sprintf("services.%s.ports[%d]", svcName, i)
				if strings.HasPrefix(ps, "127.0.0.1:") || strings.HasPrefix(ps, "localhost:") {
					res.Findings = append(res.Findings, Finding{
						Service:  svcName,
						Path:     pPath,
						Value:    ps,
						Decision: DecisionConfirm,
						Reason:   "Localhost-bound port: select target host; widening to 0.0.0.0 is strictly forbidden without explicit approval (CP04).",
					})
				} else {
					res.Findings = append(res.Findings, Finding{
						Service:  svcName,
						Path:     pPath,
						Value:    ps,
						Decision: DecisionConfirm,
						Reason:   "Maps to an Incus proxy device or network forward; confirm target listen IP and firewall policy (DN07, CP04).",
					})
				}
			}
		}

		// depends_on with service_healthy -> waits on Phase 3 stack orchestrator (CP07)
		if depMap, ok := svcMap["depends_on"].(map[string]any); ok {
			for depName, depCfg := range depMap {
				if m, ok := depCfg.(map[string]any); ok && fmt.Sprintf("%v", m["condition"]) == "service_healthy" {
					res.Findings = append(res.Findings, Finding{
						Service:  svcName,
						Path:     fmt.Sprintf("services.%s.depends_on.%s.condition", svcName, depName),
						Value:    "service_healthy",
						Decision: DecisionBlock,
						Reason:   "Dependency startup ordering with service_healthy requires the Phase 3 stack orchestrator (CP07).",
					})
				}
			}
		}

		res.Services = append(res.Services, sum)
	}

	for _, f := range res.Findings {
		switch f.Decision {
		case DecisionPin:
			res.Summary.Pin++
		case DecisionTranslate:
			res.Summary.Translate++
		case DecisionConfirm:
			res.Summary.Confirm++
		case DecisionBlock:
			res.Summary.Block++
		}
	}

	if res.Summary.Block > 0 {
		res.Status = "blocked"
	} else if res.Summary.Confirm > 0 || res.Summary.Pin > 0 {
		res.Status = "needs_confirmation"
	} else {
		res.Status = "ready"
	}

	return res, nil
}

func formatCmd(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		parts := make([]string, 0, len(t))
		for _, item := range t {
			s := fmt.Sprintf("%v", item)
			if strings.Contains(s, " ") {
				s = fmt.Sprintf("%q", s)
			}
			parts = append(parts, s)
		}
		return strings.Join(parts, " ")
	default:
		return fmt.Sprintf("%v", v)
	}
}
