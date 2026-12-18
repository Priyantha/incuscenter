package api

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"incuscenter/internal/collector"
	"incuscenter/internal/incus"
)

// Pool names are cluster-wide, but local capacity and IOPS belong to a member.
type balancePath struct{ pool, member string }

func balanceKey(pool, driver, member string) balancePath {
	switch driver {
	case "dir", "lvm", "zfs", "btrfs":
		return balancePath{pool, member}
	}
	return balancePath{pool, ""}
}

type balanceLoad struct {
	used, total int64
	iops        float64
	// iopsKnown is false when any running resident has no real disk rate,
	// or its member's latest metrics scrape failed. Missing is not zero.
	iopsKnown bool
}

func (l balanceLoad) pct() float64 { return 100 * float64(l.used) / float64(l.total) }
func measuredLoad(p incus.StoragePool) (balanceLoad, bool) {
	if p.SpaceTotal == nil || p.SpaceUsed == nil || *p.SpaceTotal <= 0 || *p.SpaceUsed < 0 || *p.SpaceUsed > *p.SpaceTotal {
		return balanceLoad{}, false
	}
	return balanceLoad{used: *p.SpaceUsed, total: *p.SpaceTotal}, true
}

type balanceAction struct {
	HostID          string   `json:"host_id"`
	Project         string   `json:"project"`
	InstanceName    string   `json:"instance_name"`
	SourceMember    string   `json:"source_member"`
	TargetMember    string   `json:"target_cluster_member"`
	SourcePool      string   `json:"source_pool"`
	TargetPool      string   `json:"target_pool"`
	RequiredBytes   int64    `json:"required_bytes"`
	Status          string   `json:"status"`
	Reason          string   `json:"reason"`
	TriggerKind     string   `json:"trigger_kind"`
	DeltaPct        float64  `json:"delta_pct"`
	SourcePct       float64  `json:"source_pct"`
	TargetPct       float64  `json:"target_pct"`
	SourceAfter     float64  `json:"projected_source_pct"`
	TargetAfter     float64  `json:"projected_target_pct"`
	WorkloadIOPS    float64  `json:"workload_iops"`
	SourceIOPS      float64  `json:"source_iops"`
	TargetIOPS      float64  `json:"target_iops"`
	SpaceGain       float64  `json:"gap_reduction_pct_points"`
	MinimumIOGain   float64  `json:"minimum_gain_iops,omitempty"`
	IOGain          float64  `json:"gap_reduction_iops"`
	Score           float64  `json:"score"`
	SourceResidents []string `json:"source_residents,omitempty"`
	TargetResidents []string `json:"target_residents,omitempty"`
}

