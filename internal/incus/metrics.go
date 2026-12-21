package incus

import (
	"bufio"
	"strconv"
	"strings"
)

// InstanceCounterSnapshot holds raw Prometheus counter and gauge values parsed from /1.0/metrics.
// Pointer fields remain nil when not emitted by the host so missing metrics are never faked as 0 (AL03).
type InstanceCounterSnapshot struct {
	Project         string
	Name            string
	Type            string
	CPUSecondsTotal *float64
	MemTotalBytes   *int64
	MemAvailBytes   *int64
	MemRSSBytes     *int64
	DiskReadsTotal  *float64
	DiskWritesTotal *float64
	DiskReadBytes   *float64
	DiskWriteBytes  *float64
	NetRxBytes      *float64
	NetTxBytes      *float64
}

// ParsePrometheusMetrics parses Incus /1.0/metrics text exposition into per-instance counter snapshots.
func ParsePrometheusMetrics(raw string) map[string]*InstanceCounterSnapshot {
	result := make(map[string]*InstanceCounterSnapshot)
	scanner := bufio.NewScanner(strings.NewReader(raw))

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		metricName, labels, value, ok := parsePromLine(line)
		if !ok {
			continue
		}
		switch metricName {
		case "incus_cpu_seconds_total",
			"incus_memory_MemTotal_bytes",
			"incus_memory_MemAvailable_bytes",
			"incus_memory_RSS_bytes",
			"incus_disk_reads_completed_total",
			"incus_disk_writes_completed_total",
			"incus_disk_read_bytes_total",
			"incus_disk_written_bytes_total",
			"incus_network_receive_bytes_total",
			"incus_network_transmit_bytes_total":
		default:
			// Ignore non-instance host/OS metrics (e.g. node_systemd_unit_state{name="..."})
			// so they never pollute metric_samples_instance.
			continue
		}

		name := labels["name"]
		if name == "" {
			continue
		}
		project := labels["project"]
		if project == "" {
			project = "default"
		}
		key := project + "/" + name
		snap, exists := result[key]
		if !exists {
			snap = &InstanceCounterSnapshot{
				Project: project,
				Name:    name,
				Type:    labels["type"],
			}
			result[key] = snap
		}

		switch metricName {
		case "incus_cpu_seconds_total":
			addFloat(&snap.CPUSecondsTotal, value)
		case "incus_memory_MemTotal_bytes":
			v := int64(value)
			snap.MemTotalBytes = &v
		case "incus_memory_MemAvailable_bytes":
			v := int64(value)
			snap.MemAvailBytes = &v
		case "incus_memory_RSS_bytes":
			v := int64(value)
			snap.MemRSSBytes = &v
		case "incus_disk_reads_completed_total":
			addFloat(&snap.DiskReadsTotal, value)
		case "incus_disk_writes_completed_total":
			addFloat(&snap.DiskWritesTotal, value)
		case "incus_disk_read_bytes_total":
			addFloat(&snap.DiskReadBytes, value)
		case "incus_disk_written_bytes_total":
			addFloat(&snap.DiskWriteBytes, value)
		case "incus_network_receive_bytes_total":
			if labels["device"] != "lo" {
				addFloat(&snap.NetRxBytes, value)
			}
		case "incus_network_transmit_bytes_total":
			if labels["device"] != "lo" {
				addFloat(&snap.NetTxBytes, value)
			}
		}
	}

	return result
}

func addFloat(dst **float64, v float64) {
	if *dst == nil {
		n := v
		*dst = &n
		return
	}
	**dst += v
}

// ParseIncusOSMetrics extracts native Incus 7.8 IncusOS metrics (incusos_*) from /1.0/metrics.
func ParseIncusOSMetrics(raw string) map[string]float64 {
	out := make(map[string]float64)
	scanner := bufio.NewScanner(strings.NewReader(raw))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, labels, val, ok := parsePromLine(line)
		if !ok || !strings.HasPrefix(name, "incusos_") {
			continue
		}
		key := name
		if len(labels) > 0 {
			if unit, ok := labels["unit"]; ok && unit != "" {
				key += "{unit=" + unit + "}"
			} else if target, ok := labels["name"]; ok && target != "" {
				key += "{name=" + target + "}"
			}
		}
		out[key] = val
	}
	return out
}

func parsePromLine(line string) (string, map[string]string, float64, bool) {
	labels := make(map[string]string)
	braceStart := strings.IndexByte(line, '{')
	if braceStart == -1 {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return "", nil, 0, false
		}
		val, err := strconv.ParseFloat(fields[1], 64)
		if err != nil {
			return "", nil, 0, false
		}
		return fields[0], labels, val, true
	}

	metricName := strings.TrimSpace(line[:braceStart])
	braceEnd := strings.IndexByte(line[braceStart+1:], '}')
	if braceEnd == -1 {
		return "", nil, 0, false
	}
	labelBody := line[braceStart+1 : braceStart+1+braceEnd]
	rest := strings.TrimSpace(line[braceStart+1+braceEnd+1:])
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return "", nil, 0, false
	}
	val, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return "", nil, 0, false
	}

	// Parse key="value" pairs separated by commas.
	for len(labelBody) > 0 {
		labelBody = strings.TrimLeft(labelBody, " ,")
		if labelBody == "" {
			break
		}
		eq := strings.IndexByte(labelBody, '=')
		if eq == -1 {
			break
		}
		k := strings.TrimSpace(labelBody[:eq])
		labelBody = labelBody[eq+1:]
		if len(labelBody) == 0 || labelBody[0] != '"' {
			break
		}
		labelBody = labelBody[1:]
		var sb strings.Builder
		i := 0
		for i < len(labelBody) {
			if labelBody[i] == '\\' && i+1 < len(labelBody) {
				sb.WriteByte(labelBody[i+1])
				i += 2
				continue
			}
			if labelBody[i] == '"' {
				i++
				break
			}
			sb.WriteByte(labelBody[i])
			i++
		}
		labels[k] = sb.String()
		labelBody = labelBody[i:]
	}

	return metricName, labels, val, true
}
