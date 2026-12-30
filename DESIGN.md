# What a token means

A token is permission to launch one more command against a soft CPU budget. A live task has a separate record for its parent, timeout, attempt number and cleanup. The record survives periods when the task costs zero CPU.

## One changing run

Suppose a machine has ten logical CPUs and a pool budget of eight. Four single-threaded tests keep running. A build arrives. These are illustrative values after each reading settles. Host idle is the ten CPUs less everything running on them, Ripsaw or not.

| Phase | Build charge | Test charge | Balance | Host idle | Available | May another command start? |
| --- | ---: | ---: | ---: | ---: | ---: | --- |
| Launch | 1 | 4 | +3 | 5 | +3 | Yes |
| Six busy compiler children | 6 | 4 | −2 | 0 | −2 | No |
| Two children finish | 4 | 4 | 0 | 2 | 0 | No |
| Three more finish | 1 | 4 | +3 | 5 | +3 | Yes |
| A program outside Ripsaw takes 4.5 CPUs | 1 | 4 | +3 | 0.5 | +0.5 | No, held by host idle |
| It exits, parent waits for I/O | 0 | 4 | +4 | 6 | +4 | Yes |
| Parent exits | 0 | 4 | +4 | 6 | +4 | Yes |

The last row is important. A sleeping parent that already returned everything has nothing left to refund. A counter incremented on every exit would create capacity out of thin air.

## Two clocks

**Dispatch happens on events.** A submission creates a cursor. Each start advances one index or takes a retry from the tail. The pool records the attempt before spawning it. A start failure, exit or cancellation removes the attempt once. Refill happens in the same loop. Between two readings a CPU can finish many short tasks.

