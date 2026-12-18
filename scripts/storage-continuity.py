#!/usr/bin/env python3
"""Lab-only storage migration probe. Bind the observer to an isolated lab IP."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import socket
import time


def emit(**values):
    print(json.dumps(dict(unix_time=time.time(), **values)), flush=True)


def record(seq):
    return f"{seq:012d}\n".encode()


def observe(args):
    with socket.socket() as listener:
        listener.bind((args.address, args.port))
        listener.listen(1)
        emit(event="listening", address=listener.getsockname())
        conn, peer = listener.accept()
    # Never accept a replacement connection after migration.
    with conn:
        conn.settimeout(args.timeout)
        with conn.makefile("rb") as stream:
            digest = hashlib.sha256()
            maximum = 0.0
            previous = time.monotonic()
            for seq in range(1, args.count + 1):
                line = stream.readline(32)
                now = time.monotonic()
                if line != record(seq):
                    raise RuntimeError(f"lost connection or sequence error at {seq}")
                digest.update(line)
                gap = now - previous
                previous = now
                maximum = max(maximum, gap)
                conn.sendall(line)
                if seq == 1 or seq % 10 == 0:
                    emit(seq=seq, gap_ms=round(gap * 1000, 2))
            if stream.readline(80) != digest.hexdigest().encode() + b"\n":
                raise RuntimeError("guest file readback digest missing or incorrect")
            conn.sendall(b"ok\n")
            emit(event="complete", peer=peer, records=args.count,
                 maximum_gap_ms=round(maximum * 1000, 2), sha256=digest.hexdigest())


def write_guest(args):
    boot = Path("/proc/sys/kernel/random/boot_id")
    boot_id = boot.read_text().strip()
    emit(event="starting", boot_id=boot_id, path=str(args.file))
    with socket.create_connection((args.address, args.port), args.timeout) as conn:
        with conn.makefile("rb") as stream:
            with args.file.open("xb") as output:
                for seq in range(1, args.count + 1):
                    line = record(seq)
                    output.write(line)
                    output.flush()
                    os.fsync(output.fileno())
                    conn.sendall(line)
                    if stream.readline(32) != line:
                        raise RuntimeError(f"missing acknowledgement at {seq}")
                    time.sleep(args.interval)
            if boot.read_text().strip() != boot_id:
                raise RuntimeError("guest boot ID changed")
            digest = hashlib.sha256(args.file.read_bytes()).hexdigest()
            conn.sendall(digest.encode() + b"\n")
            if stream.readline(8) != b"ok\n":
                raise RuntimeError("observer did not confirm checksum")
            emit(event="complete", records=args.count, boot_id=boot_id, sha256=digest)


if __name__ == "__main__":

    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("role", choices=["observe", "guest"])
    parser.add_argument("address", help="observer's isolated lab IP")
    parser.add_argument("--port", type=int, default=48216)
    parser.add_argument("--count", type=int, default=6000)
    parser.add_argument("--interval", type=float, default=0.1)
    parser.add_argument("--timeout", type=float, default=60)
    parser.add_argument("--file", type=Path, default=Path("migration-records.txt"))
    options = parser.parse_args()
    if options.count < 1 or options.interval < 0 or options.timeout <= 0:
        parser.error("invalid count, interval or timeout")
    if options.role == "observe":
        observe(options)
    else:
        write_guest(options)