// Score is the fraction of the original gap removed per GiB of transfer.
// The root size bounds destination cost. Never credit more than source usage.
func (a *balanceAction) evaluate(cfg storageDRSConfig, src, dst balanceLoad) bool {
	a.Score = 0
	a.SourcePct, a.TargetPct = src.pct(), dst.pct()
	a.SourceIOPS, a.TargetIOPS = src.iops, dst.iops
	a.DeltaPct = a.SourcePct - a.TargetPct
	a.TriggerKind = ""
	switch {
	case a.SourcePct >= float64(cfg.SpaceThresholdPct):
		a.TriggerKind = "space_threshold"
	case a.DeltaPct >= float64(cfg.ImbalanceThresholdPct):
		a.TriggerKind = "space_imbalance"
	case !src.iopsKnown || !dst.iopsKnown:
		if src.iops >= float64(cfg.IOLatencyThresholdIOPS) && src.iops > dst.iops {
			a.TriggerKind = "io_pressure"
			a.Status = "skipped"
			a.Reason = "IOPS telemetry incomplete"
			return false
		}
		return false
	case src.iops >= float64(cfg.IOLatencyThresholdIOPS) && src.iops > dst.iops:
		a.TriggerKind = "io_pressure"
	default:
		return false
	}
	a.Status = "skipped"
	if a.RequiredBytes <= 0 || a.RequiredBytes > dst.total-dst.used {
		a.Reason = "unknown size or insufficient space"
		return false
	}
	a.SourceAfter = 100 * float64(max(int64(0), src.used-a.RequiredBytes)) / float64(src.total)
	a.TargetAfter = 100 * float64(dst.used+a.RequiredBytes) / float64(dst.total)
	a.SpaceGain = a.DeltaPct - math.Abs(a.SourceAfter-a.TargetAfter)
	ioDelta := src.iops - dst.iops
	a.IOGain = math.Abs(ioDelta) - math.Abs(ioDelta-2*a.WorkloadIOPS)
	if a.TargetAfter >= float64(cfg.SpaceThresholdPct) {
		a.Reason = "projected target reaches space threshold"
		return false
	}
	gib := float64(a.RequiredBytes) / (1 << 30)
	if a.TriggerKind == "io_pressure" {
		if a.WorkloadIOPS <= 0 || a.IOGain <= 0 || a.WorkloadIOPS > src.iops {
			a.Reason = "no positive IOPS improvement"
			return false
		}
		a.MinimumIOGain = math.Max(cfg.MinIOPSGainAbsolute, ioDelta*cfg.MinIOPSGainPct/100)
		if a.IOGain < a.MinimumIOGain {
			a.Reason = fmt.Sprintf("projected IOPS gain %.2f below minimum %.2f", a.IOGain, a.MinimumIOGain)
			return false
		}
		a.Score = a.IOGain / ioDelta / gib
	} else {
		if a.SpaceGain <= 0 || a.TargetAfter >= a.SourcePct {
			a.Reason = "no positive space improvement"
			return false
		}
		a.Score = a.SpaceGain / a.DeltaPct / gib
	}
	a.Status = "recommended"
	a.Reason = fmt.Sprintf("%s: %.2f -> %.2f%% source, %.2f -> %.2f%% target; %.0f workload IOPS, %.2f GiB", a.TriggerKind, a.SourcePct, a.SourceAfter, a.TargetPct, a.TargetAfter, a.WorkloadIOPS, gib)
	return true
}

type balanceChoice struct {
	action   balanceAction
	plan     *storagePlan
	src, dst balancePath
}

func memberPools(ctx context.Context, c incus.Connector, member string) ([]incus.StoragePool, error) {
	if member == "" {
		return c.ListStoragePools(ctx)
	}
	reader, ok := c.(interface {
		StoragePoolsOn(context.Context, string) ([]incus.StoragePool, error)
	})
	if !ok {
		return nil, fmt.Errorf("member capacity lookup unsupported")
	}
	return reader.StoragePoolsOn(ctx, member)
}

// Read endpoint-specific source telemetry even when the inventory connector
// is registered against a different member.
func sourceLoad(ctx context.Context, c incus.Connector, member, pool string) (balanceLoad, error) {
	pools, e := memberPools(ctx, c, member)
	if e != nil {
		return balanceLoad{}, e
	}
	for _, p := range pools {
		if p.Name == pool {
			if l, ok := measuredLoad(p); ok {
				return l, nil
			}
		}
	}
	return balanceLoad{}, fmt.Errorf("source capacity unavailable on %s", member)
}

