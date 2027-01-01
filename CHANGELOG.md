# Changelog

The main changes in each Ripsaw release, newest first.

## Unreleased

- **Mac app: no line under the side panel's last section.** Network is last, so there was nothing below to divide it from.

## v0.5.17 — 2027-01-01

- **Mac app: it uses much less CPU while its window is in view.** With a full 15-minute chart it took 4.3% of one CPU for one job instead of 10.1%, and 4.9% for eight jobs instead of 20.4%. The heatmap took 7.2% instead of 24.6%. Large text in a narrow window gained the most. Memory is lower too: 192 MB instead of 238 MB with eight jobs. The window redraws twice a second, as often as its averaged figures change, and at once for a solo run or a lost connection.
- **Mac app: charts glide behind another app too,** instead of moving only with each redraw. The live edge is 1.15 seconds behind, up from 0.9.
- **Mac app: a long job name in a narrow window no longer pushes the end of the row out of view.** The row shortens its counts to fit.

## v0.5.16 — 2026-12-31

- **Mac app: the system load is in the side panel.** Under Jobs, Other, and Idle, a Load row shows the 1, 5, and 15 minute averages, as in `uptime` and `htop`: how many threads are running or waiting for a CPU. Compare it with the number of CPUs just above. A host shows it once its pool has this version.
- **Mac app: the disk's own figure is called Queue.** It was called Load, which read as the system load. It counts disk requests in progress or waiting.
- **`ripsaw status` says how many threads are running or waiting for a CPU** on the whole machine, averaged over about 5 seconds. `status --json` and the watch feed have it as `host.runnable_threads`, and the feed's `rates` have the load averages as `cpu_load`. None of them changes when work starts.
- **Mac app: chart lines keep their full width at the top and bottom edges.** A line at 0% or 100% was cut in half.
- **README: the math of finishing work sooner,** with the Universal Scalability Law and our own measurements. On a 96-CPU host with a load over 1,000, running half as many tasks at once took 16% longer, and starting the longest tasks first took 4% less.

## v0.5.15 — 2026-12-30

- **Mac app: the core icons and the thin line beside the CPU chart show in Stacked too,** not only in Heatmap.
- **Mac app: the heatmap's rows are evenly spaced.** The wider gap between kinds of core is gone, since the line beside the chart already shows where each kind ends.

## v0.5.14 — 2026-12-30

- **Mac app: a thin line beside the CPU heatmap shows how many cores of each kind there are.** It runs next to the bolt, leaf and battery icons. Each part is as tall as its kind's rows, and the fastest kind has the strongest shade. Hover over it for the name and count.

## v0.5.13 — 2026-12-30

- **Mac app: the CPU heatmap has the fastest cores at the bottom.** An M5 Pro numbers its six Super cores last, so they were the top rows, and it looked as if the slower cores filled up first. Rows are now grouped by kind of core, on Macs and on Intel hybrid Linux hosts, with an icon beside each kind: a bolt for the fast cores, a leaf for Efficiency and a battery for Low-power. Hover over a cell to see the CPU's number and kind. The host's pool needs this version too; other hosts keep the old order.
- **`run --job-total N`: one progress bar for a job submitted as many runs.** Give each run the number of tasks in the whole job, and the app shows `7 of 23 done`, the percentage and the time left for the job. Before, each run that ended left the row, so it could never show how far along the job was. The count survives `ripsaw update`, and starts over when the job does: once the total is reached, after you stop it, or after a pause.
- **Mac app: a clearer progress row.** The count is at the left, the percentage at the bar's end and the time left below it. The bar's full width is every task: green is done, red failed, yellow running and gray not started, the same on every row and in every theme. The numbers add up to the total, and "done" now includes failed tasks, shown beside it in red. A job of several runs without a known total has no bar, which used to slide backwards as runs ended; it shows `7 done · 21 running`, runs that ended included, and each run keeps its own bar when you open the job. The number of runs shows only where the task counts don't already say it. A run held by `--after` now says `waiting for run 245 to end`.
- **Mac app: switching themes recolors the whole window at once.** The header and the page background kept the old theme until the window was opened again.

## v0.5.12 — 2026-12-30

- **Mac: a busy job no longer counts as one CPU.** When a process in a job ran other programs and then turned into another one with `exec`, as a shell's `exec` or a tool that compiles and then runs does, Ripsaw lost the whole job's CPU reading until that process ended. It charged the job one CPU meanwhile, and could start too much other work.

## v0.5.11 — 2026-12-30

