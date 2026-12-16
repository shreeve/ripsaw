#!/usr/bin/env python3
"""Read-only watch fixture for checking live CPU meter motion without a pool."""
import json
import signal
import sys
import time
from pathlib import Path

if sys.argv[1:3] != ["watch", "--jsonl"]:
    sys.exit(2)
signal.signal(signal.SIGPIPE, signal.SIG_DFL)
fixture = Path(__file__).resolve().parents[2] / "cmd/ripsaw/testdata/watch-v1.jsonl"
with fixture.open() as stream:
    hello, row = json.loads(next(stream)), json.loads(next(stream))
print(json.dumps(hello), flush=True)
start = time.monotonic()
levels = [60, 60, 60, 60, 90, 60, 90, 40, 90, 60, 70, 40, 60, 90, 60, 60]
# Cross 10 CPUs independently in each legend field while preserving the meter levels.
row.update(budget=20, max_live=20, counts=dict(jobs=1, running=16, waiting=0))
for i in range(240):
    busy = levels[i % len(levels)] / 5
    pool = busy - 2.5
    row.update(seq=2+i, ts_ms=hello["ts_ms"]+250*i,
               balance=20-pool, host=dict(cpus=20, busy=busy, idle=20-busy),
               groups=[dict(label="meter", jobs=1, running=16, waiting=0, cpus=pool)])
    print(json.dumps(row), flush=True)
    time.sleep(max(0, start+(i+1)*0.25-time.monotonic()))
