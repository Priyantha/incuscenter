package compose

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Options controls .env variable substitution and Compose profile filtering (CP02, CP06).
type Options struct {
	DotEnv         string   `json:"dotenv"`
	ActiveProfiles []string `json:"active_profiles"`
}

// InjectedFile represents a resolved top-level Compose config or secret file to inject into a service container (CP06).
type InjectedFile struct {
	Name    string `json:"name"`
	Target  string `json:"target"`
	Content string `json:"content,omitempty"`
	Source  string `json:"source,omitempty"`
	Secret  bool   `json:"secret"`
}

// ParseDotEnv parses a standard .env text block (KEY=VALUE, comments, quoted values) (CP02).
func ParseDotEnv(raw string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		if k != "" {
			out[k] = v
		}
	}
	return out
}

var fullVarExpr = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?:(:-|-)([^}]*))?\}`)

// SubstituteEnv expands ${VAR}, ${VAR:-default}, and ${VAR-default} using the supplied env map (CP02).
// Returns the substituted YAML and a sorted list of variable names that had no value and no default.
func SubstituteEnv(rawYAML string, env map[string]string) (string, []string) {
	unresolvedSet := map[string]bool{}
	resolved := fullVarExpr.ReplaceAllStringFunc(rawYAML, func(match string) string {
		parts := fullVarExpr.FindStringSubmatch(match)
		if len(parts) < 2 {
			return match
		}
		name := parts[1]
		op := ""
		defVal := ""
		if len(parts) >= 4 {
			op = parts[2]
			defVal = parts[3]
		}
		if val, exists := env[name]; exists {
			if op == ":-" && val == "" {
				return defVal
			}
			return val
		}
		if op == ":-" || op == "-" {
			return defVal
		}
		unresolvedSet[name] = true
		return match
	})
	unresolved := make([]string, 0, len(unresolvedSet))
	for k := range unresolvedSet {
		unresolved = append(unresolved, k)
	}
	sort.Strings(unresolved)
	return resolved, unresolved
}

// AnalyzeWithOptions parses Compose YAML with explicit .env substitution, profile filtering,
// and top-level configs/secrets resolution (CP02, CP06).
func AnalyzeWithOptions(rawYAML string, opts Options) (*AnalysisResult, error) {
	envMap := ParseDotEnv(opts.DotEnv)
	resolvedYAML, _ := SubstituteEnv(rawYAML, envMap)

	// Pre-parse YAML to filter by Compose profiles and resolve top-level configs/secrets.
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(resolvedYAML), &doc); err != nil {
		return nil, fmt.Errorf("invalid YAML syntax: %w", err)
	}

	activeSet := map[string]bool{}
	for _, p := range opts.ActiveProfiles {
		if t := strings.TrimSpace(p); t != "" {
			activeSet[t] = true
		}
	}

	// Filter services by profiles if any service declares `profiles:` (CP02).
	var skippedByProfile []string
	var availableProfilesSet = map[string]bool{}
	if svcs, ok := doc["services"].(map[string]any); ok {
		for svcName, rawSvc := range svcs {
			svcMap, ok := rawSvc.(map[string]any)
			if !ok {
				continue
			}
			rawProfs, hasProfs := svcMap["profiles"]
			if !hasProfs {
				continue
			}
			var profs []string
			if list, ok := rawProfs.([]any); ok {
				for _, item := range list {
					s := strings.TrimSpace(fmt.Sprintf("%v", item))
					if s != "" {
						profs = append(profs, s)
						availableProfilesSet[s] = true
					}
				}
			}
			if len(profs) == 0 {
				continue
			}
			matched := false
			for _, p := range profs {
				if activeSet[p] {
					matched = true
					break
				}
			}
			if !matched {
				skippedByProfile = append(skippedByProfile, fmt.Sprintf("%s (profiles: %s)", svcName, strings.Join(profs, ",")))
				delete(svcs, svcName)
			}
		}
		if len(skippedByProfile) > 0 && len(svcs) > 0 {
			if outBytes, err := yaml.Marshal(doc); err == nil {
				resolvedYAML = string(outBytes)
			}
		}
	}

	res, err := Analyze(resolvedYAML)
	if err != nil {
		return nil, err
	}

	// Report skipped profile services clearly
	if len(skippedByProfile) > 0 {
		sort.Strings(skippedByProfile)
		res.Findings = append(res.Findings, Finding{
			Service:  "*",
			Path:     "profiles",
			Value:    strings.Join(skippedByProfile, "; "),
			Decision: DecisionTranslate,
			Reason:   "Excluded by Compose profile filter (CP02); activate profile to include.",
		})
		res.Summary.Translate++
	}

	// Resolve top-level configs & secrets (CP06)
	topConfigs, _ := doc["configs"].(map[string]any)
	topSecrets, _ := doc["secrets"].(map[string]any)
	for kind, topMap := range map[string]map[string]any{"configs": topConfigs, "secrets": topSecrets} {
		for name, rawDef := range topMap {
			def, ok := rawDef.(map[string]any)
			if !ok {
				continue
			}
			if content, ok := def["content"].(string); ok && content != "" {
				res.Findings = append(res.Findings, Finding{
					Service:  "*",
					Path:     kind + "." + name,
					Value:    fmt.Sprintf("inline (%d bytes)", len(content)),
					Decision: DecisionTranslate,
					Reason:   fmt.Sprintf("Inline Compose %s resolved for container file injection (CP06).", kind),
				})
				res.Summary.Translate++
			} else if envKey, ok := def["environment"].(string); ok && envKey != "" {
				val := envMap[envKey]
				dec := DecisionTranslate
				reason := fmt.Sprintf("Resolved %s.%s from .env variable %s (CP06).", kind, name, envKey)
				if val == "" {
					dec = DecisionConfirm
					reason = fmt.Sprintf("Compose %s.%s references env var %s which is empty in .env (CP06).", kind, name, envKey)
					res.Summary.Confirm++
				} else {
					res.Summary.Translate++
				}
				res.Findings = append(res.Findings, Finding{
					Service:  "*",
					Path:     kind + "." + name,
					Value:    "env:" + envKey,
					Decision: dec,
					Reason:   reason,
				})
			}
		}
	}

	return res, nil
}
