package api

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"incuscenter/internal/auth"
	"incuscenter/internal/incus"
)

// A dry-run budget is local to one batch. Dispatch rechecks live capacity
// and acquires the database slot. Never count shared pools once per member.
type storageBudget struct {
	disks map[string]int64
	ram   map[string]int64
}

func newStorageBudget() *storageBudget {
	return &storageBudget{disks: map[string]int64{}, ram: map[string]int64{}}
}

func (p *storagePlan) capacityKey() string {
	key := p.HostID + "/" + p.TargetPool
	switch p.driver {
	case "dir", "zfs", "btrfs", "lvm":
		if p.member != "" {
			return key + "/" + p.member
		}
	}
	return key
}

// selectStorage keeps stopped instances in place and only considers online
// peers from the source cluster for stateful VMs. It never powers off a guest.
func (s *Server) selectStorage(ctx context.Context, r storageRequest, b *storageBudget) (*storagePlan, error) {
	conn, _, err := s.collector.GetConnector(ctx, r.HostID)
	if err != nil {
		return nil, err
	}
	inst, err := conn.GetInstance(ctx, r.Project, r.InstanceName)
	if err != nil {
		return nil, err
	}
	if inst == nil {
		return nil, fmt.Errorf("instance unavailable")
	}
	r.expectedMember = inst.Location
	r.expectedStatus = inst.Status
	members := []string{""}
	if !strings.EqualFold(inst.Status, "Stopped") {
		if !strings.EqualFold(inst.Status, "Running") || inst.Type != "virtual-machine" || inst.Location == "" || !strings.EqualFold(inst.ExpandedConfig["migration.stateful"], "true") {
			return nil, fmt.Errorf("requires a stopped instance or stateful running VM with known location")
		}
		peers, e := conn.ListClusterMembers(ctx)
		if e != nil {
			return nil, e
		}
		members = nil
		for _, m := range peers {
			if m.ServerName != "" && !strings.EqualFold(m.ServerName, inst.Location) && strings.EqualFold(m.Status, "Online") {
				members = append(members, m.ServerName)
			}
		}
		if len(members) == 0 {
			return nil, fmt.Errorf("no other online cluster member")
		}
		sort.Strings(members)
	}
	var best *storagePlan
	var most int64
	var failures []string
	for _, member := range members {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r.TargetMember = member
		p, e := s.planStorage(ctx, r)
		if e != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", member, e))
			continue
		}
		diskKey := p.capacityKey()
		ramKey := p.HostID + "/" + p.member
		left := p.available - b.disks[diskKey] - p.size
		if left < 0 || p.live && p.memoryFree-b.ram[ramKey] < p.memoryNeed {
			failures = append(failures, member+": insufficient cumulative disk or RAM")
			continue
		}
		if best == nil || left > most {
			best, most = p, left
		}
	}
	if best == nil {
		return nil, fmt.Errorf("no eligible destination: %s", strings.Join(failures, "; "))
	}
	b.disks[best.capacityKey()] += best.size
	b.ram[best.HostID+"/"+best.member] += best.memoryNeed
	return best, nil
}

func (p *storagePlan) checkCompute(ctx context.Context, inst *incus.Instance) error {
	c, ok := p.conn.(interface {
		ResourcesOn(context.Context, string) (*incus.HostResources, error)
	})
	if !ok {
		return fmt.Errorf("member resources unavailable")
	}
	res, err := c.ResourcesOn(ctx, p.member)
	if err != nil {
		return err
	}
	if res == nil || res.Memory.Used < 0 || res.Memory.Total <= res.Memory.Used || !strings.EqualFold(res.CPU.Architecture, inst.Architecture) {
		return fmt.Errorf("destination resources unavailable or incompatible")
	}
	p.memoryFree = res.Memory.Total - res.Memory.Used
	p.memoryNeed = incus.MemoryLimitBytes(inst)
	if p.memoryNeed <= 0 || p.memoryNeed > p.memoryFree {
		return fmt.Errorf("VM memory unknown or insufficient destination RAM")
	}
	return nil
}

// Revalidate the pinned destination after planning, preserving the original term.
func (s *Server) dispatchStorage(ctx context.Context, r storageRequest, epoch int64, actor *auth.User) error {
	if !s.ownsControlTerm(ctx, epoch) {
		return fmt.Errorf("leadership changed since planning")
	}
	p, err := s.planStorage(ctx, r)
	if err != nil {
		return err
	}
	p.epoch = epoch
	task, op, err := s.startMove(ctx, p, actor)
	if err != nil {
		return err
	}
	return s.verifyMove(p, task, op)
}
