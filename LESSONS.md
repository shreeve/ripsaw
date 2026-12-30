# Keeping Ripsaw moving

The ordinary request is “finish these tasks as fast as the machine safely allows.”
An agent, developer or build system should be able to submit work without predicting
its parallelism, peak memory or next phase.

**The recurring mistake was charging for what a task might use as though it were
using it now.** A reservation, a live worker and a past peak can all outlast the
work they were meant to describe. [DESIGN.md](DESIGN.md) describes the current rules.

## What failed before

| Failure mode | What to preserve |
| --- | --- |
| A request waits for a block of CPUs. Later the run holds the block through serial work and I/O. | Launch against one token. Follow the entire process family as demand changes. A smaller reservation can still strand CPUs. |
| A worker can consume many tokens but always costs at least one. | Test both directions. A task can use several CPUs, return every token, then become busy again without exiting. |
| A peak is treated as the future growth of every running sibling. | One outlier gets multiplied across a batch. For example, assuming 5 GB of future growth for 22 siblings removes 110 GB from the calculation. Measure actual use, growth and pressure separately. |
| Summing process footprints counts shared pages repeatedly. An impossible estimate at the front of a queue blocks unrelated work. | An estimate needs a path to correction. Choose among eligible runs. Use explicit, visible `--solo` access when other work really must wait. |
| Ripsaw yielded after eight starts, then waited for another event despite capacity. Polling status could hide this. | Check events between starts and keep dispatching while eligible work remains. [Test without polling](cmd/ripsaw/refill_test.go). |
| A monitor grouped different memory waits under one job, or treated repeated run reports as distinct incidents. | Identify the check that prevented a start. Separate snapshots, runs, attempts and elapsed time. A gap between snapshots can hide both a stall and its recovery. |

## A missing child can strand a token

With a one-CPU budget, a helper started a busy worker and exited first.
The worker finished in the original session. Its CPU time disappeared
from the family sum. The meter kept reporting a decrease and the fallback
charged a sleeping parent one CPU until it exited. An unrelated command
waited the entire five seconds of the [regression test](cmd/ripsaw/cli_test.go).
The same workload passed when the helper waited for its child.

Carrying the old sum forward alone lost time from busy siblings during
staggered exits. Preserve their observed work. Check [consecutive losses,
late transfers and PID reuse](internal/meter/session_test.go) and
[delayed collection](internal/meter/session_live_test.go). Require another
burst and recovery with the same live parent and no status traffic.

## A worker counted twice

A live worker was read before its parent. The parent collected it during
the scan and reported the same CPU time as inherited work. In a controlled
test, 12 CPU-seconds appeared again in one scan, equivalent to 120 CPUs
over 100 ms. The following drop even looked like a permanent loss.
The [nested wait test](internal/meter/session_test.go) checks that a mixed
scan cannot change the baseline and that real work from a different child
still counts. A chart limit alone leaves admission and fairness affected.

## One exec stopped a task's readings

On dude on 2026-12-30 a task using about five CPUs was charged one for
minutes at a time: over 600 misses in a row, then a brief recovery. `neo run`
compiles in child processes and then becomes the program with `exec`. macOS
clears the inherited time at that moment. The meter took the fall for a bad
reading and kept its baseline, so every later scan failed the same check until
that process exited. A process that collects three workers and then calls
`exec` lost 96 of 106 readings before the fix and one after. Three such
processes in a loop used 31.2 CPU-seconds by their own count. The pool counted
19.1 before and 31.5 after. Check a counter's
rule against [exec](internal/meter/session_live_test.go) too, and make sure a
rejected scan cannot reject all that follow.

## Workers in their own sessions read as idle