- **Mac app: the `ripsaw` command is inside the app.** One install brings both, and one update moves both and the pool to the same version. Your runs keep going. A separate command you already have keeps working and keeps being updated; running the installer again replaces it with a link to the one in the app.
- **Mac app: three ways to get it.** `curl -fsSL https://raw.githubusercontent.com/shreeve/ripsaw/main/install.sh | bash` now installs the app as well as the command. So does `brew install --cask shreeve/tap/ripsaw-app`, which no longer needs the separate `ripsaw` formula. Or download `Ripsaw.dmg`, which takes the place of the `.zip`. The app still updates itself.
- **To get only the command on a Mac,** end the installer line with `| bash -s -- --cli-only`, or use `brew install shreeve/tap/ripsaw`. A pinned version, such as `| bash -s -- v0.5.10`, is also the command alone. Nothing changes on Linux.
- **The command is built for macOS 14,** the oldest version the docs name. Until now it was marked as needing macOS 15.

## v0.5.10 — 2026-12-30

- **Mac app: switching hosts no longer crashes it.** The app could quit when you switched to another host, such as from burst to pup, or shortly after it opened. If the CPU chart was drawn before it had a width, the dot at its right edge got an invalid position, and macOS ended the app. If v0.5.9 quits before it can update itself, run `ripsaw update --app`. The command line and pool are unchanged.

## v0.5.9 — 2026-12-29

- **Mac app: signed with a Developer ID and notarized by Apple.** It now opens without a Gatekeeper warning when it comes from a browser or Homebrew.
- **Mac app in Homebrew: `brew install shreeve/tap/ripsaw shreeve/tap/ripsaw-app`** installs the app and the command-line tool. The app keeps updating itself, or use `brew upgrade ripsaw-app`.
- **`ripsaw update` can no longer hang a busy pool.** In rare cases the switch to the new version waited forever for one client's connection, and the pool stopped answering while its tasks ran on. It could also wait on a suspended client whose run had just ended; that client now loses its connection after two seconds, as other suspended clients already did. The old version performs the switch, so the update to v0.5.9 itself does not have the fix yet.

## v0.5.8 — 2026-12-29

- **Mac app: the right edge of the CPU heatmap holds still with Reduce Motion on.** The last column kept changing width, because the chart ran up to the newest reading while the per-CPU figures often arrive one reading later. The charts now step along 0.9 seconds behind, as the scrolling charts already did. The numbers still update at once.
- **Homebrew: `brew install shreeve/tap/ripsaw`** installs the command-line tool on macOS and Linux, and `brew upgrade ripsaw` updates it. The Mac app is not in Homebrew yet. The command line and pool are otherwise unchanged.

## v0.5.7 — 2026-12-23

- **Mac app: about 40% less CPU and less than half the memory.** Side by side with v0.5.6 on the same four hosts, with 15 minutes of history: 14.6% of one CPU against 24.6%, and 227 MB against 536 MB. The charts now scroll without laying out the whole window ten times a second, a reading no longer rebuilds the menus and header, and readings more than about a minute old keep only what the charts use.
- **Mac app: a window nobody can see stops drawing.** Closed, minimized or fully covered, the app uses about 3% of a CPU instead of 29%, and catches up when the window shows again. A recording of a fully covered window may show a still picture. The command line and pool are unchanged.

## v0.5.6 — 2026-12-23

- **Mac app: memory no longer grows while it is open.** The app kept every block of live updates it read, about 2.5 GB an hour with four hosts, and reached 7.3 GB in three hours. It now releases each one after reading it. The command line and pool are unchanged.

## v0.5.5 — 2026-12-22

- **`set --job` limits survive a reboot or crash.** They are kept in `state.json` until set to `none`; before, only `ripsaw update` kept them, and a restarted pool ran without them. Going back to v0.5.4 is safe, but it drops the limits from the file at its next save.
- **History says what a run waited for.** `history RUN` shows `waited for  memory turn 2m10s, cpu 4s`, read once a second, and whether the run was solo and its weight; JSON adds `waits_ms`, `solo` and `weight`.
- **A dropped connection no longer runs a fan-out chunk twice.** With `run -n N --host auto`, a remote chunk now launches only after a go line from the client, so a drop as it starts is no longer taken for a chunk that never started. A chunk lost after that is rerun on another host only with `-r N`; otherwise the summary names its `RIPSAW_INDEX` range and the flags that rerun just that part. A host that is not ready within 2 minutes, say because its env file hangs, is left out.

## v0.5.4 — 2026-12-22

