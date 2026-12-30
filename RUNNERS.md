# Running work with Ripsaw

**Give Ripsaw a foreground command and its working directory.** It watches the CPU
used by the command and its family. You can submit a
build without knowing how many compilers it will start.

## Quick start for agents

From the project directory, wrap the command you would normally run. For example,

```sh
"$HOME/.local/bin/ripsaw" run -j app:tests -- make test
```

- **Use the existing build flags.** Ripsaw needs no estimate of threads, and
  needs a memory estimate only for memory-heavy tasks (`--memory-need`, below).
  It controls new starts. It cannot force a serial command to run in parallel.
- **Submit once** for a complete suite or build. Use `-n N` only for N independent
  inputs selected by `RIPSAW_INDEX` (1 through N). Each task repeats the same command.
- **Share the pool.** Use the same user and socket. The first run starts it.
  Keep the client connected unless you explicitly [detach](#work-that-outlives-the-shell).
  Run batches from outside other Ripsaw tasks.
- **Inspect before intervening.** Check `status --json` and the waiting run's
  `held` reason. A negative balance during a burst is expected. Avoid changing
  shared limits or requesting `--solo` without an explicit reason.
- **Save the outcome.** Capture stdout, stderr and the client's exit code.
  Finished runs disappear from status. Check results before repeating anything.

### Copy this task to an AI agent

Replace the brackets. For a batch, include the input list and how to select one item.

```text
Read https://github.com/shreeve/ripsaw/blob/main/RUNNERS.md
Run [exact command and arguments] in [absolute working directory] as [project:job].
Use the shared local pool as configured. Run the isolated check first on
a new installation. Submit once unless I give you independent indexed inputs.
Keep the run client alive. Do not change shared settings, use solo mode, cancel
other work or replay uncertain results. If blocked, inspect status and explain
the wait. Report the exit code, elapsed time, verified results, failures and logs.
```

## Find the executable

Use the installed `ripsaw` on the host where the run will run. These examples
use `RS` for the absolute path. Set it in each terminal you use.

```sh
RS="$HOME/.local/bin/ripsaw"
"$RS" help
```

If your installation lives elsewhere, use `RS=$(command -v ripsaw)`. Keep the
client, working directory and shared pool under the submitting user. If the
workload needs a temporary `HOME`, set it **after** `--` with `env HOME=...`.

For a first install or an upgrade, follow [Install or update](README.md#install-or-update).
Coordinate changes to shared hosts with the owner. One release tag can be
pinned on all machines. The installer leaves any running pool in place.

For a development build from source, use Go 1.24+ and, on macOS, the
Command Line Tools. Lean is optional. Skip the clone if you have a checkout.
Coordinate upgrades with the pool owner. `ripsaw update` hands a busy pool
over without stopping its runs. A connected run keeps going through it.

```sh
repo="$HOME/Data/Code/ripsaw"
[ -d "$repo" ] || git clone https://github.com/shreeve/ripsaw.git "$repo"
mkdir -p "$HOME/.local/bin"
RS="$HOME/.local/bin/ripsaw"
[ ! -L "$RS" ] || rm "$RS"    # a link into Ripsaw.app, which must not be written through
(cd "$repo" && go build -o "$RS" ./cmd/ripsaw)
"$RS" run -h
```

For a reproducible trial, run `"$RS" version` and compare the client and
pool commits with the release commit or `git -C "$repo" rev-parse HEAD`.
A clean Git build reports the full commit.
Local changes add `+modified`. A build without version information reports
`unknown`. An older pool can report no version at all, shown as `unreported`.
Rebuilding the client leaves a running pool on its original version. The
`version` command never starts one. The same values are available in
`status --json` as `client_version` and `pool_version` when reported.
Tagged builds also report `client_release` and `pool_release` independently.

On a [managed Linux installation](PLATFORMS.md#use-a-persistent-linux-user-service),
the first submission asks systemd to start the delegated service. Report a
startup failure to the operator. Keep production submissions on the default
pool. Setting `RIPSAW_HOME` selects an independent pool for tests.

## Check a new installation in isolation

From a top-level shell, run this optional Python 3 check with `RS` set. It creates
a private pool, verifies every index exactly once, checks that all tokens returned
and stops only the test pool. Its environment changes stay inside Python.

```sh
python3 - "$RS" <<'PY'
import json, os, subprocess, sys, tempfile

if os.environ.get("RIPSAW_ACTIVE") == "1":
    sys.exit("Run this check outside a Ripsaw task")
with tempfile.TemporaryDirectory(dir="/tmp", prefix="ripsaw-") as home:
    env = dict(os.environ, RIPSAW_HOME=home)
    def call(*args):
        return subprocess.check_output([sys.argv[1], *args], env=env, text=True)
    try:
        rows = call("run", "-l", "smoke:index", "-n", "8", "--", "sh", "-c",
                    'echo "$RIPSAW_INDEX/$RIPSAW_COUNT"').splitlines()
        if sorted(rows) != [f"{i}/8" for i in range(1, 9)]:
            sys.exit(f"Unexpected task output: {rows!r}")
        s = json.loads(call("status", "--json"))
        if s["jobs"] or s["tasks"] or s["balance"] != s["budget"]:
            sys.exit(f"Pool did not drain: {s!r}")
    finally:
        call("stop")
print("PASS: 8 unique tasks, full balance restored")
PY
```

For real work, agents on the same machine and user account should share the same
socket. Leave `RIPSAW_HOME` unset for the default user cache, or use the agreed
absolute path to a short, private directory owned by you (mode `0700`). A different
directory creates a separate budget. Ripsaw runs locally.

## Choose one submission pattern

### One command, including a build that starts its own workers

Use the quick start above. Put Ripsaw options before `--` and the executable
and its arguments after it. Each invocation
submits a separate run, even when jobs match. Keep a stable project name before
the colon so related runs share their project's turn. Without `-j`, Ripsaw derives
a job from the checkout or directory and command.

Builds that write gigabytes, such as several agents building their own
worktrees, should declare what one build may write: `--disk-need 5G`. Each
start then waits until the filesystem of the working directory has room for
it beside the other builds already running there, instead of each agent
checking `df`, which races. Give it on the outermost `run`, as the agent
submits the build; a `run` nested inside a Ripsaw task refuses it. See
[disk need](PLATFORMS.md#disk-need).

### One command per independent input

**`-n 12` runs the same command 12 times.** Use it only when each invocation
knows which input to process. For a worker accepting a 1-based case number, use

```sh
"$RS" run -j app:cases -n 12 --progress -- sh -c 'exec ./run-one-test "$RIPSAW_INDEX"'
```

A worker that reads the environment itself can run directly. The single quotes
above defer expansion until the worker starts. Ripsaw passes an argument vector
directly, so shell expansion requires an explicit shell.

For many short, independent inputs that are ready together, prefer one `-n`
submission. It starts the CLI and connects to the pool once. CPU accounting
and any retries apply per task. The CLI returns a single result for the
whole batch. Leave concurrency automatic unless there is a real limit. Submit
unrelated runs as they arrive, even when a batch is in progress.

| Worker variable | Meaning |
| --- | --- |
| `RIPSAW_INDEX` | Input number from 1 through `RIPSAW_COUNT`. Stable across retries. |
| `RIPSAW_COUNT` | Total tasks requested. Defaults to 1. |
| `RIPSAW_TRY` | Attempt number, starting at 1 for each input. |
| `RIPSAW_RUN` | Numeric run ID within this pool's lifetime. IDs can repeat after restart. |
| `RIPSAW_JOB` | The same run ID as `RIPSAW_RUN`, kept through v0.5.x. Prefer `RIPSAW_RUN`. |
| `RIPSAW_ACTIVE` | `1` inside the task. Leave it set. |

For different arguments per task, freeze the input list before submission.
A Python worker can select `items[int(os.environ["RIPSAW_INDEX"]) - 1]`.
Pass file names as arguments. Keep output paths unique per run, index and attempt.
Tasks may finish in any order.

### A stage that must follow another run

`--after ID` queues a run now and starts it once run `ID` has exited, every
attempt and retry included. Repeat the flag for several prerequisites.

```sh
"$RS" run --after 41 --after 42 -j app:package -- make package
```

**It releases even if the prerequisite failed or was cancelled.** The
client prints which on stderr, for example `run 41 (app:build) failed (exit 2);
run 43 released anyway`. A detached run's `result.json` lists each
prerequisite under `after` with its `outcome` (`succeeded`, `failed` or
`cancelled`) and `code`. If the stage must not run after a failure, have it
check the prerequisite's output itself, or wait for the prerequisite's result
before submitting. An unknown ID is an error at submission (exit 2). An ID
that already finished is not waited for. IDs restart with the pool, so use
`--after` only with IDs from the current pool's `status`.

## What a runner must do

- Start `ripsaw run` in the desired directory with the intended environment.
  By default, keep the client connected until it returns. A disconnect cancels that run.
  Set any outer agent timeout long enough for queueing, execution and retries.
- Keep the worker in the foreground and wait for its children. Changing sessions
  can escape session accounting. Ripsaw kills leftover processes in the original
  process group or, with delegated Linux accounting, the attempt's entire cgroup.
- Submit batches at the top level. Inside a task, a nested single `run` executes
  directly in the current session. Submit batches, retries, timeouts, solo
  requests, detached runs, job limits, hard memory limits and memory or disk
  needs at the top level.
- Capture the exit status and both output streams. Only a single task inherits
  stdin by default. Concurrent output can interleave. Progress and solo notices go to stderr.
  Use per-input result files when you need a complete failure list.
- Cap a multithreaded task's own threads (`zig build -j6`, `make -j6`,
  `cargo build -j6`) or run it under a job limit (`--max-job 1`). Ripsaw
  charges a task it has not measured yet one CPU, or once its job has five
  clean tasks what they used; until then twelve builds that each use 14 CPUs
  can all start at once. Even learned, a second build can start once the
  first is up to speed, and the learned charge holds back ramping builds
  only when each is its own run, not a `-n` batch; `--max-job 1` holds them
  to one.
- Never put a per-case or per-run id in the job name. Use
  `-j project:job --name CASE`: learned memory, learned CPU, `--max-job` and
  the app's grouping all follow the job, and a job seen once never learns.
- To test timeouts or traces under load, make the load inside the test's
  own task, sized to the test: one command that starts the hog and the
  test together (`stress-ng -c 4 & ./test; kill %1`) under one run, with a
  time limit (`-t 10m`). Ripsaw measures the whole task, so it starts
  nothing new into CPUs the hog already uses, and the hog ends with the
  task. Never start a hog as its own run to fill a shared host, and never
  time anything over plain ssh. For a whole oversubscribed host, use burst,
  or `--solo --on CPUS` on Linux with the hog pinned inside those CPUs.

## Work that outlives the shell

Use `--detach` for an unattended command, for example when the SSH connection
will close. Keep the program itself in the foreground. Use a pool that will
survive logout, such as a [delegated user service](PLATFORMS.md#start-a-delegated-linux-pool).

```sh
dir=$("$RS" run --detach -j project:long-test -t 1h -- make test) || exit $?
printf 'Results on this host in %s\n' "$dir"
```

**A zero submission status means the run was accepted.** The client prints
the private output directory on stdout and the run ID on stderr. The worker
gets empty stdin. Ripsaw captures its streams in `stdout` and `stderr` and
publishes `result.json` after completion. Read its `code` for the final exit
status, including failures, cancellations and timeouts. For example, after
completion, `cat "$dir/result.json"` might show `{"id":7,"code":0}`.

While the run is queued or running, find it by job, ID and `output_dir` in
`"$RS" status --json`. Check there if the connection failed during submission.
Missing results do not establish success or failure. Verify the work before
resubmitting. A server crash or machine restart can still lose work. There
is no replay. Keep any logs you need and clean up your own result directory
afterward. Output may contain sensitive information. Avoid `--progress` with
`--detach` because the progress stream requires a connected client.

## Use limits only when the work needs them

| Option on `run` | When to use it |
| --- | --- |
| `--max 3` | At most three live commands in this run, for example for three test devices. The default `0` adds no run limit. Each command can still use multiple CPUs. |
| `--max-job 3` | Share a ceiling across independent submissions with the exact same `-j project:job`. The lowest positive request applies until its owner finishes. A limit from `set --job` stays after its runs finish. Other jobs can keep running. |
| `--memory-max 8G` | Enforce a hard memory ceiling for each attempt and its descendants. Needs a delegated Linux pool with the memory controller, or macOS, where the pool checks each attempt's footprint every sample and kills it when it passes the limit. Without `--memory-need` it is also the need: each start waits until a task could grow that far, so a cap far above real use leaves CPUs idle. Fix a submitted run with `set --run ID --memory-need SIZE`, not cancel and resubmit. Omit it for ordinary runs. |
| `--memory-need 6G` | For tasks that each use gigabytes. Declare the most one task is expected to use; each start then waits until that much memory is free, after setting aside what running tasks may still grow into. The pool measures every task, and raises the need if one grows past it. Submit everything at once with this instead of guessing a `--max-job`. Runs with a need wait behind the first of them that does not fit yet (`memory turn`). A need larger than can come free starts only in an empty pool, and the submitter is told; give a `--memory-need` below a `--memory-max` that is only a safety ceiling. Change it after submission with `set --run ID --memory-need SIZE`. The need is a reservation, not a stop: pair it with `--memory-max` at or above the need for a hard stop. |
| `--disk-need 5G` | For tasks that each write gigabytes to the filesystem of the working directory, such as builds. Each start waits until that filesystem has the need free, beyond the full need of every running task with a need there and the reserve (2 GB unless `set --disk-reserve`). A running task holds its whole need until it exits. Runs on other filesystems are not held. Runs with a need wait behind the first of them that does not fit yet (`disk turn`). An empty pool drops the default 2 GB, though not a reserve that was set, so a need that never fits waits until space is freed. Put it on the outermost run: a nested `run` inside a task refuses it. See [disk need](PLATFORMS.md#disk-need). |
| `--on 6` or `--on timing` | Linux only. Start each attempt on an exact CPU list or a [named group](PLATFORMS.md#linux-cpu-placement). Ordinary runs need no placement. |
| `-t 5m` | Give each attempt five minutes starting at launch. Queue time is excluded. Default off. |
| `-r 2` | Up to two additional attempts per failed input, behind fresh inputs. Only for work safe to repeat. Default off. With `-n N --host auto` it also lets another host rerun a chunk whose connection was lost, up to that many times, while the lost host may still be running it. Without `-r` the summary prints the flags that rerun just that part. |
| `--progress` | Print finished, live and failed counts and throughput to stderr. |
| `--weight 2` | Give the project twice the default weight for new starts. On delegated Linux pools it also affects running projects under contention. The first active run sets the weight until the project drains. Coordinate before changing it. |
| `--solo --why "compare build timings"` | For an explicitly requested quiet measurement. Once it takes its turn it pauses new starts for every other run in the pool. The optional reason appears in status and notices. Keep it short and free of private details. |
| `--solo --on 0-3` | Linux only: reserve just CPUs 0-3 for the measurement. Other runs keep running on the other CPUs with a smaller budget. Prefer this to a host-wide solo when a few CPUs are enough. On macOS it stays host-wide. |
| `--after 41` | Start only after run 41 has exited, whatever its outcome. See [above](#a-stage-that-must-follow-another-run). |
| `--job-total 240` | Say how many tasks the whole job has when you submit it as several runs. Give every run the same number. The Mac app then shows one bar for the job, such as 7 of 240 done, with the time left. |
| `--name "case 27.057"` | Name this one run, such as a test case, up to 120 bytes on one line. Keep `-j project:job` shared by every case (`rig:unit`) and put the case here: status, history, solo lines and the Mac app show the name, while learned memory, `--max-job` and grouping follow the job. |
| `--ok-exit 2,134` | Count these exit codes as success for this run: done, not failed, not retried by `-r`, and a batch with no other failure exits 0. For a command whose nonzero exit is a result, such as a test that reports a counterexample. A single task still exits with its own code, and history keeps it (`ok_exits`). A code Ripsaw caused stays a failure: a `-t` timeout (124), a cancel (130), a cleanup failure (125), a memory kill, and a SIGKILL (137) while the kernel was killing for memory, where Ripsaw can tell (Linux). |

To change a limit after submission, use `"$RS" set --run ID --max N` (or `none`)
or `"$RS" set --job JOB --max-job N` on **your own** job. Raising takes
effect on the next scheduling pass. Lowering never stops a task; new starts
wait until the live count is below the limit. An unknown or finished run is
refused (exit 1). `jobs[].max` and `max_label` in status show the current value.
To hand the rest of a batch to another host, `"$RS" set --run ID --last K`
starts no task with `RIPSAW_INDEX` above K and prints the flags for the rest,
for example `--index-base 40 -n 60 --count-total 100`: submit the same command
elsewhere with those flags (`--json` gives them as `flags`). Tasks above
K that already started finish here. The ones left out count as handed off, not
cancelled, so the run can still succeed. A run waiting with `--after ID`
starts when the tasks here end, not when the handed-off ones do.
`"$RS" set --run ID --memory-need SIZE` (or `none`, to fall back to
`--memory-max`) corrects a run's need the same way, alone or with `--max`. A
lower need starts waiting tasks on the next pass if they fit; the run's running
tasks set aside memory by the new need at once. A need above the run's
`--memory-max` is refused (exit 2), and a need below a task's largest measured
use stays at that use. `jobs[].memory_need_bytes` shows the need in force.
A `set --job` limit is standing: it also holds later submissions with that
exact job, and can be set before any of them exist, until
`--max-job none` removes it. Remove it when your work is done. Status shows
standing limits in `label_limits`. They survive `"$RS" update`, a reboot and a
crash (before v0.5.5 a reboot or crash dropped them), and an idle pool keeps
running while one exists.

Solo requests take turns in arrival order. After each solo, every ordinary run
already waiting gets one start under the usual rules before the next solo.
Further submissions cannot extend that turn. All other live commands, even sleepers,
must finish before the solo run starts. It keeps the pool through its final attempt.
Use `--solo --max 1` to serialize a solo batch. Programs outside the pool can still
affect timings.

When a solo must wait for running work, it prints one line at once, such as
`ripsaw: note: solo waits for 2 running tasks; oldest is emdb:test run 525, running 34m,
limit 150m (may wait up to 1h56m)`. The bound comes from each task's `-t`; a task
without one gives `no time limit`, and the line names its run. If the wait is too long, cancel your solo and
ask the owner rather than cancelling someone else's run. `solo.wait` in
`status --json` repeats the line.

With `--on` on Linux, the solo reserves only those CPUs. Ripsaw pins other runs'
new tasks to the remaining CPUs and moves running tasks, including other
projects', off the reserved ones without asking them; they get the CPUs back
when the solo ends. The solo waits only for tasks it cannot move (pinned there by their own
`--on`, or refused by the kernel). `solo.cpus`, `solo.others_cpus`,
`solo.others_budget` and `solo.moved_tasks` show the split. A run whose own
`--on` overlaps the reserved CPUs waits as for a host-wide solo.

### A benchmark that needs the drive

A saturation test should be able to use the full device. Build the harness
first. For a clean baseline, ask for one short solo interval around the actual
measurement. For a deliberate contention test, start all intended participants
inside one foreground coordinator and wait for all of them.

```sh
ripsaw run -j db:durability --solo --why "measure sustained sync writes" -- ./bench
```

The pool never adjusts an active command's disk priority. Solo runs are exempt
from disk pacing. Ordinary CPU, memory, timeout and explicit concurrency limits
still apply to Ripsaw launches. A coordinator can synchronize its own workers.
Use an ordinary foreground coordinator when other runs should be free to run.
Check for programs outside the pool and record any overlap that affects results.

### Hold narrowly

When your work causes trouble (a jammed disk, a starved host), hold or cap
only the work that causes it. Tighten a running run in place with
`set --run ID --max N`, or drop its queue with `cancel --waiting RUN`. When you
write the fix, apply it by hand to the held work at once. Never hold all of
your work until a fix merges: work waiting while CPUs are free is the failure
this pool exists to prevent.

## Inspect a wait from another terminal

```sh
"$RS" status
"$RS" status --json
```

`status` only inspects a running pool. No pool is normal before the first run
or after idle exit: `status` then prints `No pool running; the next ripsaw run
starts one.` and exits 0, and `status --json` prints `"running": false`. Before
v0.5.1 it exited 1, so a script that waits for a pool with
`until "$RS" status; do sleep 1; done` no longer waits. Check the JSON instead:
`until "$RS" status --json | grep -q '"running":true'; do sleep 1; done`.
Bare `"$RS"` starts or joins a pool and shows status. The background pool exits
after one idle minute by default; `set --idle` changes that, and is kept for
the pools later runs start.

A task borrows one CPU at launch. Every 100 ms by default, Ripsaw measures CPU
time across each live task's family. It charges the larger of the two latest
aggregate readings. A sleeper can cost zero. A burst can drive `balance` negative.
Running commands continue, and new starts need at least one free token. An exit
releases the remaining charge immediately. This is a soft budget. Host activity
also includes unrelated programs.

In JSON, `jobs[]` lists runs: `id` is the run ID and `label` the job name. Match both. Check `waiting`, `running`, `done`,
`failed` and the optional `held` reason. Match `tasks[].job` (the run ID; new builds add `tasks[].run`) to that ID for the
index, attempt (`try`), PID, elapsed seconds, `cpus` and `pending` state.

`now_ms`, `jobs[].submitted_ms` and `tasks[].started_ms` are server Unix
timestamps in milliseconds. A run's submission time stays fixed across the
batch and its retries. For a single first attempt, subtract submission time
from start time to estimate queue delay. To catch short tasks that finish
between snapshots, compare `starts` on the same pool PID. It counts launched
attempts, including retries, and resets when the pool restarts.

Check `accounting` for `session` or `cgroup-v2`. Both use the same commands.
On Linux, `cgroup_fallback` explains why the pool is using sessions. Look at
`capacity.quota_cpus` for a visible Linux quota and compare `host.idle` with
`balance`. A full machine can still have spare pool tokens.

In session mode, a worker may outlive an intermediate helper and get
collected outside the family. A first drop can show up in `missed_samples`.
The optional `tasks[].session_rebases` counts confirmed corrections during
this attempt. A past correction does not by itself hold a run. Check the
current `held` and `warning` fields. The pool trace records `miss`, `rebase`
and `fallback` events.

If a live task shows low CPU use, take two snapshots a second apart. High
`demand.waiting_threads` suggests contention. Low usage and little wait are
consistent with sleeping or blocking on I/O. Missing or partial readings are
inconclusive. These estimates never change a task's charge. The
[platform guide](PLATFORMS.md) explains the counters and Linux throttling.

The `held` values below are the JSON values, which keep their old words through v0.5.x. The status text shows `job limit` for `label limit`, `run limit` for `job limit`, `after run N`, `solo run N` and `waiting for ordinary runs`. Match the JSON values in scripts.

| `held` | What allows progress |
| --- | --- |
| `cpu` | A lower measured charge or an exit restores a full token. If `cpu_limit` is `host idle`, programs outside Ripsaw hold the CPUs: they must ease, or the pool must empty to its one-task valve. |
| `measuring launch` | The first or a parallel launch needs a reading or completion before more work from this batch starts. |
| `job limit` | An attempt in this run finishes, freeing a place under `run --max`. |
| `disk I/O` | A live task in this job took part in repeated I/O stalls. A lower or missing reading, the last contributor's exit or the next one-second trial can release the wait. |
| `label limit` | The live count for this job must fall below `max_label`, or the submission imposing the ceiling must finish. A standing limit in `label_limits` lasts until `set --job L --max-job none`. |
| `live limit` | A live command exits or enough sleepers in other runs qualify for extra places under automatic limits. |
| `incomplete CPU reading` | A valid reading restores evidence for extra places, or a normal place opens. Check `missed_samples` and `warning`. |
| `memory need` | The run's `memory_need_bytes` (its `--memory-need`, else its `--memory-max`) does not fit in `memory_free_bytes` beyond `memory_reserved_bytes` and a 1 GB margin. Running tasks finishing or reaching their need releases it. |
| `memory turn` | An earlier run with a need and no task running is first in line for memory, and will fit once running tasks with a need exit. Its start releases the wait. A job whose recent tasks nearly all ended within 30 seconds may pass it while it could not start anyway, in memory it will not need. `memory_turn` names that run, its need and the need's source, and what fits now; the status text adds a `Memory turn` line and a `Set aside` line by job, with the learned p90 beside a pinned or declared need, so an over-pin shows. |
| `disk space` | The run's `disk_need_bytes` does not fit in `disk_free_bytes` beyond `disk_reserved_bytes` and the reserve (`disk_reserve_bytes`, else 2 GB, which an empty pool drops), on the filesystem of its working directory. A running task with a need exiting, or space freed by anyone, releases it. The submitter is told once. |
| `disk turn` | An earlier run with a disk need on the same filesystem and no task running is first in line, and will fit once running tasks with a need there exit. Its start releases the wait. |
| `memory pressure` | Critical macOS pressure or high Linux memory stalls must ease, or the pool must empty. A missing reading preserves a prior guard. |
| `memory warning` or `memory reading unavailable` | Only extra places are blocked by this check. A normal reading or a free ordinary place can help. |
| `after job N` | Run N must exit: all its attempts, success or not. `jobs[].after` lists every prerequisite still outstanding. Cancelling run N also releases it. |
| `waiting for ordinary jobs` | The next solo yields to waiting runs. `solo.ordinary_turns` counts the remaining starts. |
| `solo job N` or `draining other tasks` | Check `solo` for the owner and `solo.wait` for how long. Other tasks must drain before it runs; with `solo.cpus`, only tasks that cannot leave those CPUs. Keep timing intervals short. |

When `held` says `disk I/O`, check `jobs[].disk_wait_ms`, `disk.waiting`,
`disk.contributors` and `disk.release`. Each contributor includes its run,
job, direction, measured traffic and observation interval. `next_ms` gives
the time to another trial for that job. The total under `disk.waiting` counts
tasks once. Multiple contributors may explain the same wait. A connected
caller receives one notice on stderr when its run first waits for disk I/O.
The pool can report pressure while delaying zero starts.

With a CPU budget of N, automatic mode allows 4N ordinary live commands and up
to N extra behind confirmed sleepers in other runs. `max_live` is the upper bound.
If work appears stuck, compare two timestamped snapshots. Record the pool PID,
balance, live counts, hold reason, `memory.state`, `memory_state_ms` and
`memory_pressure`. Dispatch works without status polling.

## Finish, cancel and report

- For a connected client or a detached run's final result, `0` means all tasks
  succeeded. A single task returns its program's exit code,
  `124` for timeout or `128 + signal`. A final single-task timeout also
  produces `ripsaw: timeout` on stderr or `"error":"timeout"` in a detached
  result. A program can return 124 on its own. A batch returns `1` if any input ultimately
  fails. Check stderr for client or connection failures too. Lines that
  start `ripsaw: note:`, and the `ripsaw: SOLO job` lines, are notices: a
  wait, a change or a killed attempt that may be retried. They never mean
  the run failed; its exit code says that.
- Common diagnostics include `2` for invalid usage, `125` for a supervision
  or cgroup cleanup error, `126` for a launch failure
  and `127` for a missing executable. A run cancelled via the pool returns `130`.
  An attempt over its `--memory-max` (on macOS, or the Mac's physical memory)
  is killed and returns `137` with `memory limit` as its error. On delegated
  Linux an attempt the kernel killed because the pool's limit or the whole
  host ran out returns `137` with `pool out of memory` or `host out of
  memory`. That one is not the task's fault: the pool holds new work for a
  minute, and a retry may succeed. A batch prints each memory kill as a
  `ripsaw: note: run N task I try T killed: ...` notice, and status lists the
  reason as `error` in `jobs[].failures`.
  A cleanup failure fails only that attempt, which `-r` can retry. A launch
  failure stops the run's remaining inputs.
- A client that returns before its run finished prints why on stderr: who
  cancelled it, the launch error, a lost pool connection or the signal it got,
  with the run ID and how many tasks never started. The pool logs the same
  line. Keep stderr, or at least its last lines.
- To cancel **your own** run, verify the current pool PID, run ID and job
  in a fresh snapshot. Then use `"$RS" cancel RUN` with the numeric run ID.
  Never substitute a task PID. This stops running tasks too.
- To stop a batch early without killing work in progress, use
  `"$RS" cancel --waiting RUN JOB`. It drops the unstarted tasks and queued
  retries; running tasks finish. Don't make the remaining tasks exit early
  as a no-op instead: that counts them as finished. Dropped tasks count as
  `cancelled` in status, the watch feed and `result.json`. The run ends when
  its running tasks exit; its client prints `ripsaw: cancelled: 6 done,
  0 failed, 12 cancelled` and exits 130, or 1 if a running task failed.
  Passing the job refuses a mistyped run ID (exit 1), as it does for `cancel RUN JOB`.
- Finished runs disappear from status. The queue lives in memory. If the pool
  crashes, queued work is lost and commands may survive. Check processes and
  outputs before retrying. Only resubmit confirmed missing, safe-to-repeat work.

Report the command, directory, job, exit code, elapsed wall time, successful
and failed inputs, relevant waits, and output or log locations. Mark unknown
results as unknown. For a throughput trial, compare the same inputs and record
successful tasks per second and time spent waiting with capacity free.

## Pool controls for the operator

These affect everyone sharing the socket. Leave them alone for an ordinary run.

- `"$RS" set --cpus 4 --max 12` changes the shared budget and live limit.
  `set` starts a pool if needed and changes only supplied settings. Existing
  tasks continue. `set --cpus auto` restores automatic CPU sizing.
  `set --max 0` restores automatic concurrency.
- `set --disk auto` enables [same-job pacing](DESIGN.md#disk-io). This is the
  default for shared pools. `set --disk observe` reports stalls without pacing.
  `set --disk off` stops disk monitoring. Changing mode clears any disk wait.
  The setting lasts for this pool. See [startup settings](PLATFORMS.md#disk-policy)
  for machine-local defaults.
- `set --disk-reserve 15G` keeps 15G free beyond every `--disk-need` on the
  host, for writers outside the pool, and is saved for later pools.
  `set --disk-reserve none` restores the 2 GB default. See
  [disk need](PLATFORMS.md#disk-need).
- `set --sample 100ms` sets the measurement interval (10–1000 whole milliseconds).
  `set --idle 0` disables idle exit. Add `--json` to a change to read back the
  result. Settings last only for this pool's lifetime.
- `"$RS" serve --trace` starts a foreground pool for diagnostics when none is
  running. It stays up by default. `"$RS" stop` refuses while runs remain.
- Linux cgroup setup and kernel limits belong to the pool operator. Agents
  should join the configured socket and leave those controls alone.

See the [README](README.md) for examples and [DESIGN.md](DESIGN.md) for the
full scheduling and recovery rules.