On dude (18 CPUs) on 2026-12-21 the Mac app showed Jobs 3.8, Other 11.8 and
Idle 2.4 with 76 tasks live, and a process-ancestry check found about 14
CPUs of busy processes below the pool. The macOS meter found a task's
processes by session ID only. A descendant that called `setsid` was
invisible while it ran and arrived as one spike when its parent reaped it,
or never if launchd did. A 20-minute watch of dude afterwards found one
such escape, a pairsync profile's test sshd sessions (about 0.8 CPU), and
otherwise task rates within 0.9 CPU of host busy less outside programs;
the 14-CPU gap itself did not recur. Rig's `test/matrix.py` starts its
programs with `start_new_session=True`. A local task running one-second
programs that way read a median 0.00 CPUs before and 1.00 after the
[fix](internal/meter/family.go), which adds every descendant by parent
links and remembers members until they exit. `TestDetachedDescendants`
read 4 ms of a worker's 150 ms before it.

## A chain of short measurements

A whole-pool timing run used about one CPU on a 22-CPU host. Twelve ordinary submissions
waited through four consecutive solo owners. The oldest wait exceeded 25 minutes even
though each individual interval had a timeout. The original isolation proof held
throughout. It said nothing about who got the next turn.

[The handoff test](internal/pool/turn_test.go) reproduces that order. Snapshot the
ordinary runs waiting at a solo exit and let each start once before a second solo.
[The process test](cmd/ripsaw/turn_test.go) checks the intervening starts without a
status request or timer wake-up. A single whole-pool measurement still excludes other
tasks for its duration. Treat that request as an exception.

## A busy device can coexist with idle CPUs

A fast transfer can finish quickly while a much smaller one can take many
milliseconds per operation. A high transfer rate alone does not justify
stopping new work. A private test that injected a three-second storage stall
delayed an unrelated batch for most of that time under a pool-wide gate.
A per-interval share also flagged a small writer during delayed completions
from a different workload. Looking back across recent activity helped
separate them. Conversely, eight active siblings can each be below 20%
while accounting for all the writes together.

[The detector tests](internal/storage/detector_test.go) exercise concurrent
writers, an unrelated reader and delayed completion. [The live checks](cmd/ripsaw/disk_test.go)
inject counters into a real private pool and verify an unrelated command,
a hung reader, lost readings, trial launches, solo protection, notices and
recovery without status requests. An explicit cap and an automatic hold
should have different reasons. No launch rule can slow an existing writer
or guarantee an uncontended device.

## A reproduced memory warning stall