- **Memory is reserved for a run's tasks as a group.** Once a job has 50 clean tasks on record and the run has finished 20 of its own, its running tasks set aside their expected growth plus one shared safety allowance, not each task's near-worst case. Replaying real peaks from two hosts ran about 9% faster on average without ever using more memory than the host has. Pinned and declared needs are reserved in full as before, and pooling stops while memory is under pressure and for 10 minutes after.
- **Quick small tasks no longer wait behind a large run that memory holds up.** A job whose tasks usually end within 30 seconds may pass the front of the memory queue while the front run could not start anyway, using only memory the front run will not need.
- **The Mac app notices when `ripsaw update` has replaced it.** It offers Relaunch. Before, the open copy offered to install the version already on disk, which failed once with "An error occurred while launching the installer".
- **Sizes read MB and GB** in the app, the command line and the docs. They still count by 1024, so a 32 GB Mac shows 32 GB. In the app, the line under the memory bar shows Jobs and Free in one text size, never cut off; hover over the bar for what other programs use.

## v0.5.3 — 2026-12-21

- **Learned CPU for unmeasured tasks.** A task Ripsaw has not measured yet was charged one CPU, and each new run gets a trial start, so twelve one-task `zig build` runs, each using about 14 CPUs, started at once on an 18-CPU Mac. Each job now learns the p90 of its recent clean tasks' average CPUs (CPU time over wall time), with the same 200-task window and five-task minimum as learned memory, kept in `state.json`. An unmeasured task of the job is charged that, from one CPU up to the budget. The task of a one-task run keeps it as its least charge until a reading reaches 80% of the job's median or it has run 30 s, and meanwhile another task of the job starts only if the learned figure fits in the CPUs available. So builds that ramp up start one at a time: on 18 CPUs one 14-CPU build, then a second once the first is up to speed, and no more. Small tasks, and a batch's tasks, start as before: a 200-task job of 1.5-4 CPU tasks runs as many at once as in v0.5.2. A start still needs one free CPU, so an empty pool always starts one. Status shows `jobs[].cpu_learned`, a `Learned CPU` line and `starting (13.8)`. See [learned CPU](DESIGN.md#learned-cpu).
- **Status says what holds the memory turn.** While a run waits for memory, status names the run at the front of the memory queue with its need, the need's source and what fits now (`Memory turn  run 812 emdb:soak needs 3.0 GB (pinned)   •   1.2 GB fits now`), and whether something else, such as disk space, holds that run itself. It breaks down the memory set aside by job, what running tasks may still grow into, with the learned p90 beside a pinned or declared need, so a `3G!` pin over a 0.9 GB p90 shows. JSON adds `memory_turn` and `jobs[].memory_set_aside_bytes`; the watch feed sends `memory_turn` (capability `memory_turn`), and the Mac app's Memory panel shows `Waiting: emdb:soak needs 3.0 GB (pinned)`. The `Memory needs` line, which listed 90 per-case jobs on pup, and the new lines show five, then `+N more`.
- **Low-disk warning.** pop's data volume reached 0 bytes free with no warning. Every five seconds, off the dispatch loop, the pool reads the free space of its own directory, home and temporary directory, and each live task's working directory and `TMPDIR`, once per device. Below the host's disk reserve (5 GB with the 2 GB default), status prints `Low disk  /System/Volumes/Data has 3.0 GB free, below 15.0 GB`, JSON and the watch feed report `disk_low` (capability `disk_low`), and the Mac app shows it in the warning color. It holds nothing. See [disk need](PLATFORMS.md#disk-need).
- **RUNNERS.md:** cap a multithreaded task's own threads or use `--max-job` until its CPU is learned, and never put a per-case or per-run id in the job name (use `--name`).
- Going back to v0.5.2 is safe: it ignores the `cpu` figures in `state.json` but drops them at its next save, so they are learned again after a later upgrade; a task handed over mid-start may show `measuring launch` for one reading.
- macOS: the process-table buffer is freed after about a minute of reads using under a quarter of it, so a spike of processes no longer keeps megabytes for the pool's life, and the read no longer resizes a fourth time without reading.

## v0.5.2 — 2026-12-21