func (s *Server) balanceHost(ctx context.Context, sn collector.HostSnapshot, cfg storageDRSConfig, metrics map[string]float64, limit int, epoch int64) ([]balanceAction, error) {
	conn, _, err := s.collector.GetConnector(ctx, sn.Host.ID)
	if err != nil {
		return nil, err
	}
	drivers := map[string]string{}
	for _, pool := range sn.StoragePools {
		drivers[pool.Name] = pool.Driver
	}
	loads := map[balancePath]float64{}
	residents := map[balancePath][]string{}
	incomplete := map[balancePath]bool{}
	failedMember := map[string]bool{}
	for _, name := range sn.MetricsFailedMembers {
		failedMember[name] = true
	}
	var peers []string
	members, memberErr := conn.ListClusterMembers(ctx)
	for _, m := range members {
		if strings.EqualFold(m.Status, "online") && m.ServerName != "" {
			peers = append(peers, m.ServerName)
		}
	}
	sort.Strings(peers)
	for _, inst := range sn.Instances {
		src := inst.ExpandedDevices["root"]["pool"]
		project := inst.Project
		if project == "" {
			project = "default"
		}
		key := sn.Host.ID + "/" + project + "/" + inst.Name
		path := balanceKey(src, drivers[src], inst.Location)
		measured, ok := metrics[key]
		if !strings.EqualFold(inst.Status, "Stopped") && (!ok || failedMember[inst.Location]) {
			incomplete[path] = true
		}
		if !strings.EqualFold(inst.Status, "Stopped") && src != "" {
			residents[path] = append(residents[path], project+"/"+inst.Name)
		}
		if ok && !failedMember[inst.Location] {
			loads[path] += measured
		}
	}
	var actions []balanceAction
	var options []balanceChoice
	sources := map[balancePath]balanceLoad{}
	for _, inst := range sn.Instances {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		src := inst.ExpandedDevices["root"]["pool"]
		if src == "" {
			continue
		}
		project := inst.Project
		if project == "" {
			project = "default"
		}
		key := sn.Host.ID + "/" + project + "/" + inst.Name
		base := balanceAction{HostID: sn.Host.ID, Project: project, InstanceName: inst.Name, SourcePool: src, SourceMember: inst.Location, WorkloadIOPS: metrics[key], Status: "skipped"}
		sk := balanceKey(src, drivers[src], inst.Location)
		source, ok := sources[sk]
		if !ok {
			source, err = sourceLoad(ctx, conn, inst.Location, src)
			if err != nil {
				base.Reason = err.Error()
				actions = append(actions, base)
				continue
			}
			source.iops = loads[sk]
			source.iopsKnown = !incomplete[sk]
			sources[sk] = source
		}
		if source.pct() < float64(min(cfg.SpaceThresholdPct, cfg.ImbalanceThresholdPct)) && (source.iops < float64(cfg.IOLatencyThresholdIOPS) || base.WorkloadIOPS <= 0) {
			continue
		}
		var last int64
		err = s.db.QueryRowContext(ctx, "SELECT completed_at FROM storage_moves WHERE workload=?", key).Scan(&last)
		if err != nil && err != sql.ErrNoRows {
			return nil, err
		}
		if last > 0 && time.Since(time.Unix(last, 0)) < time.Duration(cfg.CooldownMinutes)*time.Minute {
			base.Reason = "storage DRS cooldown"
			actions = append(actions, base)
			continue
		}
		targets := []string{inst.Location}
		if !strings.EqualFold(inst.Status, "Stopped") {
			targets = peers
		}
		before := len(options)
		var rejection *balanceAction
		if len(targets) == 0 {
			base.Reason = "no online destination member"
			if memberErr != nil {
				base.Reason = memberErr.Error()
			}
			rejection = &base
		}
		for _, pool := range sn.StoragePools {
			if pool.Name == src {
				continue
			}
			for _, member := range targets {
				if member == inst.Location && !strings.EqualFold(inst.Status, "Stopped") {
					continue
				}
				a := base
				a.TargetPool = pool.Name
				a.TargetMember = member
				r := storageRequest{HostID: sn.Host.ID, Project: project, InstanceName: inst.Name, TargetPool: pool.Name, TargetMember: member, expectedSource: src, expectedMember: inst.Location, expectedStatus: inst.Status}
				plan, e := s.planStorage(ctx, r)
				if e != nil {
					a.Reason = e.Error()
					if rejection == nil {
						rejection = &a
					}
					continue
				}
				dk := balanceKey(pool.Name, plan.driver, plan.member)
				if failedMember[plan.member] {
					incomplete[dk] = true
				}
				a.RequiredBytes = plan.size
				a.SourceResidents = append([]string(nil), residents[sk]...)
				a.TargetResidents = append([]string(nil), residents[dk]...)
				dst := plan.balanceDestination(loads[dk])
				dst.iopsKnown = !incomplete[dk]
				if !a.evaluate(cfg, source, dst) {
					if a.TriggerKind != "" {
						rejection = &a
					}
					continue
				}
				options = append(options, balanceChoice{a, plan, sk, dk})
			}
		}
		if before == len(options) && rejection != nil {
			actions = append(actions, *rejection)
		}
	}
	// Recompute marginal gains after each accepted proposal. A pool is never
	// both source and destination during the same cycle.
	incoming, outgoing := map[balancePath]int64{}, map[balancePath]int64{}
	shifts := map[balancePath]float64{}
	memory := map[string]int64{}
	seen := map[string]bool{}
	for limit > 0 {
		best := -1
		for i := range options {
			o := &options[i]
			p := o.plan
			if seen[p.key()] || incoming[o.src] > 0 || outgoing[o.dst] > 0 || p.live && p.memoryNeed > p.memoryFree-memory[p.member] {
				continue
			}
			src := sources[o.src]
			src.used = max(int64(0), src.used-outgoing[o.src])
			src.iops += shifts[o.src]
			dst := p.balanceDestination(loads[o.dst] + shifts[o.dst])
			dst.iopsKnown = !incomplete[o.dst]
			if incoming[o.dst] > p.available-p.size {
				continue
			}
			dst.used += incoming[o.dst]
			if !o.action.evaluate(cfg, src, dst) {
				continue
			}
			if best < 0 || o.action.Score > options[best].action.Score || o.action.Score == options[best].action.Score && p.key() < options[best].plan.key() {
				best = i
			}
		}
		if best < 0 {
			break
		}
		o := options[best]
		p := o.plan
		a := o.action
		seen[p.key()] = true
		if cfg.AutomationLevel == "fully_automated" {
			if e := s.executeBalanced(ctx, cfg, epoch, p, &a); e != nil {
				a.Status = "skipped"
				a.Reason = e.Error()
				actions = append(actions, a)
				continue
			}
			a.Status = "executed"
		}
		incoming[o.dst] += p.size
		outgoing[o.src] += p.size
		memory[p.member] += p.memoryNeed
		shifts[o.src] -= a.WorkloadIOPS
		shifts[o.dst] += a.WorkloadIOPS
		actions = append(actions, a)
		limit--
	}
	return actions, nil
}