At [89ed7cf](https://github.com/shreeve/ripsaw/blob/89ed7cf/internal/meter/meter_darwin.go#L30-L34),
a macOS warning stopped the next command even with a whole token free and just one
sleeper live. The old build also missed critical pressure before its first tick and
treated a failed read after a critical one as recovery.

Three isolated trials used one token, a sleeper, and 36 short commands per trial.
The old build completed none of the 108 commands in the first 750 ms after submission
during an injected warning. The revised code completed all 108 before recovery.
Normal-pressure controls varied with host load. The comparison isolates this wait
condition. It does not establish a general speedup.

Ordinary work now continues on warning. Extra slots above the automatic limit
for ordinary starts require a normal reading. Critical pressure stops additional
starts while work is live. A failed read cannot clear a previous high reading.
Check pressure before the first dispatch and independently of the CPU scan.
[Memory pressure](DESIGN.md#memory-pressure) describes the platform mapping,
status fields and release conditions.

## Compaction is not memory pressure

On pup (22 CPUs, 32 GB) at 21:23 on 2026-12-16, 35 crash-lab QEMU guests madvised their RAM for transparent huge pages. With THP `defrag=madvise`, their faults waited in direct compaction: 2,446 `compact_stall` and 803 `allocstall_movable` per second, but no page scanning and no swap, and zone Normal had no free order-9 or order-10 blocks. Memory PSI `some avg10` read 31–37% with 50–62% of memory available. The guard treated that as high pressure and held 406 crash-lab tasks while the host ran 4.2 of 22 CPUs. Thanks to the critic session for the vmstat and buddyinfo evidence.

PSI alone cannot tell compaction from reclaim. A high reading now holds only with sustained reclaim or swap (at least 1,000 pages per second over a window of at least one second), less than 10% of memory available, or an unreadable supply. Otherwise it is a warning: ordinary starts continue and the extra slots stay closed. Per-tick reclaim detection flapped on pup: background scanning of 4 pages and swap-in of 1–2 pages showed up every few seconds. Hence the rate and the window.

A private pool on pup built from the change, under 27–37% PSI from the same guests, read a steady warning (`reclaiming` false, 60–65% available) after its first one-second window. It started 60 queued two-second tasks, held only by the live limit. The regression tests are `TestLinuxCompactionWithoutReclaimIsWarning` and `TestSupplySeparatesReclaimFromCompaction`.

## Available promised CPUs other programs held

On pop on 2026-12-16, status showed +4.8 available on a host at 100% busy. Programs outside Ripsaw used 5.5 CPUs, and the balance counts only Ripsaw's own tasks. On burst, tasks measured 98 CPUs on 96 with CPU PSI at 37%. Each start there added a runnable thread to a full queue. The app showed the balance as spare CPU. Thanks to the critic panel for the snapshots.

Available is now `min(balance, host idle)`, and admission spends that same number. Host idle follows the charge's rule: the lower of two readings, less unmeasured launches. An unread host falls back to the balance. An empty pool may always start one task, so outside load can slow the pool but never starve it. The tests are `TestHostIdleCapsAvailable`, `TestHostIdleValveFromEmptyPool` and `TestStatusAvailable`. The suite runs its live pools with `--host-idle=false` so the test host's load cannot change admission.

## One stuck attempt cancelled a batch

On burst on 2026-12-17, emdb's attached `run -n 20292` (run 24962, `-t 20m`) returned at 05:51:51 with about 600 tasks done and 19,654 never started. Nobody cancelled it and the pool never restarted. The burst ZFS pool was saturated, and about 100 inject drivers sat in uninterruptible I/O. After an attempt's root exited, the pool wrote `cgroup.kill` and waited five seconds for the group to empty. A process in D state cannot die until its I/O returns. The wait timed out, and the cleanup error cancelled the **whole run**. The client printed `cgroup cleanup failed` and exited 125, but its stderr went to `/dev/null`, and the pool logged nothing. The evidence left behind was 375 empty attempt groups under the emdb project that the pool never removed. Thanks to emdb and the critic for the timeline.

A cleanup failure now fails only that attempt, with 125, under the run's usual retry rule. Its group lingers and the pool removes it once it empties. A busy project directory is no longer anyone's failure. `status --json` reports `lingering_groups`. Every early end now names its cause in the pool's log and to the client, with the run ID, the canceller's PID and the count never started. A client that leaves on a signal or a lost connection says so first. An attached client that stops reading no longer loses its run to a two-second write deadline. The tests are `TestCleanupFailureFailsOnlyTheAttempt`, `TestLingeringAttemptGroup` and `TestEarlyEndReasons`.

## A solo waited while the host idled

On pup (22 CPUs) on 2026-12-16, a solo timing run three times waited behind one long task from another project, once for more than 87 minutes. Nothing else could start, so the host sat idle, and the submitter learned nothing about the wait until it asked. The barrier was correct; its scope was the whole host when the measurement needed a few CPUs.

A solo now says at submission what it waits for and the worst case from each task's `-t`. On Linux, `--solo --on` reserves only the listed CPUs: other work moves off them or starts elsewhere, and the solo drains only tasks that cannot move. `--after` lets a stage queue behind a run without a solo at all. The regression tests are `TestPartitionedSolo`, `TestPartitionHostIdle`, `TestPartitionedSoloServer`, `TestSoloSubmitWarning` and `TestAfterCLI`. The re-pinning path has not yet run on pup; see [partitioned solo](DESIGN.md#partitioned-solo).

## Builds that each checked df filled the disk

On the Mac on 2026-12-18 several agents built Rig worktrees at once, and free disk fell to 118 MB. One build failed for lack of space. Each agent had checked `df` before starting, and all saw room for one build. A check outside the pool races: five builds see 16G free and all start.

`run --disk-need` moves the check into the pool, where starts are decided one at a time. Unlike CPU or memory, the pool cannot measure what a task has written, and writes outlast the task, so a running task holds its whole declared need until it exits. That is the reservation warned about above, so it stays opt-in per run and holds no run without a need. Unlike memory, no pressure guard backs it up, so even an empty pool waits until the need fits; only the margin is dropped. A review found that a run with both a memory and a disk need could be starved by two streams taking turns, each holding it for one resource; it now keeps its turn on both. The tests are `TestDiskNeed`, `TestDiskNeedNewFilesystem`, `TestMemoryAndDiskTurnDoNotStarve` and the `TestDiskNeed*` pool tests.

## Pending updates under continuous submissions

During a rolling upgrade, two busy Linux pools still served the previous
binary more than 25 minutes after accepting a new target. Both had zero
queued tasks but still owned running children. On 2026-12-17 burst had
24,000 tasks queued behind a pending switch, and pup and pop were in the
same state. A switch that needs an idle pool can wait for days. A pause
inside dispatch would strand accepted work and prevent the very condition
needed to switch. The bounded `--drain` only shortened the wait.

The pool now [hands over at once](DESIGN.md#updating-a-busy-pool). It
stops between events, saves everything, lets the new executable check
the state, and execs in place. The PID keeps its children, so nothing
needs relaying and there is one CPU charge. The one hazard was a
goroutine that had reaped a child and not yet posted its exit when
`exec` discarded it. Only the loop reaps now. Test it with hundreds of
queued inputs, running tasks that fail, time out and exit nonzero, a
detached run and a stream of new submissions across the switch
(`TestHandoverUnderLoad`), a connected run reading stdin
(`TestHandoverKeepsConnectedJob`), a failed check or exec
(`TestHandoverRollback`) and a delegated cgroup pool (`TestDelegatedPool`).

## A saved connection hung the switch

A macOS CI run of `TestHandoverUnderLoad` stopped for good: the pool had
accepted an update and never answered again. Forty repeats on dude did not
show it. The save called `File.Fd` on a copy of each client's connection,
and `Fd` makes the descriptor blocking. The copy shares its mode with the
original, so a reader that started just after that, or woke for a byte,
sat in `read` where `Close` cannot interrupt it. `Close` waited for the
reader, and the switch waits for every handler. Holding the save open for
half a second while a client sent bytes hung it both times, with those
goroutines in the dump. The CI log has no pool stacks, so that it was the
same hang is likely, not proven.

Take a descriptor with `SyscallConn` when its file shares a live
connection. The same reading found a second stall: a suspended client
whose run had ended was no longer in the saved queue, so its last message
had no time limit. The tests now print a stuck pool's goroutines.

## Declared needs held memory nobody used

On burst on 2026-12-19, reservations, not CPU, limited the host: free minus reserved memory stayed at 1–5 GB while 16–62 CPUs idled and thousands of tasks waited for `memory turn`. Tasks used 35–60% of what they reserved; emdb:check declared 1 GB and used at most 0.18 GB. The need only ever rose, to the largest use any task of the run reached, so one outlier inflated every later task, and rig's one-task runs each started again from the declared worst case. That is the recurring mistake above in a new form: a past peak charged as every task's future use.

A job's need is now learned from its recent tasks' p90 peak, with a 25% margin, and replaces the declared need once five tasks have run; `N!` pins a need for a known-spiky workload. `--memory-max` and the pressure guard still stop a task that grows past its reservation. See [learned memory needs](DESIGN.md#learned-memory-needs).

The v0.5.0 review showed the learned need repeating the mistake downward: it learned from fast failures and from peaks held down by a smaller `--memory-max`, so an agent's usual OOM retry with a larger limit got a need of 1.25 GB and sixteen 16 GB tasks started on a 64 GB host. A sample now has to be a clean exit under a limit at least as large as the run's own. Thanks to the 12-19 review for the snapshots.

## Back-to-back solos idled a host

On pup on 2026-12-19, Emdb's host-wide disk-timing solos ran one after another all day, and the host was 91–97% idle in many hours while Rig and Trig waited 26 run-hours. Each solo was correct, and so was the turn rule from [a chain of short measurements](#a-chain-of-short-measurements): each waiting run got one start between solos. A batch got one task per solo, and each solo then drained that task. The turn bounded who starts next, not how much of the host ordinary work gets.

A host-wide solo that ran now leaves an [interlude](DESIGN.md#interludes-between-solos) of at least 30 seconds and 25% of the time to ordinary work, which runs as usual. The turns remain as a floor. Test the share with back-to-back solos and a waiting batch, the early end when nothing waits, and a solo submitted just after the release, as a loop does.

The v0.5.0 review found the v0.4.11 freeze again: the interlude counted every waiting run, so a run waiting for disk space it would never get held the next solo for an hour on an empty pool, and a `--max 1` run held it with three CPUs idle. Any new hold on the solo must end when the work it holds for cannot start; `TestNoIdleWithWorkWaiting` checks every pair of waiting kinds.

## A submitter set its own priority

On burst on 2026-12-19, Emdb ran at `--weight 60` against Rig's 1, and a project's weight could change only when it had nothing outstanding. The only lever for urgent Rig work was capping Emdb's runs by hand, which freed no memory until their running tasks ended. A submitted weight is now clamped to `--max-weight` (default 4), and `set --project` changes a weight at once and keeps it. See [project weights](DESIGN.md#project-weights).

## How to recognize a regression

Start with one question. **Which queued command could safely run right now,
what is holding it, and what event will release it?**

1. Separate machines with no submissions from machines with a backlog. A quiet
   machine can have no work assigned, a deliberate concurrency limit or real
   resource constraints. Preserve local execution.
2. Inspect `ripsaw status --json`. Compare `held`, `cpu_limit`, balance, `host_idle`, pending or stale
   tasks, live limits, solo owner and pressure with host activity. Host CPU includes
   the pool's own work. Subtracting it again would double count that work, which is
   why host idle caps available rather than adding to the charge.
3. Distinguish an explicit limit from a scheduler decision. Record the observed
   value, threshold, age and release event for a wait. Treat predicted needs as
   hypotheses unless the measurements establish what actually blocked admission.
4. Compare identical workloads in several arrival orders. Measure successful
   completions per second, total wall time, median and p95 queue delay by project,
   idle CPU time with eligible work waiting, failures and memory pressure. Separate
   queue delay from command runtime.

## Checks worth keeping

| Scenario | Expected behavior and coverage |
| --- | --- |
| Sleep, burst, sleep, repeat | Stop starts when fewer than one token remains. Recover while the parent lives. Remove an exit once from both windows. [Policy](internal/pool/pool_test.go) and [live tests](cmd/ripsaw/cli_test.go). |
| CPU use moves between tasks | Compare aggregate windows. Keep launch debits separate from measured noise. Display rounding must never decide admission. [Windows](internal/pool/more_test.go), [boundaries](internal/pool/adaptive_test.go) and [formatting](cmd/ripsaw/numbers_test.go). |
| Many sleepers or missing readings | Every finite ceiling can fill. Allow independent work on fresh evidence, with bounded growth. [Adaptive tests](internal/pool/adaptive_test.go). |
| Pressure changes while an unrelated task waits | Inject readings at the meter boundary. Keep the sleeper alive throughout. [Mapping](internal/pressure/pressure_test.go), [sustained signals](internal/pool/pressure_test.go) and [live recovery](cmd/ripsaw/pressure_test.go). |
| Competing agents | A project cannot erase recent CPU service by repeatedly submitting one-task runs. Weights guide the next start. [Fairness](internal/pool/more_test.go). |
| Solo and live settings | Drain even sleepers. Identify the owner and notify waiting clients. Recover after cancellation or disconnect. Preserve running tasks when limits change. [Solo](cmd/ripsaw/solo_test.go) and [settings](cmd/ripsaw/settings_test.go). |

Run `go test -race ./...` and compare modeled rules with the [Lean project](lean/README.md).
A proof about the model needs corresponding checks of the OS meter, real process behavior,
elapsed waits and throughput. CPU samples measure delivered service and can miss demand on
a saturated machine. Admission cannot revoke threads that have already started.
