package compose

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"incuscenter/internal/incus"
)

// ExecutionStep represents one ordered OCI service deployment derived from a Compose plan (CP07, CP08).
type ExecutionStep struct {
	Order   int                 `json:"order"`
	Service string              `json:"service"`
	Spec    incus.OCIDeploySpec `json:"spec"`
}

// BuildExecutionPlan computes topological startup order (detecting cycles) and maps each service
// into an incus.OCIDeploySpec. Refuses to proceed if the Compose file has blocking findings (CP07, CP08).
func BuildExecutionPlan(rawYAML, project, network string) ([]ExecutionStep, error) {
	analysis, err := Analyze(rawYAML)
	if err != nil {
		return nil, err
	}
	if analysis.Status == "blocked" {
		return nil, fmt.Errorf("compose plan has %d blocking finding(s); resolve blockers before execution", analysis.Summary.Block)
	}

	var doc map[string]any
	if err := yaml.Unmarshal([]byte(rawYAML), &doc); err != nil {
		return nil, err
	}
	servicesRaw, _ := doc["services"].(map[string]any)
	declaredVols, _ := doc["volumes"].(map[string]any)

	// Build dependency adjacency map for topological sort (CP07).
	deps := make(map[string][]string, len(servicesRaw))
	for svcName, raw := range servicesRaw {
		svcMap, _ := raw.(map[string]any)
		var list []string
		switch d := svcMap["depends_on"].(type) {
		case []any:
			for _, item := range d {
				list = append(list, fmt.Sprintf("%v", item))
			}
		case map[string]any:
			for k := range d {
				list = append(list, k)
			}
		}
		sort.Strings(list)
		deps[svcName] = list
	}

	order, err := topoSort(deps)
	if err != nil {
		return nil, err
	}

	if project == "" {
		project = "default"
	}
	steps := make([]ExecutionStep, 0, len(order))
	for idx, svcName := range order {
		svcMap, _ := servicesRaw[svcName].(map[string]any)
		imgRaw := strings.TrimSpace(fmt.Sprintf("%v", svcMap["image"]))
		reg, repo, tag := splitImageRef(imgRaw)

		envMap := map[string]string{}
		switch env := svcMap["environment"].(type) {
		case []any:
			for _, item := range env {
				s := fmt.Sprintf("%v", item)
				if i := strings.IndexByte(s, '='); i > 0 {
					envMap[s[:i]] = s[i+1:]
				}
			}
		case map[string]any:
			for k, v := range env {
				envMap[k] = fmt.Sprintf("%v", v)
			}
		}

		var vols []incus.OCIVolumeMount
		if vList, ok := svcMap["volumes"].([]any); ok {
			for _, rawV := range vList {
				parts := strings.Split(fmt.Sprintf("%v", rawV), ":")
				if len(parts) >= 2 && declaredVols[parts[0]] != nil {
					vols = append(vols, incus.OCIVolumeMount{
						Pool:       "local",
						VolumeName: parts[0],
						MountPath:  parts[1],
						Size:       "4GiB",
						CreateNew:  true,
					})
				}
			}
		}

		var ports []incus.OCIPortPublish
		if pList, ok := svcMap["ports"].([]any); ok {
			for i, rawP := range pList {
				if pub, ok := parsePortSpec(fmt.Sprintf("%v", rawP), i); ok {
					ports = append(ports, pub)
				}
			}
		}

		ep := ""
		if rawEP, exists := svcMap["entrypoint"]; exists {
			ep = formatCmd(rawEP)
		}

		steps = append(steps, ExecutionStep{
			Order:   idx + 1,
			Service: svcName,
			Spec: incus.OCIDeploySpec{
				Project:     project,
				Name:        svcName,
				Description: fmt.Sprintf("Deployed from Compose service %s (%s)", svcName, imgRaw),
				Registry:    reg,
				Repository:  repo,
				Tag:         tag,
				Profiles:    []string{"default"},
				Network:     network,
				Entrypoint:  ep,
				CPULimit:    "2",
				MemoryLimit: "2GiB",
				Env:         envMap,
				Volumes:     vols,
				Ports:       ports,
				AutoStart:   true,
				StartNow:    true,
			},
		})
	}
	return steps, nil
}

func topoSort(deps map[string][]string) ([]string, error) {
	names := make([]string, 0, len(deps))
	for k := range deps {
		names = append(names, k)
	}
	sort.Strings(names)

	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	state := make(map[string]int, len(deps))
	var out []string

	var visit func(n string) error
	visit = func(n string) error {
		if state[n] == visiting {
			return fmt.Errorf("circular depends_on cycle detected involving service %q", n)
		}
		if state[n] == visited {
			return nil
		}
		state[n] = visiting
		for _, dep := range deps[n] {
			if _, ok := deps[dep]; !ok {
				return fmt.Errorf("service %q depends on unknown service %q", n, dep)
			}
			if err := visit(dep); err != nil {
				return err
			}
		}
		state[n] = visited
		out = append(out, n)
		return nil
	}

	for _, n := range names {
		if err := visit(n); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func splitImageRef(img string) (registry, repo, tag string) {
	registry = "docker.io"
	tag = "latest"
	if idx := strings.LastIndex(img, ":"); idx > strings.LastIndex(img, "/") {
		tag = img[idx+1:]
		img = img[:idx]
	}
	parts := strings.SplitN(img, "/", 2)
	if len(parts) == 2 && (strings.Contains(parts[0], ".") || strings.Contains(parts[0], ":")) {
		registry = parts[0]
		repo = parts[1]
	} else {
		repo = img
	}
	return registry, repo, tag
}

func parsePortSpec(raw string, idx int) (incus.OCIPortPublish, bool) {
	proto := "tcp"
	if strings.HasSuffix(raw, "/udp") {
		proto = "udp"
		raw = strings.TrimSuffix(raw, "/udp")
	} else {
		raw = strings.TrimSuffix(raw, "/tcp")
	}
	parts := strings.Split(raw, ":")
	listenAddr := "127.0.0.1"
	var hostPort, targetPort int
	var err error
	if len(parts) == 3 {
		listenAddr = parts[0]
		hostPort, err = strconv.Atoi(parts[1])
		if err != nil {
			return incus.OCIPortPublish{}, false
		}
		targetPort, err = strconv.Atoi(parts[2])
		if err != nil {
			return incus.OCIPortPublish{}, false
		}
	} else if len(parts) == 2 {
		hostPort, err = strconv.Atoi(parts[0])
		if err != nil {
			return incus.OCIPortPublish{}, false
		}
		targetPort, err = strconv.Atoi(parts[1])
		if err != nil {
			return incus.OCIPortPublish{}, false
		}
	} else {
		return incus.OCIPortPublish{}, false
	}
	return incus.OCIPortPublish{
		Name:          fmt.Sprintf("port-%d", idx),
		Protocol:      proto,
		ListenAddress: listenAddr,
		ListenPort:    hostPort,
		TargetPort:    targetPort,
	}, true
}