func (p *storagePlan) balanceDestination(iops float64) balanceLoad {
	return balanceLoad{total: p.total, used: p.total - p.available - p.minimumFree, iops: iops}
}

func (s *Server) executeBalanced(ctx context.Context, cfg storageDRSConfig, epoch int64, p *storagePlan, a *balanceAction) error {
	fresh, err := s.planStorage(ctx, p.storageRequest)
	if err != nil {
		return err
	}
	if fresh.size != p.size || fresh.driver != p.driver {
		return fmt.Errorf("storage size or driver changed")
	}
	src, err := sourceLoad(ctx, fresh.conn, a.SourceMember, p.source)
	if err != nil {
		return err
	}
	src.iops = a.SourceIOPS
	src.iopsKnown = true
	// Conservative bounds account for previous moves even if telemetry lags.
	src.used = min(src.used, int64(math.Round(a.SourcePct/100*float64(src.total))))
	dst := fresh.balanceDestination(a.TargetIOPS)
	dst.iopsKnown = true
	dst.used = max(dst.used, int64(math.Round(a.TargetPct/100*float64(dst.total))))
	original := a.TriggerKind
	if !a.evaluate(cfg, src, dst) || a.TriggerKind != original {
		a.Score = 0
		return fmt.Errorf("balance trigger or improvement changed during preflight")
	}
	fresh.epoch = epoch
	fresh.drsThreshold = cfg.SpaceThresholdPct
	fresh.drsReserved = fresh.free - fresh.available - fresh.minimumFree
	task, op, err := s.startMove(ctx, fresh, nil)
	if err != nil {
		return err
	}
	return s.verifyMove(fresh, task, op)
}

