"""Compare observed VM IOPS for an isolated single-move SQLite lab run.

Supply the full pre-move VM inventory of both paths in the same project.
No other workload or placement changes may occur in the measurement windows.
Times are Unix seconds. Leave a collector interval around the migration.
"""
import argparse
import json
import math
import sqlite3
from pathlib import Path


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("database", type=Path)
    parser.add_argument("run")
    parser.add_argument("--source", nargs="+", required=True)
    parser.add_argument("--target", nargs="*", required=True)
    parser.add_argument("--before-end", type=int, required=True)
    parser.add_argument("--after-start", type=int, required=True)
    parser.add_argument("--seconds", type=int, default=600)
    args = parser.parse_args()
    if args.seconds <= 0 or args.before_end >= args.after_start:
        parser.error("expected two disjoint positive windows")
    db = sqlite3.connect(args.database.resolve().as_uri() + "?mode=ro", uri=True)
    row = db.execute("SELECT details_json FROM storage_drs_run_history WHERE id=?",
                     (args.run,)).fetchone()
    if not row:
        parser.error("unknown run")
    moves = [a for a in json.loads(row[0])["actions"] if a["status"] == "executed"]
    if len(moves) != 1 or moves[0]["trigger_kind"] != "io_pressure":
        parser.error("expected one executed IOPS migration")
    action = moves[0]
    vm = action["instance_name"]
    names = args.source + args.target
    if vm not in args.source or len(names) != len(set(names)):
        parser.error("check source VM and duplicate names")

    def observe(start, source):
        samples = {}
        for name in names:
            count, avg, first, last = db.execute("""
                SELECT count(DISTINCT ts), avg(disk_read_iops + disk_write_iops), min(ts), max(ts)
                FROM metric_samples_instance WHERE host_id=? AND project=? AND instance_name=?
                AND ts>=? AND ts<? AND disk_read_iops>=0 AND disk_write_iops>=0
                """, (action["host_id"], action["project"], name, start,
                      start + args.seconds)).fetchone()
            if (count < 3 or last - first < args.seconds * 0.75 or not math.isfinite(avg)):
                parser.error(f"insufficient telemetry for {name} at {start}")
            samples[name] = dict(count=count, iops=avg)
        src = sum(samples[n]["iops"] for n in names if n in source)
        dst = sum(samples[n]["iops"] for n in names if n not in source)
        return dict(start=start, source=src, target=dst, gap=abs(src-dst), samples=samples)

    before = observe(args.before_end - args.seconds, set(args.source))
    after = observe(args.after_start, set(args.source) - {vm})
    print(json.dumps(dict(run=args.run, vm=vm, seconds=args.seconds, before=before, after=after,
                          projected_gain_iops=action["gap_reduction_iops"],
                          observed_gain_iops=before["gap"] - after["gap"]), indent=2))


if __name__ == "__main__":
    main()
