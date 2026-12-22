# Running Ripsaw on Linux and macOS

Start with `ripsaw run -- command` on either OS. No thread counts, CPU estimates or memory predictions are required. Use `ripsaw status --json` to see how the **running pool** accounts for workers. Rebuilding the client leaves an existing pool on its original version.

| | macOS | Linux session | Linux delegated |
| --- | --- | --- | --- |
| `accounting` | `session` | `session` | `cgroup-v2` |
| CPU charged | Native process and reaped-child time of the command's tree and session | Process and reaped-child time from `/proc` | Attempt subtree's `cpu.stat` |
| Estimated time waiting for CPU | `ri_runnable_time` minus running time | Thread `schedstat` when available | Thread `schedstat` and separate group pressure |
| Project weight | Next eligible start | Next eligible start | Next eligible start and kernel scheduling between running projects |
| Leftover processes on exit | Original process group | Original process group | Entire attempt subtree, including new sessions |
| Disk signal | Device timing and task bytes | Host I/O stalls only | Host and attempt stalls with group or matched process bytes |
| Memory safety signal | Native memory pressure | Host memory stalls | Host memory stalls, plus group diagnostics |

## Read the numbers

- `budget` is the pool's soft CPU target. `balance` is available launch capacity. A reading of 0.99 means the pool has just under one token left. A new command needs one full token.
- `host` includes other programs. A host with no idle CPU can still show a positive pool balance. CPU time delivered to this pool may have fallen because other programs won the CPU.
- `tasks[].cpus` is the latest charged CPU rate before the [two-window calculation](DESIGN.md#two-clocks). During launch or a meter failure check `pending` and `missed_samples` too. A pending task's rate is its start charge: one CPU, or its job's learned CPUs, which for a one-task run stay its least charge until it reaches 80% of the job's median or has run 30 s (`jobs[].cpu_learned`, see [learned CPU](DESIGN.md#learned-cpu)), shown as `starting (13.8)`. The third consecutive miss activates the one-token estimate. The warning clears when the affected tasks recover or exit.
- `tasks[].demand` estimates average runnable threads and the subset waiting for CPU over `interval_ms`. A task getting two CPUs with eight runnable threads and six waiting is contending for CPU. A sleeper can have zeros in all three fields. Waiting threads cost no tokens.
- `budget_automatic` tracks CPU sizing. The older `automatic` field tracks the live command ceiling. The two settings are independent.

Take two snapshots about a second apart. On Linux the first status request for an attempt establishes a baseline for [thread scheduler statistics](https://docs.kernel.org/scheduler/sched-stats.html). The server reads these counters outside the admission loop and shares recent results across clients. Its minimum interval is 100 ms. The CPU rate and the demand estimate can cover different intervals. A missing estimate means there were no comparable readings.

On macOS the meter reads `RUSAGE_INFO_V4`, with V1 as a CPU-only fallback. Apple's [runnable timer](https://github.com/apple-oss-distributions/xnu/blob/main/osfmk/kern/thread.h#L648) includes running time. Ripsaw compares a process's own running and runnable time over the same accepted interval. Only the CPU bill includes reaped children. `core_classes` describes available hardware performance levels. One CPU-second counts equally across levels, even if the work completed differs.

These are interval estimates. Threads can start and exit between observations. Timer updates can land in adjacent windows, especially during short bursts. Use several readings to judge a trend. `partial: true` means only some identities could be compared. No estimate changes priority, suspends a task or blocks a launch.

## Disk policy

`auto` is the default for shared pools: it can pace starts with a matching
job. `observe` reports stalls without pacing, and is the default for an
isolated pool (`RIPSAW_HOME`) and for a configuration file that can't be read.
`off` disables this meter. `ripsaw set --disk MODE` changes the live pool
until it exits. `ripsaw serve --disk MODE` sets a foreground pool's mode.
To change future shared startups, put one mode on a line in the user
configuration file below. Start the next pool normally. A serving pool
keeps its current mode until changed or restarted.

| Platform | File |
| --- | --- |
| macOS | `~/Library/Application Support/ripsaw/disk` |
| Linux | `$XDG_CONFIG_HOME/ripsaw/disk` or `~/.config/ripsaw/disk` |

An explicit foreground flag takes precedence. A missing, malformed or
unreadable file falls back to observation. Private pools selected with
`RIPSAW_HOME` ignore that file. Check `disk.mode` in `status --json`.

On macOS the pool reads [block storage counters](https://developer.apple.com/documentation/iokit/ioblockstoragedriver_h_user-space/defines)
and family I/O from the ordinary process scan. A task's reported I/O can lead
or lag device completions. Multiple active devices make attribution ambiguous.

On Linux, [pressure stall information](https://docs.kernel.org/accounting/psi.html)
reports time spent stalled. A blocked task can be a victim of another writer.
The pool first checks host pressure, then reads delegated attempt counters only
during high pressure. It can use `io.stat` or sample stable process identities
and `/proc/PID/io` within the attempt. The fallback can miss short-lived
children. It skips groups with more than 512 listed processes. Session pools
lack the per-attempt stall signal and only report host pressure. Ripsaw does
not enable an I/O controller or change device weights, quotas or priorities.

## Automatic sizing

Linux checks affinity, effective CPU sets and finite `cpu.max` values up to the visible cgroup v2 mount. This works without delegation. A container can hide limits outside that mount. `capacity` reports the automatic target and its source, including the tightest visible `quota_cpus` when present. A quota of 1.5 CPUs permits a two-token soft budget, so a serial process can leave useful capacity for another. The kernel still enforces its own bandwidth limit.

The pool refreshes its inputs roughly once a second. On Linux it follows both shrinkage and expansion of the allowed CPU set. A server started with an explicit `GOMAXPROCS` still respects that ceiling in automatic mode. An explicit `set --cpus 2` fixes the soft budget even when the quota changes. Use `set --cpus auto` to resume automatic sizing. A lower budget can make the balance negative while existing workers continue.

## Linux CPU placement

Use placement for measurements or tools that require particular logical CPUs.
For instance, on a host where CPU 6 is available, run

```sh
ripsaw run -l perf:latency --solo --why "compare latency on CPU 6" --on 6 -t 5m -- ./benchmark
```

Use a sorted list of disjoint ranges such as `0-1,3,6` for a larger set.
To name sets, put a JSON object in `~/.config/ripsaw/cpus.json`, or under
`$XDG_CONFIG_HOME/ripsaw` when set. Choose names that start with a letter.
For example, on a machine with eight logical CPUs, the file might contain

```json
{"timing":"0,2","other":"1,3-7"}
```

`--on timing` applies that set to each attempt. The client resolves the name
on the machine where it submits the run. The worker checks the inherited set,
applies the mask and reads it back before executing the program. Its children
inherit the mask. The program sees the list in `RIPSAW_CPUS`. Status reports
the request in `jobs[].affinity`. CPU IDs from 0 through 8191 are supported.

A bad name, malformed list or macOS request fails at submission. The one
exception is `--solo --on` on macOS, which is accepted and runs host-wide. If the
requested CPUs are unavailable at launch, the attempt fails with 126 without
running the program. Both Linux accounting modes support placement. On its
own, `--on` reserves no CPUs, and a program can change its own affinity later.
Several tasks with the same mask can share those CPUs.

With `--solo`, `--on` reserves the listed CPUs for that run instead of the
whole pool: other runs run pinned to the remaining CPUs and running tasks
are moved off the reserved ones. See [partitioned solo](DESIGN.md#partitioned-solo).
On macOS, `--solo --on` is accepted and runs host-wide.

## Start a delegated Linux pool

Ordinary shell invocations can use session accounting without setup. For kernel sharing, give a foreground server a dedicated [delegated cgroup v2 subtree](https://systemd.io/CGROUP_DELEGATION/). Ripsaw recognizes a manager leaf named `ripsaw-manager`. Its parent must be a writable, dedicated delegation below the visible mount root. Ripsaw never moves other processes into or out of that tree.

For a private trial on a host with a user systemd manager supporting [DelegateSubgroup](https://www.freedesktop.org/software/systemd/man/latest/systemd.resource-control.html#DelegateSubgroup=) (systemd 254 or newer), run the following in one shell from a built checkout.

```sh
RS="$PWD/bin/ripsaw"
export RIPSAW_HOME="$(mktemp -d /tmp/ripsaw.XXXXXXXX)"
systemd-run --user --collect --unit="ripsaw-trial-$$" \
  --setenv="RIPSAW_HOME=$RIPSAW_HOME" \
  -p Delegate=yes -p DelegateSubgroup=ripsaw-manager \
  "$RS" serve --cgroup required
"$RS" status --json
```

Wait for `status` to show `"accounting":"cgroup-v2"` before running a run. If the unit fails, inspect the unit log. A plain `run` can automatically start a different server when the socket is absent. Use the same user and `RIPSAW_HOME` for every participant. Keep this trial separate from the shared pool.

```sh
"$RS" run -l demo:batch -n 8 -- sh -c 'echo "$RIPSAW_INDEX"'
"$RS" status --json
"$RS" stop
unset RIPSAW_HOME
```

The [Linux cgroup v2 interfaces](https://docs.kernel.org/admin-guide/cgroup-v2.html) must expose the CPU controller, `cpu.stat`, `cgroup.events` and `cgroup.kill`. The server tries [atomic placement](https://man7.org/linux/man-pages/man2/clone.2.html) in a disposable group before accepting work. Hosts without the required controller, permissions or system calls use sessions in auto mode. `cgroup_fallback` gives the reason. Explicit kernel controls require a working backend and fail at startup if unavailable.

## Use a persistent Linux user service

Use the [sample unit](contrib/systemd/ripsaw.service) when a shared host
requires delegated accounting even after logout or a pool restart. Install
the [native executable](RUNNERS.md#find-the-executable) at
`~/.local/bin/ripsaw`. Both the CLI and the service run that file.
The example assumes systemd 254 or newer, a user manager, a unified cgroup
v2 hierarchy and the default user cache and configuration directories.

For a new installation, first check `ripsaw version`. If there is already a
pool, arrange a handoff with its owner and let its work drain before stopping
it. Run these commands from the checkout as the submitting user, outside any
task, with `RIPSAW_HOME` unset. Keep any existing site-specific unit and
limits for review.

```sh
(
  set -euC
  mkdir -p "$HOME/.config/systemd/user" "$HOME/.config/ripsaw"
  cat contrib/systemd/ripsaw.service > "$HOME/.config/systemd/user/ripsaw.service"
  systemctl --user daemon-reload
  printf '%s\n' systemd > "$HOME/.config/ripsaw/autostart"
  systemctl --user enable --now ripsaw.service
)
ripsaw status --json
```

Check that `accounting` is `cgroup-v2` and that the pool PID matches
`systemctl --user show ripsaw.service -p MainPID --value`. The service
stays alive when idle. For work that must outlive the last login, ask the
host operator to verify that the user manager stays running after logout.

The optional `autostart` file under `$XDG_CONFIG_HOME/ripsaw` (normally
`~/.config/ripsaw`) must be a regular file containing `systemd`. When the
default socket is unavailable, bare `ripsaw`, `run` and `set` then ask
`/usr/bin/systemctl --user start ripsaw.service` to start the pool. Startup
errors are reported to the caller. Inspect `journalctl --user -u ripsaw.service`
if it fails. Existing connections, explicit `serve`, `status` and `version`
do not use this setting. An explicit `RIPSAW_HOME` keeps the usual independent
startup behavior.

To return to built-in startup, pause submissions, wait for an empty pool,
then disable and stop the user service and move the `autostart` file aside.
Leaving that file in place requests the service again on the next cold start.

## Linux pool controls

These are **server startup options**. Leave them unset for ordinary runs.

| Option | Effect |
| --- | --- |
| `serve --cgroup auto` | Use a dedicated delegation when available. This is the default. |
| `serve --cgroup required` | Refuse to start if the delegation or placement check fails. |
| `serve --cgroup off` | Use sessions even inside a delegation. Automatic quota detection stays active. |
| `serve --cpu-max 1.5` | Set a shared worker bandwidth ceiling of 150,000 microseconds per 100,000 microseconds. Short bursts can use multiple cores. Throttling can add latency. |
| `serve --memory-high 1073741824` | Request reclaim and throttling above 1 GiB across workers. The value is in bytes. Usage may exceed this threshold. |

The manager stays outside the worker subtree. The server controls apply to all workers together. Neither resource limit is enabled by default. External quotas and service limits can still apply.

For a known memory safety boundary, `ripsaw run --memory-max 8G -- command` sets `memory.max` on each fresh attempt **before launch**, and `memory.swap.max` to 0 where the kernel accounts swap, so the attempt stops at its limit instead of paging out. A plain count means bytes. K, M, G and T are binary multiples. The limit covers the command and its descendants together. Each parallel attempt has its own limit. Use `--max` or `--max-job` if simultaneous workers also need a ceiling. The kernel can reclaim memory or kill the attempt as a group under memory exhaustion. An attempt killed at its own limit fails with `memory limit`; one killed because the pool's cgroup or the host ran out fails with `pool out of memory` or `host out of memory` (see [Memory pressure](DESIGN.md#memory-pressure)). The ceiling is a hard stop, and without `--memory-need` it is also the task's [memory need](#memory-need): a task may grow that far, so the pool sets that much aside before the next start.

On Linux the pool rejects `--memory-max` if delegated memory control is unavailable; on macOS the watchdog below enforces it. Older servers reject the new limit options, `--memory-need` and `--disk-need` too. Check `ripsaw version` if a recently installed client is talking to a previous server. In JSON, `jobs[].memory_max_bytes` reports the request and `tasks[].resources.memory_max_bytes` reports the kernel's finite limit when available.

### Memory need

`ripsaw run --memory-need 6G` declares the most memory one task is expected to use, and makes each start wait until it fits. A need is a reservation, not a limit: nothing stops a task that grows past it, while `--memory-max` does. Without `--memory-need`, `--memory-max` is the need, so every task with a bounded growth is counted. Declare a need below the limit when tasks stay well under it. Before a start the pool compares the memory new work can use with the need plus what every running task with a need may still grow into, whatever its project, plus a 1 GiB margin for the kernel and untracked processes. The pool measures each task every sample: a cgroup's `memory.current` less reclaimable file cache on delegated Linux, the resident memory of the session's processes less shared and file-backed pages on other Linux pools, and the physical footprint on macOS. Before a start it reads free memory again if the latest reading is more than a sample old, so runs that arrive together, or after a quiet spell or a handover, see current numbers. A task reserves only the gap between its use and its need.

The pool learns what a job's tasks use. Each task's peak, its largest reading or, for a task too short to sample, the largest resident set the kernel reports at exit, joins a window of the job's last 200 peaks. Only a task that exits 0, in a run not cancelled, teaches the job, and a run learns only from peaks taken under a `--memory-max` at least as large as its own (none counts as the largest). Once five such tasks have exited, a task's need is their p90 peak × 1.25, rounded up to 64 MiB, at least 64 MiB and at most `--memory-max`. That replaces a declared `--memory-need`, which is only the starting point, unless the run pins it with a trailing `!` (`--memory-need 6G!`) for a known-spiky workload. One outlier does not raise the need of every later task, and a task that grows past its reservation is still bounded by `--memory-max` and the pressure guard. A run with neither option is still never held for memory, but its job is learned. The profiles are kept in `state.json` beside the pool's socket, so a restart keeps them; a file with an invalid value keeps its valid ones and is moved to `state.json.bad`. Status shows each job's need and its source in a `Memory needs` line (`learned p90 1.2 GiB from 140 tasks`, `declared`, `pinned`, `cap`), and JSON adds `jobs[].memory_need_source`, `memory_p90_bytes` and `memory_samples`.

The memory new work can use is `MemAvailable` on Linux, or the room left under `memory.max` or `memory.high` of the pool's cgroups or any above them when that is smaller. A pool without delegated cgroups sees only `MemAvailable`. On macOS it is free memory plus clean file cache and purgeable pages. Runs with a need start in the usual fair order: while the first of them with no task running does not fit, the others with a need wait behind it, so smaller tasks cannot starve a larger one. Only a job whose recent tasks nearly all ended within 30 seconds may pass it, and only while it could not start anyway, in memory it will not need ([passing the memory queue](DESIGN.md#passing-the-memory-queue)). The others' wait reports `memory turn`. Once a job has 50 clean tasks on record and a run 20 of its own, what that run's tasks may still grow into is reckoned for them together, not as each one's full need ([pooled reservations](DESIGN.md#pooled-reservations)). A run with a task running is already making progress and holds no one, and neither does a run that would not fit even once the running tasks with a need exit: it waits until enough memory comes free, or for an empty pool, which always starts one task. Its submitter gets one notice saying why it waits. Lower its need with `--memory-need` when `--memory-max` is only a safety ceiling, or for a run already submitted with `set --run ID --memory-need SIZE`. Runs with neither option are not held: the pool cannot know how far they grow, so their current memory shows in the reading and the margin and pressure guard cover the rest. The [pressure guard](DESIGN.md) still applies. In JSON, `jobs[].memory_need_bytes`, `tasks[].memory_bytes`, `memory_free_bytes` and `memory_reserved_bytes` report the terms, and `jobs[].memory_set_aside_bytes` each run's part of the reservation. While any run waits for memory, `memory_turn` names the run at the front (`run`, `label`, `name`, `need_bytes`, `source` and `fits_bytes`, the largest need that fits now, and `held` when something else, such as disk space, holds that run itself), and status prints it on a `Memory turn` line with a `Set aside` line: by job, what its running tasks may still grow into, of running tasks × need, and the need's source, with the job's learned p90 beside a pinned or declared need, so a need pinned far above use shows. Lines that list jobs show five, then `+N more`.

Each project gets a sibling cgroup with the project's weight (its clamped `--weight`, or the one `set --project` gives it, which also applies to running attempts at once) as `cpu.weight`. Each attempt gets a fresh child group. A build with weight three can use spare CPU while a project of weight one sleeps. Under sustained competition the kernel favors the heavier project. A project with no live work still needs a launch token. No weight guarantees a maximum wait.

The command starts directly inside its group. On exit Ripsaw checks `cgroup.events`, kills remaining descendants, reads final CPU time and removes empty groups before releasing the attempt. Cancel and timeout first allow the original process group 500 ms to handle termination. A retry gets a new group. An attempt that cannot be placed fails visibly. A command is never silently retried outside a configured limit. Keep workers in the foreground. Cgroups here manage cooperating workloads under the same user account, without sandboxing them.

### Disk need

`ripsaw run --disk-need 5G` declares the most one task is expected to write to the filesystem of its working directory, and makes each start wait until it fits. Before a start the pool compares the free space there with the need, plus the full need of every running task with a need on the same filesystem, whatever its project, plus a reserve, 2 GiB unless set. The pool cannot see what a task writes, so a running task sets aside its whole need until it exits, even after writing part of it: that can delay a start, but never lets running tasks fill the disk. The reserve is room for the system's own files, such as swap on macOS, and for writers outside Ripsaw; a full disk breaks far more than one build.

Free space is `f_bavail` times the fragment size from `statfs` on the run's directory (`f_frsize` on Linux, `f_bsize` on macOS): what an unprivileged writer may still use. Filesystems are told apart by the directory's device number at submission, so runs on different filesystems never hold each other; a directory later moved to another filesystem is still judged by the first. The pool reads free space when a run with a need arrives, and again before a start if the latest reading is more than a sample old. A run whose directory cannot be read is refused at submission. Like memory, runs with a need on one filesystem start in the usual fair order, and while the first of them with no task running does not fit, the others wait behind it (`disk turn`). A run that also has a memory need keeps its turn on both while either holds it, so streams of memory-only and disk-only runs cannot starve it. With the default reserve, an empty pool drops it: a task still starts only if its need fits in free space, because nothing else guards the disk, and a need that never fits waits until space is freed or the run is cancelled. Without a reading no start waits, and runs without a need are never held. A run that waits tells its submitter once, also across `ripsaw update`.

Inside a Ripsaw task, a nested `run` refuses `--disk-need` and `--memory-need`: the outermost run already admitted the task. Put the need on the outermost `run`, and call the build directly in scripts that may run inside a task. In JSON, `jobs[].disk_need_bytes`, `disk_free_bytes` and `disk_reserved_bytes` report the terms for the run's filesystem.

To keep more free for work outside the pool, such as another project's builds and the caches they leave behind, set a reserve for the host: `ripsaw set --disk-reserve 15G`. Each start with a need then waits until its need fits beside 15G kept free, on every filesystem, and the reserve holds in an empty pool too, since it promises room to others. `set` saves it in `disk-reserve` beside the [disk policy](#disk-policy) file, and the client that starts a pool passes it on, so it outlives a pool that exits when idle; `set --disk-reserve none` restores the 2 GiB default and removes the file, which can also be written by hand (`15G`). An isolated pool (`RIPSAW_HOME`) neither reads nor writes it. Jobs without `--disk-need` are still never held, so the reserve guards the disk only as far as large writers declare their need. Status shows the reserve, and JSON reports it as `disk_reserve_bytes`. This is unrelated to [disk pacing](#disk-policy) (`set --disk`), which delays starts after I/O stalls.

Because the reserve guards only runs that declare a need, the pool also warns when any filesystem it can see runs low. Every five seconds, off the dispatch loop, it reads the free space of its own directory, its home and temporary directory, and each live task's working directory and `TMPDIR`, once per device. A filesystem with less free than the reserve, or 5 GiB while the reserve is the 2 GiB default, gets a `Low disk` line in status naming its mount and free space, `disk_low` in JSON (`mount`, `free_bytes`, `threshold_bytes`) and in the watch feed (capability `disk_low`), and a line in the warning color in the Mac app's Disk I/O panel. It only warns: nothing is held for it.

### macOS memory watchdog

macOS has no cgroups, so a Mac pool enforces memory itself. Every sample, about ten times a second, it adds up the physical footprint of each attempt's processes: the command, every descendant, and every process in its session, as for [CPU](DESIGN.md#which-processes-are-a-tasks). An attempt over its `--memory-max` is stopped at once with SIGKILL to every member, and fails with exit code 137 and the `memory limit` diagnostic. The pool log names the run, the footprint and the limit.

An attempt without `--memory-max` is still stopped if it grows past the Mac's physical memory. A task that large is a runaway: on a Mac it fills swap, and then the disk. A descendant that calls `setsid` stays in both the watchdog and the CPU accounting from v0.5.2, unless its parent exits before the first sample sees it. So does a daemon the task starts, as in a Linux cgroup: while the task lives its memory counts, and the watchdog's SIGKILL stops it with the rest.

## Inspect contention and failures

On a delegated pool, `resources` describes the worker subtree and `tasks[].resources` describes one attempt. Compare counter deltas over the same interval.

- `cpu_usage_us` is cumulative CPU time. `throttle` reports periods, throttled periods and cumulative throttled microseconds. `cpu_constraints` lists visible finite surrounding quotas. Their counters can include unrelated sibling processes.
- `cpu_pressure`, `memory_pressure` and `io_pressure` report [PSI](https://docs.kernel.org/accounting/psi.html) stall time for at least one task. `some_avg10_pct` is the kernel's 10-second average and `some_total_us` is cumulative. These percentages cannot be converted to thread counts.
- `memory_bytes`, `memory_high_bytes` and `memory_events` expose current use, a finite high threshold and events such as reclaim and OOM kills when available. The top-level `memory_pressure` boolean describes the separate [admission guard](DESIGN.md#memory-pressure).

Optional counters may be missing when a controller is unavailable or an attempt finishes during inspection. Use `serve --trace` for a timeline. Trace events use Unix milliseconds and omit command arguments and environment values.

- `recv` identifies the run and reports when the request finished decoding (`received_ms`), decoding time (`read_us`) and delay entering the event loop (`post_us`).
- `start` includes `launch_us`. Match it to `exit` by run, index and try. Trace keys keep their old names (`job=`, `label=`).
- `miss` reports the consecutive count and reason. `fallback` marks entry into estimated charging.
- `exit` separates measured CPU (`cpu_us`) from fairness service with a one-millisecond minimum (`service_us`). `drain_us` measures cleanup after the root exits and `exit_post_us` measures the delay returning the event to the loop.