// balanceRealization is the measured result of one executed IOPS move.
// Absolute gain is the change in |source-target|. It can be negative when the
// workload does more I/O after the move. Relative gain is the change in that
// gap as a fraction of the two paths combined. Total change is reported separately.
type balanceRealization struct {
	HostID            string  `json:"host_id"`
	Project           string  `json:"project"`
	InstanceName      string  `json:"instance_name"`
	Status            string  `json:"status"`
	Reason            string  `json:"reason,omitempty"`
	ExpectedIOGain    float64 `json:"expected_iops_gain"`
	AbsoluteGapBefore float64 `json:"absolute_gap_before"`
	AbsoluteGapAfter  float64 `json:"absolute_gap_after"`
	AbsoluteGain      float64 `json:"absolute_gain_iops"`
	RelativeGapBefore float64 `json:"relative_gap_before"`
	RelativeGapAfter  float64 `json:"relative_gap_after"`
	RelativeGain      float64 `json:"relative_gain"`
	TotalBefore       float64 `json:"total_iops_before"`
	TotalAfter        float64 `json:"total_iops_after"`
	TotalChange       float64 `json:"total_iops_change"`
}

func measureBalance(beforeSrc, beforeDst, afterSrc, afterDst float64) balanceRealization {
	gap := func(a, b float64) float64 { return math.Abs(a - b) }
	share := func(a, b float64) float64 {
		if a+b <= 0 {
			return 0
		}
		return math.Abs(a-b) / (a + b)
	}
	out := balanceRealization{Status: "measured"}
	out.AbsoluteGapBefore = gap(beforeSrc, beforeDst)
	out.AbsoluteGapAfter = gap(afterSrc, afterDst)
	out.AbsoluteGain = out.AbsoluteGapBefore - out.AbsoluteGapAfter
	out.RelativeGapBefore = share(beforeSrc, beforeDst)
	out.RelativeGapAfter = share(afterSrc, afterDst)
	out.RelativeGain = out.RelativeGapBefore - out.RelativeGapAfter
	out.TotalBefore = beforeSrc + beforeDst
	out.TotalAfter = afterSrc + afterDst
	out.TotalChange = out.TotalAfter - out.TotalBefore
	return out
}

func realizeMoves(previous []balanceAction, metrics map[string]float64) []balanceRealization {
	var out []balanceRealization
	for _, a := range previous {
		if a.Status != "executed" || a.TriggerKind != "io_pressure" || len(a.SourceResidents) == 0 {
			continue
		}
		moved := a.Project + "/" + a.InstanceName
		var srcNames []string
		for _, name := range a.SourceResidents {
			if name != moved {
				srcNames = append(srcNames, name)
			}
		}
		dstNames := append([]string(nil), a.TargetResidents...)
		seen := false
		for _, name := range dstNames {
			if name == moved {
				seen = true
				break
			}
		}
		if !seen {
			dstNames = append(dstNames, moved)
		}
		obs := balanceRealization{HostID: a.HostID, Project: a.Project, InstanceName: a.InstanceName, ExpectedIOGain: a.IOGain, Status: "incomplete", Reason: "IOPS telemetry incomplete after move"}
		afterSrc, okS := sumNamedIOPS(metrics, a.HostID, srcNames)
		afterDst, okD := sumNamedIOPS(metrics, a.HostID, dstNames)
		if !okS || !okD {
			out = append(out, obs)
			continue
		}
		measured := measureBalance(a.SourceIOPS, a.TargetIOPS, afterSrc, afterDst)
		measured.HostID = a.HostID
		measured.Project = a.Project
		measured.InstanceName = a.InstanceName
		measured.ExpectedIOGain = a.IOGain
		out = append(out, measured)
	}
	return out
}

func sumNamedIOPS(metrics map[string]float64, host string, names []string) (float64, bool) {
	var sum float64
	for _, name := range names {
		v, ok := metrics[host+"/"+name]
		if !ok {
			return 0, false
		}
		sum += v
	}
	return sum, true
}
