# Control plane and storage operations

## Startup and recovery

Set `--control-plane` or `INCUSCENTER_CONTROL_PLANE`. The flag takes precedence.

* `standalone` is the default with SQLite and PostgreSQL. Readiness reports
  `{"mode":"standalone","status":"ready"}`. One process holds an exclusive
  SQLite transaction in a sibling `.singleton` file or a PostgreSQL session
  advisory lock. Use the same canonical SQLite path for every launch.
  Never remove or replace the lock file while running. Copies of the database
  are independent installations.
* `active_standby` requires PostgreSQL. Give every node a unique
  `INCUSCENTER_NODE_ID`, its own `INCUSCENTER_PUBLIC_URL`, and the same
  `INCUSCENTER_DB_DSN` and `INCUSCENTER_MASTER_KEY`. Use a direct database
  connection or session pooling. Transaction pooling cannot retain the slot.
  Do not mix old binaries or standalone processes with an HA installation.

Set the load balancer to probe `GET /api/v1/health/ha`. A healthy leader
answers 200. Standby answers 503 and allows health, local login/logout,
auth status and control-plane diagnostics and administration. Route the
normal UI through the leader. A lost session lock stops the process.
Use a service supervisor to restart after connectivity returns.

The 15-second lease renews every five seconds. An administrator can call
`POST /api/v1/ops/control-plane-ha/step-down` on the holder. Automatic
reacquisition pauses for a lease period. An explicit `acquire` request
can claim a free or expired lease. Verify both probes after the change.
A request already accepted by an external service can outlive a term.
Check interrupted tasks before retrying. This lease does not fence VM hosts.

## Storage moves

Migration 5 adds `storage_moves` for cooldown and capacity reservations.
Before upgrading, back up the database and vault key together.

* For a stopped instance select a different pool. The UI keeps it on
  its current member. A running VM requires stateful migration, a different
  online cluster member and compatible architecture. Stop containers first.
  There is no implicit shutdown or automatic return to the source.
* The service blocks moves with unknown root size, unknown destination
  capacity or unverified additional pool-backed disks on a cross-member move.
  Check the instance's root device and the destination member's pool resources.
* The source and target each allow two moves per registered host and pool.
  Use one inventory registration for a cluster when relying on this limit.
  Reserved slots expire after 46 minutes if the process dies. Review any
  unresolved Incus operation before restarting a move.
* Storage DRS and evacuation can select another online member for a running
  stateful VM. They check architecture, explicit VM memory, available RAM,
  placement, root size, capacity and enforced storage policies. Candidates
  are ranked by remaining storage. Evacuation plans larger disks first.
  This greedy heuristic may reject a batch that would fit with a different
  assignment. Local dir, ZFS, Btrfs and LVM pools are budgeted per member.
  Other drivers share one capacity budget. Validate actual backing storage
  before using automation, especially for shared mounts.
* Dry-run returns each destination and blocker. Execution makes a new plan.
  A blocked batch returns 409 before dispatch. HTTP 202 starts a parent
  task. Each child rechecks its pinned destination and the original leader
  term. If a later child fails, earlier moves remain in place. Check the
  actual volume inventory before removing any pool, including custom disks.
* Use an explicit destination pool when member-local layouts differ.
  Automatic pool selection starts from the registered host snapshot.
  For a running VM, specify a byte quantity such as `2GiB` in
  `limits.memory`. Running containers must be stopped separately.
* Send OIDC login and callback to the leader through the same public host.
  Both nodes need the same vault key. A callback that loses leadership
  during provider exchange can return HTTP 503. Start a fresh login.

## Acceptance checks

In an isolated lab, start two processes sharing PostgreSQL. Confirm one
200 and one 503, reject direct standby migration, kill the leader and wait
for a higher epoch. Restart the first process and verify it stays standby.
Repeat with a paused process and resume it after takeover.

On a test Incus cluster, run a persistent numbered TCP stream and disk writes
inside a stateful VM. Verify that same-member preflight fails, then move to
a different pool on a different member. Record the operation ID, pool,
member, guest uptime, sequence gaps and disk checksums. HTTP 202 alone
only confirms dispatch.

## Automatic Storage DRS decisions

Storage DRS evaluates each eligible pool on the actual source and destination
members. Local pools are grouped by member and pool. Other drivers use a
common pool budget. The configured space threshold doubles as an exclusive
upper bound on projected destination usage. At 80%, a destination projected
to reach exactly 80% is rejected. An enforced SPBM free-space minimum and
pending reservations still apply. Explicit evacuation does not require
a positive balancing score.

The planner compares the absolute gap before and after each move. For
capacity pressure it uses percentage points. For I/O pressure it uses the
ten-minute average of instance read and write IOPS attributed to the root
pool. An idle VM cannot resolve I/O pressure. Transferring an entire peak
to an empty pool leaves the gap unchanged and receives no recommendation.
The score is the fraction of the original gap removed per estimated GiB
moved. Space triggers take precedence over I/O on the same pair.

The planner updates the projected disk, RAM and IOPS budgets between
choices. It rechecks member capacity and policy before automatic dispatch.
Estimates use root volume size and workload-level counters. Thin provisioning,
compression, extra disks and other users of a pool can change actual results.
Review the member names, projected percentages, estimated gain and score
in the expandable history before enabling full automation.