**Measurement happens on a timer.** The session meter totals CPU time across processes, including reaped children. On macOS a task's processes are its command and everything below it by parent links, every process in its session, and every process once found that way that has not exited since (see [which processes are a task's](#which-processes-are-a-tasks)). A delegated Linux pool reads the attempt's cumulative `cpu.stat` instead. Both include thread CPU time. Divide the change by elapsed monotonic time to obtain CPU equivalents. A task using 260 ms of CPU time in 100 ms of wall time costs 2.6 tokens. A hundred sleeping threads cost approximately zero.

For each live task, retain two consecutive rates. A new task starts with its start charge in both positions: one, or its job's [learned CPU](#learned-cpu). Ignore a first interval shorter than half a period. Admission uses this calculation.

```text
bill(w)   = pending(w) + filterNoise(sum(measured rates in w))
charge    = max(bill(previous), bill(latest))
balance   = budget - charge
hostIdle  = max(0, min(idle(previous), idle(latest)) - pending)
available = min(balance, hostIdle)       # balance alone if host idle is unread
canStart  = (available >= 1 or (live == 0 and balance >= 1)) and live < maxLive and eligible(run)
```

Each measured rate is rounded to millionths of a CPU before summing. This keeps dispatch independent of map iteration order. A measured sum below 0.01 counts as zero to accommodate timer noise. Unmeasured starts are added separately so issuing one permit always costs exactly its start charge, at least one token. The maximum applies **after summation**. If A stops using three CPUs exactly when B starts using three, taking the individual maxima would incorrectly charge six. Removing a finished task from both sums releases its charge immediately. CPU time already spent still counts toward fairness.

## What holds a start

1. Available CPU must cover one launch. A negative balance blocks all new launches. No timeout, project weight or priority overrides this. See [host idle](#host-idle) for the second term.
2. A separate ceiling bounds live commands, including sleepers. Critical macOS pressure or high Linux memory stalls stop additional starts while a task is live. The pool can still start one task when empty.
3. A run can impose a lower concurrency limit. A new batch gets one trial start. If either of a task’s last two rates exceeds 1.1 CPUs, its batch can have only one unmeasured launch at once. Two consecutive rates at or below this threshold restore normal dispatch once all peers have also settled. No previous peak reserves CPUs for a future task; a job's [learned CPU](#learned-cpu) only prices its unmeasured start.
4. With automatic disk pacing enabled, repeated pressure can delay another start under a job with a matching live contributor. A solo measurement is exempt.
5. A run with `--memory-need` or `--disk-need` waits until its need fits in free memory, or free space on its working directory's filesystem, beyond what running tasks with a need set aside. An empty pool always starts one memory need, and a disk need that fits without the default margin; a reserve set with `set --disk-reserve` holds even then. A memory need is learned from the job's recent tasks once five have exited 0 ([learned memory needs](#learned-memory-needs)). See [memory need](PLATFORMS.md#memory-need) and [disk need](PLATFORMS.md#disk-need). A filesystem below the reserve (5 GB with the default) only draws a `Low disk` warning, whatever the runs declare; it holds nothing ([disk need](PLATFORMS.md#disk-need)).
6. A run submitted with `--after` waits until each named run has exited. See [runs after other runs](#runs-after-other-runs).
7. Among eligible projects compare recent CPU seconds divided by weight. The history has a two-second half-life. Provisional launches count for one sampling period until reconciled. Within a project compare runs by recent CPU time. A project cannot erase its service by resubmitting work while others wait. A project's weight is its standing weight from `set --project`, else its batch's `run --weight` clamped to `set --max-weight` (default 4). See [project weights](#project-weights).

### Host idle

The balance only knows Ripsaw's own tasks. On pop, status showed +4.8 available on a host at 100% busy, because programs outside Ripsaw used 5.5 CPUs. On burst, tasks measured 98 CPUs on 96. A start there only adds a runnable thread to a full run queue. So available is capped by the host's idle CPUs, and admission uses that same number.

The host counters are read on the same timer as the tasks, over the same interval: idle plus iowait on Linux, idle ticks on macOS. Like the charge, the term keeps two readings and takes the more cautious, here the lower. One quiet interval cannot open admission, and a rise in outside load closes it at once. A launch no reading has seen yet costs its start charge in idle CPUs, as it does in the charge. Otherwise a fast refill could start many tasks on one stale reading.

Taking the minimum never counts Ripsaw's work twice: Ripsaw's work lowers both terms, and only the smaller one applies. Using host load as an extra debit on top of the charge would count it twice.

- An unreadable interval drops the term until the next valid reading. Admission then uses the balance alone, as before.
- An empty pool may start one task whenever its balance allows, whatever the host term says. Load outside Ripsaw can slow a pool to one task at a time but never stop it. The memory guard's single start from an empty pool is the precedent.
- `serve --host-idle=false` turns the term off. The test suite uses it so that admission tests do not depend on the test host's load.

`status --json` and the watch overview publish `available`, `charge` (budget minus balance), `host_idle` (the term above) and `cpu_limit`, which names the term holding starts: `budget` or `host idle`. `balance` keeps its meaning. A run held for this reason still reports `held: "cpu"`. Text status shows `cpu (budget)` or `cpu (host idle)`.

### Independent submissions with a shared limit

A build can invoke several compilers from separate processes. Each submission has its own run ID, so `--max 1` on each call still lets those compilers overlap. Use `--max-job 1` when they share a resource. The smallest positive limit among outstanding submissions and the job's standing limit from `set --job` applies to every task with that exact job, including clients that supplied no limit. An unrelated job can start while this one waits.

A tighter request leaves existing tasks running. The pool checks the live count before each launch and reports `job limit` while it is full (`held` in JSON keeps the old value `label limit`). Completion releases a place. A cancelled request drops its limit when its last live task exits. Queued cancellations take effect immediately. A standing limit stays until `set --job L --max-job none` removes it. It used to live only on the outstanding submissions, so a cancelled run took it along and the next batch of 56 memory-heavy tasks started at once. These checks leave CPU accounting unchanged.

## Disk I/O

A command may exercise a device at full speed. The pool makes no predictions
about an unseen job. Only `--disk auto` can delay launches; it is the default
for shared pools, because two disk jams on 2026-12-16 happened on pools that
only observed. `observe` reports the same observations without affecting
admission. There
is no disk reservation, capacity floor or fixed transfer-rate limit.

**Measurement.** While tasks are live the pool requests a reading roughly
every half second, using its existing clock. A longer CPU sampling period
can extend this interval. At most one storage read is in flight. The process
scan supplies macOS task counters. Device and delegated group reads run off
the event loop. Missing readings, changed identities, reset counters, slow
scans and gaps invalidate the corresponding evidence.

| Platform | Evidence for a matching task |
| --- | --- |
| macOS | On a single active device, the mean elapsed time per completed read or write reaches 5 ms and the sum of those operation times covers at least twice the sample interval. In that direction, continuously observed live tasks under the same job account for at least 20% of device bytes and at least 512 KB/s over roughly two seconds. Each contributor must also have new traffic in the latest interval. |
| Linux with delegated cgroups | Host `full` I/O stalls occupy at least 10% of the interval. Per-attempt `some` stalls also reach 10%, with at least 256 KB of new reads or writes. The first high host reading establishes the group baseline. |

These thresholds are pilot choices. Completed operation timings can overlap
or cross sample boundaries. Device traffic and task bytes can differ due to
caching and delayed writes. Linux stalls can span multiple devices. Matching
traffic identifies a participant without proving which process caused a stall.
The [platform notes](PLATFORMS.md#disk-policy) cover the available signals.

**Admission.** The same live attempt must match twice in a row in the same
direction. Further starts with its exact job can wait, including later
members of an ordinary batch. Other jobs remain eligible. One trial per
affected job is allowed every second under continuing pressure. A new high
reading cannot postpone that deadline. Only a start spends the trial.
CPU, live, run, memory, job and solo checks still apply. Tasks already
running keep their full speed and may start their own children. Multiple
unrelated jobs and a single busy command can still overload a device.

**Recovery.** A lower or missing reading or the last matching task's exit
reopens that job. Stale evidence expires after 1,250 ms even if the reader
hangs. The event loop checks deadlines on dispatch and the existing CPU tick.
No status query is needed. Neither a job's history nor an idle pool retains
a disk charge.

**Visibility.** `status --json` reports the mode, sensor, sample duration,
thresholds and measured contributors. A run reports `held: "disk I/O"` only
when this is the reason its next worker cannot start. `disk_wait_ms` measures
the current hold. A trial can start a new hold for later workers. The first
hold sends a notice to the caller. `serve --trace` records holds and releases.
See [the runner guide](RUNNERS.md#inspect-a-wait-from-another-terminal).

## Memory pressure

The pool reads memory pressure before its first dispatch and at each sampling tick. This read is independent of process enumeration. A missing CPU sample cannot hide a critical memory reading.

| OS observation | Ordinary starts | Extra automatic slots |
| --- | --- | --- |
| macOS normal (1), or Linux memory PSI `some avg10` below 10% | Allowed | Require confirmed sleepers |
| macOS warning (2), or Linux PSI of at least 10% with no reclaim and at least 10% of memory available | Allowed | Closed |
| macOS critical (4), or Linux PSI of at least 10% with reclaim, swap, less than 10% available or an unreadable supply | One start from an empty pool | Closed |
| Unavailable or invalid reading | Retain the previous guard, if any | Closed |

Linux memory PSI also counts stalls in direct compaction, which free nothing and swap nothing. On Linux the pool therefore reads `/proc/meminfo` and `/proc/vmstat` with each PSI sample. Reclaim means page scanning (`pgscan_direct`, `pgscan_kswapd`) plus swap (`pswpin`, `pswpout`) at 1,000 pages per second or more, measured over windows of at least one second. A few pages of background scanning are routine and do not count. Until the first window completes, the supply is unknown and a high PSI reading holds as before. `status --json` adds `reclaiming` and `available_pct` to `memory` on Linux.

[Apple's pressure levels](https://github.com/apple-oss-distributions/xnu/blob/main/bsd/sys/event_private.h#L301-L303) are distinct states. The [Linux pressure metric](https://docs.kernel.org/accounting/psi.html) measures the percentage of time some work is stalled. The 10% threshold is a Ripsaw policy. Neither reading estimates what a future task will allocate.

Under critical or high pressure, existing tasks continue. A lower valid reading lets ordinary starts resume on the same tick. A missing reading alone cannot reopen the queue after a high reading. If the sensor is unavailable from startup, ordinary starts remain possible under the usual CPU and live limits. The extra slots always need confirmed normal pressure.

On macOS `run --memory-max` is enforced by the pool itself, because there are no cgroups: each sample it sums the physical footprint of an attempt's session and kills the whole session over the limit (exit 137, error `memory limit`). Without `--memory-max` the limit is the Mac's physical memory. See [the macOS watchdog](PLATFORMS.md#macos-memory-watchdog).

On delegated Linux a task can die for memory in two ways, and the pool tells them apart from the attempt's [`memory.events`](https://docs.kernel.org/admin-guide/cgroup-v2.html#memory-interface-files) before it removes the group. Both counters there are hierarchical: `oom` counts the times this group, or one below it, reached its own `memory.max`, and `oom_kill` counts its processes killed by any OOM killer. A failed attempt with an `oom_kill` and its own `oom` passed its `--memory-max`: error `memory limit`. One with an `oom_kill` but no `oom` of its own was taken because memory ran out above it: `pool out of memory` if the local `oom` count of the pool's cgroup (such as `ripsaw.service`) rose during the attempt, else `host out of memory` (the host, or a group above the pool). Its own limit is the task's failure. The other two are the failure the memory gates exist to prevent, so they also hold new work for a minute.

New work also waits for a minute after the pool's cgroup records a local `oom`, or on a pool without a cgroup after the host's `oom_kill` count in `/proc/vmstat` rises. While it holds, `memory.cause` is `out-of-memory kill` and `memory.oom_scope` is `pool` or `host`; text status shows `(pool out of memory)` or `(host out of memory)`.

`status --json` reports the latest state, source, measured value when available and guard threshold in `memory`. `memory_state_ms` measures how long that state has persisted. The existing `memory_pressure` boolean reports whether the guard against increasing concurrency is active. It can stay true through a missing reading. A waiting run reports `memory pressure`, `memory warning` or `memory reading unavailable` when the corresponding check prevents a start. `serve --trace` reports changes of state.

## Solo admission

A solo request is a barrier for new starts. The oldest outstanding solo run takes the barrier after any interlude and ordinary turns left by a previous solo. If any live task belongs to another run, nothing starts. At zero outside tasks, only the owner can launch. The usual budget, measurement, memory and concurrency checks still apply. CPU accounting alone cannot provide this guarantee because an idle task can wake at any time.

Keep ownership through retries, cancellation and timeout until the owner's last running attempt exits. A cancelled request with no live tasks releases immediately. A solo that ran snapshots the waiting ordinary runs on release. Each receives one turn before the next solo takes ownership in arrival order. New arrivals cannot extend this set. Starting one attempt or cancelling a waiting run removes its entry. Retries and the rest of a batch get no additional turns in that interval. When no solo is pending, normal scheduling continues and starts still discharge turns.

### Interludes between solos

On pup on 2026-12-19, Emdb's host-wide disk-timing solos ran back to back all day. The host was 86% idle over 24 hours, 91–97% idle in many hours, while Rig and Trig work waited 26 run-hours: between two solos each waiting run got one start, so a batch got one task per solo. Per-run turns alone bound the wait for the next start, not the share of the host.

When a host-wide solo that ran releases the pool while an ordinary run could use the time, an interlude opens. Ordinary runs start under the usual rules, more than once each, and no solo may take the barrier. The interlude lasts `max(30 s, run × gap / (1 − gap))`, where run is the solo's time from its first start to its release and gap is `set --solo-gap` (default 25%, at most 90%), so ordinary work gets at least that share of wall time under back-to-back solos. It ends early once no ordinary run could use the time, since holding a solo then idles the host for nobody.

An ordinary run could use the time when it could start now, or is held only until the pool's running tasks are read or exit: `cpu`, `live limit`, `measuring launch`, `incomplete CPU reading`, `disk I/O`, or the memory pressure guard on the extra places. A run held by its own limit (`--max`, `--max-job`), its memory or disk need (`memory need`, `memory turn`, `disk space`, `disk turn`) or `--after` cannot: in the v0.5.0 review a 3-hour solo released while the only ordinary run waited for disk space it would never get, and the next solo waited out an hour's interlude on an empty pool, the v0.4.11 freeze again; with a `--max 1` run waiting instead, one task ran for that hour while three CPUs sat idle. `TestNoIdleWithWorkWaiting` runs every pair of these kinds of run, arriving before and after the release, with and without a gap, and checks that the pool is never empty while a run could start on its own and that an interlude never holds the solo with a CPU free and no ordinary run able to use it. It opens whether or not another solo is queued yet: a loop of solo submissions sends the next one just after the release. The pool has no clock, so the release only marks the interlude, and the next dispatch, on the same event, sets its end from that dispatch's time. The loop dispatches on every tick, so the end releases the solo within a sample period with no event needed.

The turns snapshotted at the release stay a floor: once the interlude ends, a run that could not start during it (held by a job limit, say) still holds the next solo with `waiting for ordinary runs` (JSON `held` says `waiting for ordinary jobs`), and a turn held for disk space still lapses once no task runs, since nothing in the pool can free that space (v0.4.11). A partitioned solo opens no interlude: other work kept running beside it. `set --solo-gap 0` ends an open interlude and leaves only the turns. The interlude (`pending`, the solo's first start and the end) travels in the handover state; `--solo-gap` is kept in `state.json`.

The next solo reports `held: "interlude"`, status and the watch feed show `solo.state: "waiting"` with `solo.interlude_ms` (a v0.4.11 app drops the feed on a phase it does not know, and a v0.4.11 `status` calls any unknown phase active; v0.5 clients read the interlude from `interlude_ms`), and the text reads `SOLO job N (NAME) waits for the interlude (2m14s left) so other work can run.` Waiting clients get that line as a notice, and another when the solo starts draining. The tests are `TestInterlude*`, `TestNoIdleWithWorkWaiting`, `TestSoloGapZero`, `TestPartitionedSoloNoInterlude`, `TestSoloInterlude` and `TestInterludeOnTheWire`.

With a second solo pending, status shows `waiting` and `ordinary_turns` until those turns clear. CPU, job, concurrency and pressure rules apply to each start. The last turn begins the drain. A running attempt, including a sleeping one, can still delay that drain indefinitely. No process is suspended or restarted. A nested request for solo access is rejected because it would have to wait for its own outer command.

A solo that must drain says so at submission, in one line on stderr: how many tasks it waits for, the oldest one's job, run, age and `-t` limit, and the longest it may wait, the largest of `limit − age` over those tasks. A task without a limit removes the bound, and the line names its run (the oldest, if several). The line is computed when the request arrives and is not repeated; `solo.wait` in status keeps it current, with `oldest_label`, `oldest_timeout_ms`, `wait_up_to_ms`, `no_limit_tasks` and `no_limit_job`. A solo queued behind another says whom it waits behind instead. The bound ignores the half-second kill grace and any later turns.

### Partitioned solo

On pup (22 CPUs) on 2026-12-16, a solo timing run three times waited behind one long task from another project, once for more than 87 minutes. The host sat idle throughout: once a solo takes the barrier, nothing else may start. A timing run usually needs a few quiet CPUs, not the host.

`run --solo --on LIST` on Linux reserves LIST instead. The client pins the solo's own tasks there, as for any `--on`. While the solo holds the barrier:

- **Other runs keep starting.** The server launches each through `ripsaw _exec-away REST`, which sets the remaining CPUs as its affinity before exec, so the command and every child begin outside LIST. `Next` marks such a task away at once.
- **Running tasks move rather than drain.** The server lists each other task's processes fresh (the attempt's cgroup subtree, or every process in its session from `/proc`) and removes LIST from every thread's mask with `sched_setaffinity`, recording what it removed. A task is verified away when a later pass over a fresh list finds nothing left to move: any thread created after that inherits the narrowed mask. Up to three passes run at once, unverified tasks retry on each tick, and every task is rechecked once a second, in case a program reset its own affinity.
- **The solo drains only what cannot move:** a task whose own `--on` overlaps LIST, a thread allowed only CPUs in LIST, or a thread the kernel refuses to change (for example a setuid child). A run whose own `--on` overlaps LIST waits with `solo run N` (`solo job N` in JSON `held`), as for a host-wide solo. One pinned elsewhere is untouched.
- **The budget splits.** The owner spends `min(|LIST|, budget)`; everyone else the remainder, each side with its own charge windows and its own one-task valve. Host idle on LIST is at most what the owner leaves unused, `|LIST| − owner charge`, so the others' host term subtracts that. Other runs also leave `min(|LIST|, budget)` live places for the owner. Pool-wide `balance`, `available` and `host_idle` keep their meaning; `cpu_limit` names the others' side; `solo.others_budget` gives their budget.

When the solo ends the server gives the reserved CPUs back: each recorded thread gets what was removed, and a thread born during the reservation whose mask is exactly the pool's CPUs less LIST gets LIST back. Any other mask was the program's own choice and is left alone. Only ordinary runs held by the partition (pinned onto LIST) get turns before the next solo.

Status, the watch feed and the notices name the CPUs: `solo.cpus`, `others_cpus` and `moved_tasks`, and `draining` counts only tasks that cannot move. `serve --trace` records `reserve`, `pin-away`, `pin-failed` and `release`.

Limits. macOS cannot pin threads, so a solo with `--on` keeps the whole pool there; status gives `requested_cpus` and `host_wide: "needs Linux"` and the notices say `on all CPUs`. A list covering every pool CPU is host-wide too, and a list outside the pool's own affinity is an error at submission. A process that leaves its session in Linux session accounting escapes the move, as it escapes metering. Other programs, interrupts, SMT siblings and shared caches still reach the reserved CPUs. One partitioned solo holds the barrier at a time, even if a second asks for disjoint CPUs. The Lean model covers the host-wide solo only.

## Runs after other runs

`run --after ID` queues a run that may not start until run ID has no work and no live attempts, retries included. The pool holds it with `after run N` (`after job N` in JSON `held`), naming the oldest prerequisite still outstanding, and status lists them in `jobs[].after`. Release is an exit, not a success: a failed or cancelled prerequisite still releases its dependants. The connected client prints how each prerequisite ended, and a detached run's `result.json` lists them under `after` with `outcome` and `code`.

At submission an ID above the pool's run sequence is an error. A lower ID with no outstanding run has finished and is not waited for; the client hears how it ended while the pool still remembers it (the last 4,096 runs). IDs repeat after a restart, but not after an update handoff. A solo waiting for a prerequisite does not take the barrier, since that would hold back the very run it waits for. It takes its place in the solo queue once released. A run still held by a prerequisite gets no ordinary turn after a solo. An old pool refuses `--after` as an unknown operation rather than ignoring it.

## Live changes

Automatic sizing uses the smaller of the logical CPU count and Go's parallelism setting. Linux also applies affinity, effective CPU sets and every visible cgroup v2 quota. For positive quota Q and period P in microseconds, the token ceiling is `1 + (Q - 1) / P` using integer division. A 1.5 CPU quota allows a second serial task to use the remaining half CPU. The kernel enforces bandwidth. The [Lean proof](lean/Ripsaw/Capacity.lean) checks the rounding rule and independence from ancestor order.

The pool checks these inputs at startup and roughly once a second on the existing timer. An incomplete read cannot raise a previously established budget. The next successful scan can raise it. An explicit `--cpus` fixes the soft budget until `set --cpus auto` or pool shutdown. [Platform details](PLATFORMS.md) describe independent worker limits.

The same event loop serializes submissions, completions, readings and settings. Each settings request carries only the supplied keys. The pool validates the whole change before applying it. A new CPU budget changes the balance immediately, using the same two readings. A new sample period updates outstanding provisional charges so that reconciling them cannot add or lose service. An explicit live limit stays fixed when the budget changes. An automatic limit follows the new budget.

### One run's limits and its waiting tasks

`set --run ID --max N` and `set --job L --max-job N` change limits of outstanding submissions on the event loop, between dispatches. The live check before each launch already reads the current value, so a raise takes effect on the next dispatch and a cut only holds new starts. `set --run ID --memory-need SIZE` replaces the run's declared need the same way, refused above its `--memory-max`, and `SIZE!` pins it; the pool chooses the first run held for memory again at once, so the next dispatch judges every run by the new need without waiting for a reading. The running tasks' reservation follows the new need. Unpinned, it gives way to the job's learned need, and the reply says so. `set --job` records a standing limit for the job, kept in the handover state and in `state.json`, so a reboot or crash does not drop it, and keeping an idle pool from exiting, and replaces `--max-job` on all outstanding submissions with it, so it can raise a limit. The effective limit is the smallest positive one among the standing limit and outstanding submissions. `none` removes the standing limit and the submissions' values. A job with no outstanding submission is accepted, and the reply says so. `cancel --waiting` sets the run's cursor to its end, drops queued retries and suppresses later ones, and counts those inputs in `Dropped`. A start already made stays made, and an exit already queued is handled afterwards. A run with no running task ends at once. Its result is 130 with `cancelled: D done, F failed, C cancelled`, or 1 if a running task failed.

`set --run ID --last K` hands the rest of a run to another host. On the event loop it lowers the run's count to K − `--index-base`, so the cursor starts no task with `RIPSAW_INDEX` above K; a lower count than the cursor has reached keeps the cursor, since a start already made stays made. Tasks above K that started carry on, and their retries with them. The waiting tasks it leaves out are counted as handed off (`handed_off` in status and history), not cancelled, so the run ends with exit 0 if what it kept succeeded. `RIPSAW_COUNT` stays the run's `--count-total`. The reply gives the exact flags for the rest, `--index-base S -n M --count-total N` where S is K or the highest task already started, whichever is larger. K below the run's `--index-base` is refused, and a cancelled run or one with nothing above K changes nothing and says so. A run waiting on it with `--after` starts when the tasks here end, which says nothing about the tasks handed off; the reply says so, and a stage that needs them all must wait for the other host's run too. An older pool refuses the request as an unknown operation. The test is `TestSetLast`.

### Exit codes that succeed

`run --ok-exit 1,2,134` lists codes that count as success for that run. A task that exits with one is done, not failed: it counts in `done`, a batch with nothing else failing exits 0, `-r` does not retry it, history records the run as succeeded, and its peak teaches learned memory like any clean exit. The pool still records the task's own code: history's `ok_exits` maps each such code to how many tasks exited with it, and a single task's client still exits with it, so a caller that tests `$?` sees what the command said. Only the command's own exit counts: a code the pool produced (124 for `-t`, 130 for a cancel, 125 for a failed cleanup or an unreadable exit status, a memory kill) stays a failure even if listed. So does 137 when the pool saw an out-of-memory kill, of its cgroup or the host, since the attempt started: that SIGKILL may be the kernel's. macOS counts no such kills, so there a listed 137 from outside Ripsaw counts as ok. "Single task" means submitted as one: a run with `-n 1` and no `--index-base` or `--count-total`. A one-task slice or fan-out chunk, or a batch that `set --last` cut to one task, is a batch, so its ok codes exit 0 and a fan-out counts the chunk as succeeded (`TestOkExit`). Codes run from 1 to 255; 0 always succeeds. An older pool refuses the run as an unknown operation. The test is `TestOkExit`.

### Idle exit across restarts

`set --idle D` is kept in `state.json` beside the socket. A pool that `ripsaw run` starts on demand exits after that idle time (1 minute if never set); an explicit `serve --idle`, as in the systemd unit, wins. With no pool, `status` says `No pool running; the next ripsaw run starts one.` and exits 0, and `status --json` prints `{"running": false, "client_version": …}`; a pool's own status carries `"running": true`. `hosts` shows such a host as idle with all its CPUs available, and the Mac app shows a calm idle state, not an error. The tests are `TestIdleKept` and `TestStatusWithoutPool`.

### Project weights

On burst on 2026-12-19, Emdb submitted `--weight 60` against Rig's 1, and Emdb runs kept taking the first-in-line memory spot. A project's weight changed only when it had nothing outstanding, so the one lever was capping Emdb's runs by hand, which freed nothing until its running tasks ended (11–90 minutes).

A submitted weight is clamped to `set --max-weight` (default 4). `set --project P --weight N` records a standing weight that beats any request, applies at once to outstanding runs, and on delegated Linux writes the project cgroup's `cpu.weight` for running attempts. `none` returns the project to its batch's clamped request. Raising or lowering `--max-weight` re-clamps every project without a standing weight. Any change rescales the project's recent service by `new / old`, as a new batch does, so its service per weight, and so its place in line, is unchanged at that instant: it neither jumps ahead nor stalls. Later service accrues per the new weight, so with the two-second half-life the next starts follow it within a few samples, and so does the first run held for memory, which is chosen again at once. Standing weights and the limit are kept in `state.json` beside the socket and in the handover state. A handover applies the limit at once to projects with runs outstanding: one from v0.4.11, which had no limit, would otherwise keep a submitted 60 until it drained, and Emdb never drains. Status names each run's `requested_weight` when it is not in force, `project_weights` and `max_weight`, and a `Project weights` line. The tests are `TestProjectWeightLiveChange`, `TestRestoreAppliesMaxWeight`, `TestSubmittedWeightClamped`, `TestStandingWeightBeatsSubmitted`, `TestWeightsPersist`, `TestMemoryTurnFollowsWeight` and `TestProjectWeightSettings`.

## Learned memory needs

On burst on 2026-12-19, tasks used 35–60% of their reservations, and reservations, not CPU, limited the host: free minus reserved memory was 1–5 GB in almost every snapshot while 16–62 CPUs sat idle. emdb:check declared 1 GB per task and its largest task used 0.18 GB; rig:unit declared 4 GB for 20 ms runs. A need was the declared value raised to the largest use any task of the run reached, so it never came down, one outlier raised every later task, and nothing carried across rig's one-task runs.

Each task's peak is the largest memory reading over its life, at most `--memory-max`, raised at exit by the kernel's largest resident set (`ru_maxrss`), which also covers a task too short to sample. It joins the run's own window of the 200 most recent peaks, for history. If the task exited 0 in a run not cancelled, it also joins its job's window, shared by every run with that job, with the `--memory-max` it ran under. A failure, or a task stopped by `-t`, a cancel or its memory limit, stopped short of what the work uses: in the v0.5.0 review five fast failures turned a declared 8 GB into 64 MB, and a run killed at `--memory-max 1G` and resubmitted with `--memory-need 12G --memory-max 16G` learned 1.25 GB, so a 64 GB host started all 16 tasks offered. A run learns only from peaks taken under a hard limit at least as large as its own, none counting as the largest, so a peak held down by a smaller limit never undercuts its declared need or its cap. It also learns only from runs that declared at least its own `--memory-need`: in the second review, five 40 MB tasks of a job turned a retry declaring 12 GB into 64 MB. Runs that declare the same need, as a batch's do, learn from each other. A task handed over by a pool that saved no peak teaches nothing. Once a run has five peaks it may learn from, a task of a run with a need (declared, or from `--memory-max`) needs their p90 (nearest rank) × 1.25, rounded up to 64 MB, at least 64 MB, and at most `--memory-max`. A declared need is the starting point only; `--memory-need N!` pins it. A p90 over a window ignores an outlier and relearns a workload that changes. Admission still counts a running task's reservation as need minus use, so a task past its need reserves nothing more, and its hard limit and the pressure guard remain the safety nets. A run with neither option is still never held: a learned need for every command would put all work behind the memory turn.

The pool keeps the 1,024 most recently used jobs in `state.json` beside its socket, written off the loop at most every ten seconds while tasks teach it something, after a setting changes, and at exit, and in the handover state. A job an outstanding run learns into is never the one dropped. Each write goes to a temporary file that is synced, renamed over `state.json`, and the directory synced, so a power loss leaves the old file or the new one. An unreadable file means the defaults; an invalid value (a weight or a peak out of range, a value of the wrong type) loses only that value, and the file is moved to `state.json.bad` with one line on the pool's stderr, before the pool writes a good one. Peaks saved without their limits, by a v0.5.0 build before the review, learned from failures too and are dropped. Status gives `memory_need_source` (`learned`, `declared`, `pinned` or `cap`), `memory_p90_bytes` and `memory_samples` (the peaks the run may learn from), and a `Memory needs` line. History records `memory_peak` and `memory_p90` per run. In the burst mix, a learned 256 MB need admits about four times as many emdb:check tasks into the same memory as the declared 1 GB (`TestLearnedNeedAdmitsBurstMix`). The other tests are `TestLearnedNeed*`, `TestProfileInUseNotEvicted`, `TestPinnedNeedStays`, `TestLearnedMemoryNeed` and `TestStandingFile*`.

Twice on 2026-12-21, pup's memory queue sat behind one reservation while CPUs were idle: emdb:soak was pinned at `3G!` while its learned p90 was 0.9 GB, and status named no culprit. While any run is held for `memory need` or `memory turn`, status now carries `memory_turn`: the run at the front (the first held for memory, whom the others wait behind, or else the first in fair order whose own need does not fit), its need and source, and `fits_bytes`, the largest need that fits now beside every reservation and the margin. If the front run is itself held by something else, such as disk space for a run with both needs (it keeps its memory turn, see [disk need](PLATFORMS.md#disk-need)), `memory_turn.held` says so and the line reads `itself held by disk space`. The text adds a `Memory turn` line and a `Set aside` line by job: what its running tasks may still grow into, which sums to `memory_reserved_bytes`, of running tasks × need, the source, and beside a pinned or declared need the learned p90. Each run gets `memory_set_aside_bytes`. These lines and `Memory needs`, which on pup listed 90 per-case jobs, show five entries, then `+N more`. The watch feed sends `memory_turn` (capability `memory_turn`), and the Mac app's Memory panel shows `Waiting: emdb:soak needs 3.0 GB (pinned)`. The tests are `TestMemoryFront`, `TestOverviewMemoryTurn`, `TestStatusTextHolds` and `TestMemoryNeed`.

### Pooled reservations

On 2026-12-21 burst had 39 emdb:model tasks live with 143 GB of needs, 66 GB in use and 78 GB set aside, while 56 of 96 CPUs sat idle. Much of that was real: the tasks climb for minutes and peak near the end, so counting on them to peak at different times would run the host out of memory. But p90 × 1.25 for every task is more than the tasks reach together, even if all peak at once.

So a run with 50 peaks it may learn from (`poolSamples`), 20 of them its own from clean tasks (`poolOwn`), has its tasks reserved for as a group (`internal/pool/pooled.go`). Each task counts its expected growth: the mean of the peaks on record at least as large as its own so far, less its use. The host then adds one allowance: three standard deviations of the sum, with a correlation of 0.15 between tasks, since one batch's inputs tend to be large together. The run's own newest 20 peaks are also judged alone, and the larger expectation counts. The total is at most what the needs themselves set aside, so admission is never stricter than before. Pinned, declared and cap needs, a one-task run, and a task past every peak on record reserve their whole gap. Nothing is pooled while the pressure guard holds, or for 10 minutes after; the rest survives an update and an empty pool. `memory_reserved_bytes`, `fits_bytes` and the `Set aside` line show the pooled figure, shared out by each run's own gaps.

`TestPooledReplay` replays the real peaks of 12 job classes from pup and burst (`testdata/peaks.json`) through the pool, in 10 orders and two shapes of growth: each task climbs to its peak and holds it, jobs learn only from tasks that have ended, and any run past the host's memory fails the test. The mean speed is 1.09. A simple cut of the 25% allowance was as fast in simulation but overran by 8%. Pooling from 20 peaks overran by up to 27%: one job's first 20 tasks were light and the rest nearly twice as large. The v0.5.4 review found a batch of mostly heavy tasks, on a record with few of them, using 132% of the host before one had ended; hence a run's own 20. `TestPooledHeavyBatch` keeps such batches within the host, or within what the needs alone would have used. A batch can still change after its first tasks, and then neither rule holds: with 100 light tasks and then heavy ones, needs alone reach up to 191%. `--memory-max` and the pressure guard remain the safety nets, and `--memory-need N!` opts a run out.

### Passing the memory queue

Work with a need waits behind the first run held for memory, so small tasks cannot starve a large one. That also held Rig's unit tests, which take seconds and little memory, behind a run that could not start whatever they did. Now a job may pass the front run when all of these hold:

- its own need fits now, and the p90 run time of its recent clean tasks is at most 30 s (`passWall`, from five tasks);
- the front run could not start even with every task that passed gone;
- the needs of all that pass fit in the memory the front run would leave spare once the other tasks exit. So even a task that turns out slow, as 1-2% of Rig's do, does not hold it then;
- passing began less than 30 s ago. After that none pass until all that did have ended and a new reading has judged the front run without them.

The last two came from the review, where an exit between readings read as no memory freed, so each one admitted another quick task and the front run never started. The front run also keeps its turn while tasks that passed it run, for up to a minute in case one hangs, and starts first in an empty pool. Whether a run would ever fit is judged as before. So one that needs nearly all of the host can still look too large while others run, if memory goes that their readings miss. Allowing for that memory was tried and dropped: runs just too large for the host then drained the pool for nothing, and cost the others up to 37% of their work (third review).

Run times are learned from every clean task, however short, and kept with the CPU averages (`cpu[].walls` in `state.json`); which tasks passed survives an update. The tests are `TestPassMemoryQueue`, `TestPassNeverStarves`, `TestPassSlowTasksDoNotPileUp`, `TestPassTooLargeRunHoldsNoOne`, `TestPassHungTaskReleasesTurn` and `TestRunTimesPersist`.

## Learned CPU

On 2026-12-21 Rig submitted each `zig build` as its own one-task run. A build uses about 14 of 18 CPUs, but an unmeasured task was charged one CPU, and each new run gets its trial start, so twelve started at once on an 18-CPU Mac and swamped it. The "measuring launch" rule holds a batch to one unmeasured launch; it cannot see across runs.

So each job keeps, beside its memory peaks, the average CPUs of its recent tasks: CPU time over wall time, from the exit's CPU total and the time from start to exit. Only a task that exits 0, in a run not cancelled, that ran at least one sample period, and all of it in this pool (not handed over by an update), teaches. The window is the same 200 tasks, and the figure is their p90 (nearest rank) once five have taught, like memory. An unmeasured task of the job is then charged that figure, at least one CPU and at most the budget (in a partitioned solo, its side's share), in both rate positions, so it costs the same in the charge and in host idle. A charge is no reading: it never marks a task wide.

The figure stays a floor after the task is measured. In the first version the readings replaced it, as they replace a one-token start, so it lasted two readings, about 200 ms. The review simulated builds that spend a second at one CPU before using 14: eight of twelve started in that first second. Now the task of a one-task run is charged `max(measured, learned)` until a reading reaches 80% of the job's learned median or the task has run 30 s (`RampBound`), whichever comes first. The median, not the p90: most tasks average below the p90. While a task of the job is on its floor, another task of the job starts only if the learned figure fits in the CPUs available now (`measuring launch`), whatever its run: the batch rule, across one-task runs. Other jobs may use what is left.

The second review found the first form of this too strict. Every task had a floor at the p90 and held every other task of its job, so a 200-task job of steady 1.5-4 CPU tasks ran 1.3 at once on 18 CPUs, against 7 in v0.5.2. A batch's own tasks already follow its measuring-launch and wide rules, so they get no floor; the hole was one-task runs. Now that job runs exactly as without a learned figure: 35 done in two minutes, at most 8 at once (`TestLearnedCPUVariedTasks`). One-task runs whose figure fits start side by side: on 18 CPUs, six with a learned 3 (`TestLearnedCPUSmallRunsFill`).

Admission is otherwise unchanged: a start still needs one available CPU, so an empty pool always starts one such task. A 14-CPU job on an 18-CPU budget starts one build, since 14 do not fit in the 4 left. Only once it reaches 80% of the median, or after 30 s, may a second start into the 4 CPUs left; that one is on its floor in turn, the balance is −10, and a third waits until the measured charge leaves a CPU free. So two such builds can still run at once (`TestLearnedCPURamp`); `--max-job 1` holds them to one. A batch of builds (`-n 12`) gets no floor: its tasks are charged the learned figure only until their first readings, as a batch's tasks were charged one, so a batch that ramps up can still overshoot; submit such builds as one-task runs or with `--max`. A one-task run of varied tasks whose CPU falls below 80% of the median keeps its floor for its first 30 s. With no learned figure, or one at or below one CPU, a start costs one token as before, so short serial tests keep their refill rate. The figures are kept in `state.json` (`cpu`, least recently used first) and the handover state with the memory peaks; an invalid value is dropped and the file moved aside, as for memory. Status shows `jobs[].cpu_learned` and a `Learned CPU` line for jobs charged more than one CPU, and a pending task reads `starting (13.8)`. A task handed over by an update keeps no floor. The tests are `TestLearnedCPU*` (`TestLearnedCPURamp`, `TestLearnedCPUVariedTasks` and `TestLearnedCPUSmallRunsFill` among them), `TestUnlearnedCPUChargesOne`, `TestStartChargeIsNoReading`, `TestStartChargeWithinSide` and, through the server, `TestLearnedCPU`.

## Placement across hosts

Each pool stays the authority over its own host; there is no central scheduler. `run --host NAME` runs the same `ripsaw run` on that host over ssh, in the same directory if it exists there, else the same path under the remote home, else the host's `root`. `--host auto` asks every reachable, unpaused host for `status --json` in parallel (10 s in all) and ranks those with every `--tag`, no host-wide solo, and memory free beyond reservations for the need, by available CPUs less waiting tasks, plus one for the local host. A host with no running pool counts as idle. If memory alone rules out every host, the run queues on the one with the most to spare rather than failing, so agents do not retry by hand. `-n N --host auto` splits the tasks into chunks of `max(1, N / (hosts × 4))`, two in flight per host, and whichever host finishes asks for the next; `--index-base` and `--count-total` keep `RIPSAW_INDEX` and `RIPSAW_COUNT` global. Each chunk's client writes a marker line to stderr once its pool admits the chunk (the hidden `run --chunk`). A chunk that ends without it counts as never started, with the exceptions below: that host gets no more chunks, and the chunk goes back to the queue for the others, so a host that fails fast (an older ripsaw, a missing directory or env file) cannot swallow the batch. A remote chunk starts in two steps, so that a dropped connection cannot hide a start: its script prints a ready marker, then launches ripsaw only on reading a `go` line on stdin, which the client sends on seeing the marker. EOF instead makes the script exit. The script carries the protocol, so an older ripsaw on the host works. Through v0.5.4 a drop between launch and the admitted marker read as never started, and the chunk ran twice. Now, if ssh exits 255 or is killed, a chunk never sent `go` did not start and goes back to the queue; one sent `go` is lost, with or without the admitted marker. So is one whose client there was killed (exit above 128) after `go` and before the marker. The wait for ready ends after 2 minutes, since an env file may hang or send stderr elsewhere: nothing has started, and another host takes the chunk. Either way that host gets no more chunks. A lost chunk's tasks may have run, so it fails and the summary prints the flags that rerun it, unless the run has `-r N`: then another host takes it, at most N times per chunk. The lost host cancels its run when its sshd sees the connection close, so a rerun can overlap it. Nothing prevents that, since a lock would need the host that cannot be reached; README says to use `-r` there only for tasks that can run twice at once. Local chunks have no connection to lose and start in one step. Marker text is taken out of stderr once each, in order, so a task may print the same text. Pools that report a release before v0.5.0 are left out of fan-outs, and `--max` is refused with one, since each chunk is its own run. Local chunks run under the same stdin watch as remote ones, so `kill -9` of the client ends them too. The remote run follows the ssh connection, so a client that leaves cancels it as it would locally. The job name always travels as `-l` and `--max-job` as `--max-label`, names every version understands, so a v0.5 client places work on a v0.4 host. The tests are in `hosts_test.go`, `place_test.go` and `fanout_test.go`, whose stand-in for ssh breaks the connection at each step.

## Jobserver

`run --jobserver` gives the task a GNU make 4.4 FIFO jobserver whose tokens follow the pool, so three builds share a host instead of each running `-j10`. The attached client serves it and asks the pool every 500 ms for `available`, whether a queued task waits only for a CPU, and how many of its own tasks run. While another task waits for a CPU, it takes back `ceil(1 − available)` tokens; over budget, `ceil(−available)`; otherwise, with its task running, at least one CPU available and no token unused, it adds `max(1, floor(available / 2))`, up to `--jobserver-max − 1` (the build's free job makes the rest). Half, not all, so builds that read the same spare CPUs overshoot less. A build grows only into CPUs nothing queued needs and yields while another task waits, so it can shrink to one job under a stream of queued work; project weights stay meaningful. Its jobs are the task's children, so measured CPU already counts them. The FIFO lives in a private directory and goes with the run, so a killed build leaks no tokens into others. Within the run, a reading that shows none of the client's tasks live empties the FIFO and counts no tokens out, so tokens a killed try held do not starve the retry. GNU make 4.2 and 4.3 abort on a FIFO; when the command is such a make, or the `make` on `PATH` is, the task starts through `ripsaw _jobserver-fds`, which opens the FIFO as two inheritable descriptors and rewrites the flag to `--jobserver-auth=R,W`. The tests are `TestTokenStep`, `TestJobserverFollowsPool`, `TestJobserverReclaimsLeakedTokens`, `TestJobserverPipeOnlyMake` (a stand-in make 4.3) and `TestJobserverGNUMake` (GNU make 4.4 or later).

## Names and compatibility

v0.5 renamed a label (`rig:views`) to a **job** and a job (one `ripsaw run`, numbered) to a **run**; a project holds jobs, a job runs, a run tasks. Text people read uses the new words: help, messages, the status and history tables, and the docs. Every old flag is a hidden alias that parses exactly as before (`-l`, `--label`, `--max-label`, `set --label`, and `set --job` with a run ID). Where an old and a new meaning share a name, the value's shape decides: `set --job` with only digits is a run ID, as in v0.4; anything else is a job name, which must then come with `--max-job`. Old and new names mix freely (`set --job L --max-label N`). `-h` lists only the new names.

What scripts and older apps read stays as it was through v0.5.x: every JSON field name in status, the watch feed, history and `result.json`; the `held` values (`label limit` for a job limit, `job limit` for a run limit, `after job N`, `solo job N`, `waiting for ordinary jobs`), which the status table shows in the new words; the stderr lines `SOLO job N …` and `detached job N`, which harnesses match; `RIPSAW_JOB`, still the run ID, beside the new `RIPSAW_RUN`; the file `jobs.jsonl`; and the wire operations. A new field gets a new-vocabulary name beside the old one only where that is unambiguous (`tasks[].run`, history `run`). Reusing `job` for a name while `tasks[].job` and old `held` values mean a run would make one key mean two things across versions, so v0.6 renames the JSON in one step.

The watch feed carries what a remote host's details need without local status: per job, the weight in force with `requested_weight` and `weight_source` (`standing`, `capped` or `submitted`), the memory need with its source, p90 and samples, and memory in use (`memory_bytes` over `memory_tasks` readings); per frame, `label_limits` for the jobs listed, `project_weights`, `max_weight` and `solo_gap_pct`; per run, `dir`, sent once per connection with its command. A job lists up to 40 runs and a frame up to 120 (`omitted_jobs` counts the rest), so the app can page 20 runs and "Show N more" on a remote host. A frame still over the 64 KB line drops detail, then lists 20, 8 and finally no runs per job, rather than closing the stream. The tests are `TestSetJobShape`, `TestRenamedFlags`, `TestHelpHidesAliases`, `TestWatchJobFacts` and `TestWatchMemberCaps`.

## Host stats

From v0.5.1 the watch feed is the one source of host statistics for every viewer, local or remote, so the Mac app needs no sampler of its own. Each overview, every 250 ms or every `--interval`, carries:

| Field | Units | Linux | macOS |
| --- | --- | --- | --- |
| `cpu_ticks.busy[]`, `cpu_ticks.idle[]` | cumulative ticks per logical CPU, in CPU order | `/proc/stat`; idle is idle + iowait, busy the rest of the first eight fields | `host_processor_info`; busy is user + nice + system |
| `cpu_ticks.stamp` | Unix ms of the reading | yes | yes |
| `rates.disk_read_bps`, `rates.disk_write_bps` | bytes/s | `/sys/block` | IOKit block storage drivers |
| `rates.net_rx_bps`, `rates.net_tx_bps` | bytes/s | `/sys/class/net`, device-backed | routing sysctl, up and non-loopback, 64-bit |
| `rates.disk_write_iops` | writes/s | yes | yes |
| `rates.disk_load` | requests in flight, 10 s / 1 min / 5 min | yes | from total read and write time |
| `rates.disk_flush_iops` | flushes/s | Linux 5.5+ | absent |
| `rates.disk_stall_pct` | % of time, 10 s / 1 min / 5 min | io pressure | absent |

`cpu_ticks` comes from a sampler the first observer starts, off the dispatch loop, reading every 250 ms and kept for a second (capability `cpu_ticks`), so the first overview may go without; entries are by CPU number, and an offline CPU reads 0 and 0. A viewer that sees none for two seconds falls back to its own sampler. The hello lists the host's `core_classes`, fastest first, each with its `name` and `cpus`, if it has more than one kind of core (v0.5.13); status has the same list. The app orders the heatmap's rows by it, because an M5 Pro numbers its fastest cores last. macOS names the levels (`hw.perflevel`) but not their CPUs, so `placeCores` matches them to the device tree's cluster letters by size, and gives no CPUs if the sizes disagree. Linux reads Intel's `cpu_core` and `cpu_atom` lists; the small cores outside the L3 cache are Low-power. `rates` comes from a second sampler, reading about once a second and kept for two seconds (capability `rates`). At 96 CPUs `cpu_ticks` adds about 2 KB a frame, about 30 MB an hour to a 250 ms viewer over ssh, the same as the script it replaces; a frame still over 64 KB after dropping runs drops it. A field a host cannot measure is absent, never zero. The rate arithmetic is OS-neutral (`watch_rates.go`); each OS supplies a counter reader (`counters_linux.go`, `counters_darwin.go`, and `counters_other.go`, which reads nothing), so Windows needs one file. An app talking to an older pool keeps its old paths, local Mach and IOKit sampling and a python script over ssh, until v0.6. The tests are `TestCPUTicks`, `TestHostCounters`, `TestWatchCPUTicks`, `TestCoreClasses`, `TestPlaceCores`, `TestIntelCoreClasses` and, in the app, `testHeatmapAndRatesComeFromTheFeed` and `testHeatmapRowsPutTheFastestCoresAtTheBottom`.

## Updating a busy pool

`ripsaw update` installs the new executable, then asks the pool to hand
over. The pool hands over at once, busy or idle. Nothing waits for idle.
The process keeps its PID, socket, lock, cgroup tree and children. Only the
program image changes, through `exec`, as the idle switch did before.

On a Mac the command is normally inside `Ripsaw.app`. An update then swaps the
whole bundle, by Sparkle or by `ripsaw update`, and the pool hands over to the
command in the new one. After a Sparkle update the app runs `ripsaw update
--cli-only`, which downloads nothing and only asks for the handover. A pool
started from a separate command that has since become a link into the app
answers to its old path, so the updater tries that path too.

On burst a pending switch waited behind 24,000 queued tasks. A busy host
never empties, so a switch that needs zero runs can wait for days.

### What happens

1. **Stop between events.** The loop returns after the event it is
   handling. No start, exit or reply is half done. The listener stops
   accepting. New connections queue in its backlog for the next image.
2. **Save.** The pool records its settings, run sequence and counters,
   every run (spec, next index, retry list, counts, fairness service, solo
   turn, finished sums, partial result) and every live task (PID, attempt
   group, start time, timeout deadline, stop code, last two CPU rates).
   Each run's client goes too: its request, its connection or its detached
   output files, and its stdio. Each writer first sends the messages
   already queued for it, then lets go of the connection.
3. **Check.** The new executable reads that state in a separate process,
   `ripsaw _handover-check`, with the same code a restore uses. It rebuilds
   the queue, validates every request and, on Linux, checks it can adopt
   the cgroup tree. It must accept within ten seconds.
4. **Exec.** The pool execs the new image with every descriptor and the
   state. The new image restores and resumes the loop.
5. **Verify.** The updater asks the socket for the pool's version.

A pause lasts as long as the save and the check, typically well under a
second. Tasks keep running throughout. Exits wait as unreaped children.
A client still sending its request or not reading its replies can extend
the pause by up to a few seconds.

The switch waits for every connection handler, so each must be sure to
return. All connections stay nonblocking (`rawFD`, never `File.Fd`), so
closing one interrupts its reader, and every write has a two-second limit
from the moment the loop stops (`TestHandoverReleasesReadingClient`,
`TestHandoverReleasesStoppedClient`).

### Why one process

Two processes side by side would break the service managers. The systemd
unit is `Type=exec` with `KillMode=mixed`. If the main process exits while
another serves, systemd stops the unit and kills every task. A second
process also could not wait for the first one's children, so every exit
would need relaying, and each would need the other's tasks in its CPU
charge. With `exec` one owner keeps everything.

### What moves, and how

| Concern | Handling |
| --- | --- |
| Queued work | Every unstarted index and retry, with run IDs, holds, solo state and interlude, weights and fairness service, and the learned memory windows. The restored pool makes the same next decisions. |
| Running tasks | They stay children of the same PID. The new image waits for them, times them out at the saved deadline and retries them under the run's rule. |
| Exit statuses | Only the loop reaps. A waiter blocks until a child is waitable without reaping it: `waitid(WNOWAIT)` on Linux, `kqueue` `NOTE_EXIT` on macOS. An exit during the switch stays a zombie for the next image. A goroutine that reaped could lose a status at `exec`. |
| Attached clients | The same connection. Messages queued before the switch arrive first. Progress, notices, the final result and the exit code come from the new image. Older clients need no change. A client that did not read for two seconds loses its connection, and its run is cancelled as for any disconnect. |
| Detached runs | The output directory and files move. The new image writes `result.json`. |
| CPU accounting | One process, one charge. Restored tasks keep their last two rates. Their next reading is a new baseline, because a fresh session meter cannot see corrections the old one carried. Host idle readings carry over. The pause starts nothing, so it cannot oversubscribe. |
| cgroups | The new image adopts the work tree, project groups and attempt groups by path, after the same manager checks as a fresh start. Lingering groups carry over. |
| Counters | `starts`, `done_total` and `failed_total` continue. |
| Watchers | Disconnected. They reconnect. |
| A stop signal during the switch | Carried over. The next image stops as the old one would have. |

### Rollback

If the check fails, or `exec` returns, the old image restores the saved
state in place and keeps serving every run. Status reports `update_error`
and the updater prints it. After a successful `exec` there is no way back.
A crash of the new image loses the queue, as any crash does. The check
narrows that risk to the environment.

### Limits

The old image performs the handover. A pool before v0.2.2 can only switch
when idle. The first update to v0.2.2 still waits for idle, or needs
`update --drain` or a manual restart. Later updates hand over at once.
Both images must read the same state format. The version is in the state,
and the check refuses a format it does not know. A cgroup change in a
release must still work with groups an older release created.

The optional `ripsaw update --drain 2m` remains for older pools. New
top-level runs wait at the client while the updater holds a lock beside the
socket. Accepted work continues. A timeout leaves the idle switch pending.

## Several agents on one machine

Two agents can run the same command in the same project. Each submission is a run, so the pool can recognize a new caller without a distinct job or a guessed CPU count.

For budget N the automatic limit starts at 4N live root commands. To start the kth command beyond that point, the pool needs at least k commands **from other runs** each below 0.01 CPUs for two consecutive valid readings. A missed reading resets that evidence. Any missing CPU reading or memory state other than normal blocks expansion. CPU availability, run limits and pressure checks still apply. The hard stop is 5N. A positive explicit live limit disables expansion.

With two tokens, a batch of eight sleeping tasks cannot use its own inactivity to launch a ninth. An independent run can still start a quick check. If all the sleepers wake together, the next sample can put the pool in debt. Existing work continues. Multiple sleeping runs can still reach the hard stop. A finite cap protects the machine at the cost of that possibility.

## What the numbers cannot promise

The meter observes delivered CPU time. On a fully saturated eight-CPU host, twelve runnable threads may collectively get only eight CPUs. With an eight-token budget that still closes admission at zero. Estimated CPU wait can explain contention. Charging it as well would count CPU time that was never delivered. A child can also wake or create threads just after a reading. The next reading can close the queue, but cannot undo a launch. Linux operators can separately opt into a worker bandwidth ceiling with `serve --cpu-max`.

Project weights always influence the next eligible start. In a delegated Linux pool the same weights apply to sibling project cgroups. The kernel can share CPU among running projects, including during a long burst with no exits. A run with no live attempts still has to wait for admission. Neither mechanism guarantees a bound on queue latency.

The host line in status shows activity across the whole machine. Admission uses it only as a cap on available CPU, never as a second debit (see [host idle](#host-idle)). Host idle counts every logical CPU, so on Linux a pool confined to some CPUs can see idle CPUs it cannot use. The balance still applies there.

### Per-run numbers and the ETA

Status `jobs[]` entries (one per run) and watch groups add `max`, `timeout_ms`, `first_start_ms`, `retried`, `asleep` (live tasks with two quiet readings), `oldest_start_ms`, and sums over exited attempts: `finished_n`, `finished_wall_ms`, `finished_cpu_ms` and `fast_exits` (exit 0 in under a second). Attempt CPU is the cgroup total on delegated Linux and the session total elsewhere, so the sums work on both platforms. Fast exits stay in the sums because an ETA needs the true mean. The pool adds `done_total` and `failed_total` since it started. An update handover keeps them.

The server computes the ETA because only it knows the weights and the other runs. With D the mean attempt duration and k the CPU per attempt (CPU over wall time of finished attempts):

```text
share    = weight / (sum of weights of projects with runs) / (runs in this project)
fair     = min(cpus × share / max(k, 0.05), maxLive × share, running + waiting, --max, job limit), at least 1
           where cpus = min(budget, charge + hostIdle)
observed = max(running, 1)
tail     = max(0, D − mean age of running attempts), or 0 with none running
eta_lo   = waiting × D / max(observed, fair) + tail
eta_hi   = waiting × D / min(observed, fair) + tail
```

`eta_reason` is `waiting_for_cpu` when nothing runs and a hold applies (see `held`), `too_few` before five attempts exit, `starved` when the run ran below half its fair concurrency on every tick for over two minutes, and otherwise `ok`. Only `ok` and `starved` carry `eta_lo_ms` and `eta_hi_ms`. The model assumes later tasks resemble finished ones and ignores retries still to come. Treat it as a range, not a promise.

An unreadable task counter preserves the last charge through two misses. The third miss changes the charge to one estimated token and paces further launches from that run. A returning cumulative counter is measured from the last good reading. This compromise can undercharge parallel work during a meter failure. The independent live limit still applies.

### When a child outlives its parent

A session total can shrink. A helper exits first, its worker finishes later,
and a process outside the session collects the worker’s CPU time. The
original command may still be alive. A normal `wait` can also briefly make
the sum look low if it happens between two process reads.

The [session meter](internal/meter/session.go) compares process IDs and start
times. It checks that a missing process has exited or its PID has been reused.
An unreadable root, a changed root identity, a missing live member or a
process's own time running backwards invalidates the interval and breaks
confirmation. The time a process inherited may fall: macOS clears it when a
process that has collected children calls `exec`, which keeps its PID and start
time. The rule below for a sum that falls short carries what was cleared.
Delegated Linux accounting uses the kernel’s cumulative counter directly.

The process list is read one member at a time. If a nested parent collects
a worker already read in this scan, the worker's lifetime can appear twice.
When a parent's inherited CPU increases, check earlier members that could
have been its children. If one is already gone, discard the ambiguous scan
before it changes the accounting baseline. The next good sample spans
the missed interval. A concurrent unrelated exit can also cost a sample.
The root is always read first and needs no such check.

For a valid scan, the new total must cover both the reported family sum
plus previous corrections and the previous total plus directly observed
process work. The latter excludes child time inherited through `wait`.
Take the larger value. If the reported sum falls short, treat the first
drop as a miss. On the next complete scan carry forward only the deficit
common to both scans. A normal transfer that catches up needs no correction.
A stable sleeper now recovers on its own. The two CPU windows still apply.

### Which processes are a task's

On macOS the meter reads the process table once per sample (`KERN_PROC_ALL`: each process's parent, group and start time). A task's members are its root; every descendant by parent links, read parents first; every process in the root's process group or session; and every process once a member whose start time has not changed. A process in the session but outside the tree is a worker whose parent exited, and only processes that started after the oldest task need a `getsid` call to find one. Attribution was by session alone until v0.5.2. A descendant that called `setsid` (Python's `start_new_session`, an sshd's sessions, `perl -e 'POSIX::setsid()'`) was invisible while it ran, and its CPU arrived in one sample when its parent reaped it: a task running one-second programs that way read 0.00 CPUs between reaps. If it outlived its parent, launchd reaped it and its CPU was lost. Its parent's reaped-children counter still counts it once: the meter reads it directly while it lives, and on exit its time moves to that counter as any child's does. A member whose CPU cannot be read (another user's) invalidates the scan only if it is in the session, as before; one outside it, such as a `setsid` child that then ran a setuid program, counts from then on as departed, so its CPU so far stays and later CPU goes uncounted. The tests are `TestDetachedDescendants`, `TestSessionUnreadableMember` and `TestLineage*`.

A daemon a task starts is the task's while the task lives, as in a Linux cgroup: a server a test launches, a build's compiler server, an `ssh -f` tunnel. Its CPU and memory count toward the task, and the macOS memory watchdog stops it with the task's other processes. Lineage reaches it even after it double-forks to launchd, since it was a member once and its start time has not changed.

Some work still cannot be attributed: a process that leaves the session and loses its parent before any sample sees it, as `( setsid prog & )` does within milliseconds, belongs to launchd from the start. Short-lived workers launchd reaps between samples are lost as before. Linux session accounting still uses the session alone; delegated cgroups need neither rule.

Session samples can miss CPU between the last sighting of a worker and
its exit outside the family. Unrelated child transfers can also mask a loss.
The [Lean checks](lean/Ripsaw/Session.lean) assume valid measurements.

## How to check it

```sh
go test -race ./...
go test -v -run 'TestFanOut|TestSessionOrphan|TestSleepersAndCancellation|TestAgentBehindSleepers|TestSolo' ./cmd/ripsaw
go test -v -run 'TestFanoutDebtAndRecovery|TestAggregateWindows|TestRepeatedSubmissions|After|Partition|Interlude|Learned|Weight' ./internal/pool
go test -v -run 'TestAfterCLI|TestSoloSubmitWarning|TestPartitionedSoloServer|TestSoloOnStaysHostWideOnMac' ./cmd/ripsaw
go test -v -run 'Pressure|Memory|DarwinLevels' ./internal/... ./cmd/ripsaw
go test -v -run 'TestHandover|TestSaveRestore|TestCleanupFailure|TestEarlyEnd' ./cmd/ripsaw ./internal/pool
```

The live fan-out test takes one shell through two bursts of busy children. During each burst it confirms that a second run is held for CPU. It then releases the children and waits for that run to finish while the shell is still alive. It sends no status requests during recovery because those requests could wake the event loop and hide a missed dispatch. The deterministic test forces a negative balance regardless of how much CPU the host can deliver. The fairness test alternates a long backlog with repeated one-task submissions.

The [Lean model](lean) proves the launch debit and the effect of exits using integer CPU units. It also checks solo isolation, memory guards and recovery, and constructs a trace that fills any fixed live limit with sleepers. The comparison test runs the Go policy on inputs generated from the model.