- **macOS: a task's CPU includes descendants in other sessions.** The meter found a task's processes by session ID alone, so a descendant that called `setsid` (Python's `start_new_session`, an sshd's sessions, `perl -e 'POSIX::setsid()'`) read zero while it ran and arrived as one spike when reaped, or was lost when launchd reaped it. Such a task looked idle, and the pool admitted more work beside it. A task is now its command, every descendant by parent links, every process in its session, and every process found that way until it exits, from one read of the process table per sample (`KERN_PROC_ALL` into a buffer kept between samples; a whole scan takes about 0.10 ms with 1,100 processes on an M-series Mac, against 0.14 ms before, `BenchmarkReadScan`). Reaped children are still counted once. The memory watchdog sums and kills the same processes, so a daemon a task starts is the task's while it lives, as in a Linux cgroup. One outside the session that turns unreadable (a `setsid` child that runs a setuid program) counts as departed rather than voiding every sample. A process that leaves the session and loses its parent before any sample sees it is still not attributed. Linux is unchanged. See [which processes are a task's](DESIGN.md#which-processes-are-a-tasks).

- **Mac app: Jobs counts every job.** The panel, the host cards and the Pool dialog dropped a whole job from Jobs while any of its tasks was too new to measure, and the "More jobs" row never had a figure, because the feed sent no CPU for the jobs past the sixteen listed. A host starting short one-task runs all the time always has one unmeasured, so its work showed as Other: dude read Jobs 3.8, Other 11.8 with "More jobs · 59 running · ~0.0 CPUs". The feed's `omitted` now carries `cpus`, or `cpus_measured` while some overflow task is unmeasured (older apps ignore them). Jobs is the sum over every job of its `cpus`, else `cpus_measured`, else 0: a lower bound marked "~" while any part is unmeasured, capped so Jobs + Other + Idle still equal the host's CPUs. The panel, host cards, Pool dialog and chart tooltip share one rule. The chart already stacked measured parts this way and still draws nothing for a job with no measured task. See [WATCH.md](WATCH.md).

- **Mac app: a memory graph.** The right-hand panel now shows Memory first, above Disk I/O and Network: a bar of Jobs (memory used by Ripsaw's tasks), Other and Free adding up to physical memory, with the numbers and the memory set aside for running tasks to grow into (in the warning color, "more than free", when it exceeds free memory), and free memory over the same window as the disk and network sparklines. The pressure state ("Normal", "Tight") stays. The data comes from a new `host_memory` block in the watch feed (capability `host_memory`, Linux and macOS, offered only by a pool that read it at start; a missing field means unavailable), read on the existing rates sampler's tick, so it works for local and remote hosts alike. An older pool shows the state line as before. See [WATCH.md](WATCH.md#host-memory).
- **Mac app: no focus ring after a click.** With macOS Keyboard navigation on, clicking a row's chevron left a blue focus ring around it. The chevron no longer takes focus (the row is the control), and the window's whole content now shows focus rings only after Tab or an arrow key, as popovers and sheets already did. Keyboard and VoiceOver users still see focus.

## v0.5.1 — 2026-12-21

- **`run --name TEXT`** gives a run its own name, such as a test case, up to 120 bytes on one line. Status (a NAME column, `jobs[].name`), history (`name`, also in `jobs.jsonl` and `history RUN`), the SOLO lines (last, after the state: `… active. Name: "case 9".`) and the Mac app's run rows show it. The job stays shared, so learned memory, `--max-job` and grouping are unchanged. The watch feed sends it once per run (capability `run_name`).
- **`run --ok-exit LIST`** counts those exit codes as success for the run: done, not failed, no `-r` retry, a clean sample for learned memory. The real code is still recorded (history `ok_exits`) and a single task's client still exits with it. Codes Ripsaw produced itself (timeout 124, cancel 130, cleanup 125, a memory kill) stay failures, as does a SIGKILL while the kernel was killing for memory, where Ripsaw can tell. Only a run submitted as one task exits with the task's own code; a one-task slice or fan-out chunk, or a batch cut to one task, is a batch. **Behaviour change:** so a fan-out whose failed chunk held one task now exits 1, as it does with larger chunks, not with the task's code.
- **`set --run ID --last K`** starts no task with `RIPSAW_INDEX` above K and prints the flags that submit exactly the rest elsewhere: `--index-base K -n M --count-total N`. Tasks above K already running finish; the ones left out count as handed off, not cancelled. A run waiting on it with `--after` starts when the tasks here end.
- **Idle is normal.** `set --idle` is kept across restarts in `state.json` and applies to the pool the next run starts. `status` without a pool prints `No pool running; the next ripsaw run starts one.` and exits 0 (it exited 1); `status --json` prints `{"running": false, …}` with `budget` and `available` set to the CPUs a pool would have, so `hosts` and `run --host auto` from v0.5.0 see an empty pool, and a pool's status now carries `"running": true`. **Behaviour change:** a script that waits for a pool with `until ripsaw status` no longer waits; check `"running":true` in `status --json` instead. `hosts` shows such a host as idle, and the Mac app shows "Ripsaw is idle" instead of an error.
- **Host stats from the feed, on every OS.** The watch feed now carries each logical CPU's cumulative ticks (`cpu_ticks`, capability `cpu_ticks`) on Linux and macOS, and the disk and network `rates` block on macOS too. The rate arithmetic is OS-neutral, with one counter reader per OS. The Mac app draws the per-CPU heatmap and the disk and network panels from the feed for every host, local or remote; its own Mach and IOKit sampling and the python script over ssh remain only for older pools, until v0.6. See [Host stats](DESIGN.md#host-stats).

## v0.5.0 — 2026-12-19

**Names.** A label (`rig:views`) is now a **job**, and a job (one `ripsaw run`, with an ID) is now a **run**: project `rig` → job `rig:views` → run 2621326 → task. Help, messages, the status and history tables, the docs and the Mac app use the new words. Every old flag still works, hidden from `-h`:

| Before v0.5 | Now |
| --- | --- |
| `run -l NAME`, `--label NAME` | `run -j NAME`, `--job NAME` |
| `run --max-label N` | `run --max-job N` |
| `set --job ID --max N`, `--memory-need SIZE` | `set --run ID …` |
| `set --label NAME --max-label N` | `set --job NAME --max-job N` |
| `cancel [--waiting] ID [LABEL]`, `history [ID]` | `cancel [--waiting] RUN [JOB]`, `history [RUN]` |
| `RIPSAW_JOB` (the run ID) | `RIPSAW_RUN`; `RIPSAW_JOB` keeps the run ID through v0.5.x |

`set --job` decides by the value's shape: only digits is a run ID, as before; anything else is a job name. Scripts keep working through v0.5.x: JSON field names, the `held` values (`label limit`, `job limit`, `after job N`, `solo job N`), the `SOLO job N` and `detached job N` lines and `jobs.jsonl` are unchanged; status text shows the holds in the new words. JSON adds `tasks[].run` and history `run`; a v0.5 client reading a v0.4 pool fills `tasks[].run` and leaves out `max_weight` and `solo_gap_pct` rather than print zeros. `set` refuses two different targets (`--job 9 --run 11`), a run ID with a leading zero (v0.4 read `--job 010` as octal, run 8) and a job name that is not `project:name`. A v0.5 client places work on a v0.4 host by sending the old flag names.

**Memory and weights.**
- A run's memory need is learned from its job's recent tasks: the p90 of the last 200 peaks × 1.25, once five have exited 0, at most `--memory-max`. Failures, cancels, `-t` and memory kills teach nothing, and a run learns only from peaks taken under a `--memory-max` at least as large as its own (none counts as the largest) by runs that declared at least its `--memory-need`, so a run resubmitted with a larger limit or need after an OOM keeps its declared need. A declared `--memory-need` is only the starting point, and `--memory-need N!` pins it. One outlier no longer raises every later task. On burst, emdb:check declared 1 GB and used 0.18 GB; the learned 256 MB admits about four times as many tasks. Status shows the need and its source (`learned p90 205 MB from 140 tasks`); history records `memory_peak` and `memory_p90`.
- `set --project P --weight N|none` sets a standing project weight, applied at once even with runs outstanding and kept across restarts. A submitted `--weight` is clamped to `set --max-weight` (default 4), so `--weight 60` no longer takes the host, also for runs handed over from v0.4.11. Status shows `Project weights` and a clamped request.
- After a solo that ran on the whole pool, an interlude lets ordinary work run before the next solo: `max(30s, run × gap / (1 − gap))`, gap from `set --solo-gap` (default 25%, 0 for the old one-start turns). Back-to-back solos had idled pup for about 14 hours. The interlude lasts only while an ordinary run could use it: runs held by `--max`, `--max-job`, memory, disk space or `--after` don't hold the next solo. Status and the watch feed send it as solo state `waiting` with `interlude_ms`, which v0.4.11 viewers read. Settings and learned needs live in `state.json` beside the pool's socket, written through a synced temporary file; a file with an invalid value keeps its valid ones and is moved to `state.json.bad`.

**Several hosts.**
- `ripsaw hosts [--json]` shows every host from `~/.config/ripsaw/config.json` (the list the Mac app writes) in one table: CPUs, busy, available, memory to spare, waiting tasks, solo and version.
- `run --host NAME|auto [--tag T]` runs on another host over ssh, in the same directory if it exists there. `auto` picks the host with the most CPUs to spare and memory for the need; with `-n` it spreads chunks across hosts, faster hosts taking more, and keeps `RIPSAW_INDEX` global (`--index-base`, `--count-total`).
- A fan-out host that fails before its pool admits a chunk (down, an older ripsaw, a missing directory or env file) gets no more chunks, and its chunk goes to another host; only task failures set the exit code. Before, such a host failed in milliseconds and took most of the batch (28 of 40 tasks in the review). Hosts whose pool predates v0.5.0 are left out of fan-outs, `--max` is refused with a fan-out (each chunk is its own run), a relative or `~/` `--dir` starts from the home directory here as on remote hosts, and local chunks stop with the client even after `kill -9`.

**Adoption.**
- `run --jobserver -- make` (also ninja, cargo) gives the build a make jobserver whose tokens follow the pool, so three builds share the host instead of each running `-j10`. GNU make 4.2 and 4.3, which abort on a FIFO jobserver, get it as inherited file descriptors. Tokens a killed try held come back once none of the run's tasks is live.
- Ripsaw is MIT licensed, and each release attaches a Homebrew formula. `ripsaw update` refuses a Homebrew install and says to run `brew upgrade ripsaw`.

**Mac app.** The Overview lists jobs collapsed; a chevron shows a job's runs (the open set survives relaunches, Option-click toggles all), a run opens in place with its command, folder, holds and timing, and a big job lists 20 runs, then "Show N more". An ⓘ popover gives a job's holds, limits and their sources, weight, memory need and its source, and what it uses now, on remote hosts too: the watch feed now carries weight, memory need, memory in use, standing job limits, project weights and each run's working directory, and lists up to 40 runs per job (16 before). The app shows a solo's interlude from `interlude_ms`.

## v0.4.11 — 2026-12-19

- A pool no longer freezes when a solo ends, another solo is queued, and a job owed a turn is held for disk space. Turns are owed so waiting jobs each get a start before the next solo, but a turn held for disk space on an empty pool never cleared, so the queued solo and every other job waited on an idle host until someone cancelled. Such a turn now lapses once no task is running. Found by the 12-19 design review.

## v0.4.10 — 2026-12-19

- On a ZFS host, free memory counts the part of the ZFS cache (the ARC) above its floor. ZFS keeps the ARC outside Linux's MemAvailable but shrinks it when memory runs short, so jobs with a `--memory-need` were held for memory that was there: on pup the ARC has held 7 to 15 GB. The memory guard's supply reading counts it the same way.

## v0.4.9 — 2026-12-19

- Status blames programs outside Ripsaw for limiting CPUs only when the host is busier than Ripsaw's own charge, and then says how many CPUs they use: `limited by host idle CPUs (programs outside Ripsaw use about 3.5)`. A pool full of its own work, or with tasks just started, also leaves the host less idle than the balance, and the old line sent agents hunting for processes that had escaped the pool.

## v0.4.8 — 2026-12-19

- Status names the label limit in force when a job's own `--max-label` holds a label below its standing limit: `emdb:disk 1 (set 2, a job's --max-label is 1)`. It showed only the standing 2, so jobs held by "label limit" looked as if they had room. JSON adds `label_limits_lowered`.
- A CPU-time test no longer times out on a fully busy Mac.

## v0.4.7 — 2026-12-19

- `ripsaw history` records when each job's first task started, beside when it was submitted and ended, so you can check afterwards whether two jobs ran at once. `history ID` shows "started …, N after submission" and "ended …, ran N"; a job cancelled before it started shows "started never".

## v0.4.6 — 2026-12-19

- A solo waits while another solo holds only some CPUs (`--solo --on`). Before, the pool let it start on the remaining CPUs as ordinary work, so two solos could run at once: on pup, emdb's host-wide disk timings ran beside each other while a Trig timing held CPU 6, and every part submitted together overlapped.
- In the Mac app's job list, the solo job's own row carries the lock: red while it runs alone, an amber clock while it waits for its turn. Before, only the jobs it held said so.
- A solo given `--on` that got its CPUs names them in the app: "Solo active on CPU 6" in the banner, the status bar and the chart, so it no longer reads as holding the whole host while other jobs keep the rest.
- Test wait loops exit once their pool folder is gone, so a test whose pool died no longer leaves one polling forever.

## v0.4.5 — 2026-12-18

- The menu bar shows the Ripsaw icon, its rounded square with the R cut out, instead of a waveform. macOS tints it for light and dark menu bars, and it dims while the connection is stale.

## v0.4.4 — 2026-12-18

- `set --disk-reserve` is saved again for later pools. In v0.4.3 the pool tried to save it itself, but a pool started in the background runs without `HOME` and skipped the file, so the reserve lasted only until the pool exited. The client now saves it, and passes it to a pool it starts, as it does the disk policy.

## v0.4.3 — 2026-12-18

- `ripsaw set --disk-reserve 15G` keeps that much free beyond every `--disk-need` on the host, instead of the fixed 2 GB margin, so a host shared with other work keeps room for it. It holds in an empty pool too, is saved for later pools (`disk-reserve` beside the disk policy file), and `none` restores the default. Status shows it.
- `ripsaw history` says who ran what after the pool has forgotten it. Every job that ends leaves a line in `jobs.jsonl` beside the pool socket with its label, command, directory, times, counts, outcome and exit code, the submitting client's PID, and for a cancellation the PID and directory of the client that cancelled it. `history` lists the last 20, newest first, `history ID` shows one in full, and `--json` prints the records. It reads the file directly, so it works after an idle pool has exited. The file moves to `jobs.jsonl.1` past 4 MB. Before, a cancelled job's submitter could not be traced once the job ended.
- The Mac app's CPU chart holds a moment's height as it scrolls. Just behind Now, bumps rose and fell by up to 0.3 CPUs with each reading, because the smoothing widened quickly there; it now widens slowly, at fixed times, so a bump keeps its shape as it moves left.
- The side panel's disk section grows with its content, so the writes and flushes line is no longer clipped at the bottom.

## v0.4.2 — 2026-12-18

- The Mac app's charts redraw 10 times a second while Ripsaw is the active app and 4 times a second behind another app, instead of 30, which cut its GPU time from about 16% busy to about 2%. Redraws were nearly all of it, and macOS had flagged the app for heavy GPU use.
- ⌘A opens and closes the Overview, in reach of ⌘1–⌘9 with one hand, and replaces ⌘O. In a text field ⌘A stays Select All. ⌘G switches the CPU chart between Stacked and Heatmap. Both are in the View menu.
- The window opens with no control focused, so the theme menu no longer shows a focus ring until Tab moves into the window. The disk writes and flushes line no longer touches the divider below it.

## v0.4.1 — 2026-12-18

- `set --job ID --memory-need SIZE` changes a submitted job's memory need in place, and `none` falls back to its `--memory-max`. A job whose `--memory-max` was far above its real use no longer has to be cancelled and resubmitted to stop its waiting tasks holding memory they never use: a lower need starts them at once if they fit.
- `run --disk-need 5G` starts each task only when the filesystem of its working directory has that much free, beyond the full need of every running task with a need there and a 2 GB margin. Several builds submitted at once then start as space allows, instead of each checking `df` and all starting together. Status shows each job's need, free space and space set aside, and a job waiting for disk space tells its submitter once. Even an empty pool starts a task only if its need fits in free space.
- Notices the pool sends while a job runs start with `ripsaw: note:`, so a script can tell a wait or a retried attempt from a failure. The `ripsaw: SOLO job` lines keep their form. A job's exit code is still its result.
- The Mac app uses about half the CPU it did: its charts redraw together 30 times a second, and once a second while the window is out of view, and it draws solo bands and grid lines in one pass.

## v0.4.0 — 2026-12-18

- `run --memory-need 6G` starts each task only when that much memory is free, after setting aside what running tasks may still grow into. The pool measures every task, so memory-heavy batches can be submitted at once instead of throttled with a guessed `--max-label`. Status shows each job's need, each task's memory, and free and reserved memory, and a job waiting for memory tells its submitter once.
- Without `--memory-need`, `--memory-max` counts as the need, so the pool sets aside how far every capped task may still grow before it starts another.
- `set --label L --max-label N` now sets a standing limit. It holds later submissions with that label after the current jobs finish, until `--max-label none` removes it, and it can be set before any job exists. Before, the limit ended with the jobs it was set on, so a cancelled job could release a whole batch at once. Standing limits appear in status as `label_limits` and survive `update` and keep an idle pool running, but not a reboot or crash.
- A task killed for memory says why: `memory limit` (its own `--memory-max`), or on delegated Linux `pool out of memory` or `host out of memory` when the kernel took it although it was within its limit. The reason appears as the job's error, in a notice to the submitting client, in status and watch `failures[].error`, in the pool log and the trace. A pool or host kill holds new work for a minute, and status says which ran out (`memory.oom_scope`).
- On Linux `--memory-max` also turns off swap for the attempt, so a task over its limit is stopped instead of paged out. Before, a host with swap let it run on, slowly.
- A solo that cannot bound its wait names the job without a time limit, and status adds `solo.no_limit_job`.

## v0.3.3 — 2026-12-17

- New Job explains on hover why it is off for a remote host: jobs start on this Mac, and other hosts are watched read-only.
- Docs and help text brought up to date: the watch stream's newer fields, the Mac app's themes, sizes and shortcuts, macOS memory limits, and the real `--disk` default.
- The website shows the current app, with new Overview and Vibrant captures.

## v0.3.2 — 2026-12-17

- Small, Medium and Large sizes scale the whole Mac window, not just job rows. ⌘0 returns to Medium, the default.
- The header is one row, so the host switcher no longer overlaps the theme menu.
- Overview is an icon beside the host switcher and opens with ⌘O.
- New Job keeps Apple's blue in every theme.
- The chart's time scale moves in 5% steps and defaults to 50%.

## v0.3.1 — 2026-12-17

- A theme switch recolors everything at once, including the New Job button and the window background.
- ⌘T moves to the next theme.
- Vibrant has a brighter purple and green, shows red among the first three label colors, and keeps its yellow clean.

## v0.3.0 — 2026-12-17

- Five color themes in light and dark: Apple, Vibrant, Forest, Winter and Pastel, chosen from a menu in the header.
- The CPU chart shows its scale on the right again.

## v0.2.12 — 2026-12-17

- The status bar says what the green dot means: connected, the pool's release and how long it has run.

## v0.2.11 — 2026-12-17

- A busy label keeps its area in the CPU chart while one of its tasks is not yet measured.

## v0.2.10 — 2026-12-17

- Nested job rows line up under their label, and a redundant label count is gone.

## v0.2.9 — 2026-12-17

- Overview cards match the host panel and say "free" for spare CPU.

## v0.2.8 — 2026-12-17

- `--memory-max` is enforced on macOS by a memory watchdog.

## v0.2.7 — 2026-12-17

- An Overview popover with a card for every host.
- Brown, mustard and rust colors replaced.

## v0.2.6 — 2026-12-17

- The Mac app updates itself in place with Sparkle.

## v0.2.5 — 2026-12-17

- New work waits during a one-minute memory stall or after an out-of-memory kill.

## v0.2.4 — 2026-12-17

- The side panel shows disk load and stall averages, with its charts on cards.

## v0.2.3 — 2026-12-17

- Job rows say what each job is and name jobs "Job N".
- Fair-share waits say whose turn it is.
- Every count adds up, says each number once and drops zeros; tallies come from Ripsaw's own totals.
- Labels get their own palette, and "available" never exceeds the host's idle CPU.
- Gaps in the live feed are shaded, and disk pacing's automatic mode is called Auto everywhere.

## v0.2.2 — 2026-12-17

- `run --after` holds a job until named jobs finish; a solo can take a share of the CPUs instead of all of them.
- `set --job`, `set --label` and `cancel --waiting` change a running job's limits or drop its waiting tasks.
- A busy pool hands over to a new release at once, keeping stop signals.
- Disk-heavy labels are paced by default on shared pools.
- Job rows open in place, holds are explained in plain words, and the CPU axis counts up in round steps.
- A failed cgroup cleanup fails only that attempt, and Ripsaw says why a job ended early.

## v0.2.1 — 2026-12-16

- The Ripsaw website, an interactive CPU demo and a developer guide.
- New submissions wait during a short pool upgrade instead of failing.
- The host panel shows Ripsaw, Other and Idle CPU, with spare CPU capped by the host's idle time.
- Each job's progress reads as one plain line.
- Linux compaction stalls no longer count as memory pressure.

## v0.2.0 — 2026-12-16

- Per-CPU heatmaps stay continuous when the dashboard stalls.

## v0.1.3 — 2026-12-16

- The SwiftUI Mac dashboard, installed and updated by `ripsaw update`.

## v0.1.2 — 2026-12-16

- Live job progress and Linux host rates in the watch feed.
- A double-counting bug in session CPU scans is fixed.

## v0.1.1 — 2026-12-16

- `ripsaw update` replaces Ripsaw in place at the next idle moment.

## v0.1.0 — 2026-12-16

- First release: one shared pool per user runs command batches within a CPU budget, sized from the host's CPUs, cgroups and quotas.
- Fair sharing across projects, label limits, `--solo` for timing-sensitive jobs, and optional memory ceilings per attempt on Linux.
- Fills free CPU between samples and follows CPU changes without restarting jobs.
- Holds new work on disk and memory pressure while ordinary work keeps moving.
- Delegated Linux cgroups, installs to `~/.local/bin`, and a checked one-command installer.
- Read-only status and watch streams for observers, with queue and launch timing.
- Key scheduling and quota rules proved in Lean and checked against the Go scheduler.
