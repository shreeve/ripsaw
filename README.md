<p align="center">
  <a href="https://shreeve.github.io/ripsaw/"><img src="https://raw.githubusercontent.com/shreeve/ripsaw/main/website/dist/icon.png" width="80" alt="Ripsaw app icon"></a>
</p>

<h1 align="center">Ripsaw</h1>

<p align="center">
  <strong>Many agents. One machine.</strong><br>
  A shared CPU budget for builds, tests, and AI coding agents on macOS and Linux.
</p>

<p align="center">
  <a href="https://shreeve.github.io/ripsaw/">Website</a> ·
  <a href="#install-or-update">Install</a> ·
  <a href="#mac-quick-start">Mac quick start</a> ·
  <a href="#try-it">Try it</a> ·
  <a href="RUNNERS.md">Agent guide</a> ·
  <a href="#commands">CLI reference</a> ·
  <a href="https://github.com/shreeve/ripsaw/releases/latest">Releases</a> ·
  <a href="LICENSE">MIT license</a>
</p>

A build can use six CPUs while compiling, drop to zero while waiting for a file, then use six again. Counting it as one running process misses both extremes. Now imagine three coding agents doing that in separate worktrees.

**Ripsaw decides when the next command can start.** Wrap the command you already use. Ripsaw measures CPU time across its threads and children. When the build goes quiet, another agent’s test can start **before the build exits**. If the build gets busy again, new starts can wait while running commands continue.

```sh
ripsaw run -j api:tests -- go test ./...
```

The first submission starts a shared pool for your user on that host. Other terminals and agents join automatically. Only work you submit to the pool counts against its budget. Each tool keeps control of its own parallelism.

<p align="center">
  <a href="https://shreeve.github.io/ripsaw/#dashboard"><img src="https://raw.githubusercontent.com/shreeve/ripsaw/main/website/dist/assets/progress.webp" alt="Native Mac dashboard showing CPU use by job, how far along each job is, and host activity" width="900"></a><br>
  <em>Optional Mac dashboard with sample data. The CLI runs independently on macOS and Linux.</em>
</p>

## Install or update

### Mac

Ripsaw needs macOS 14 or later, on Apple silicon or Intel. Pick one way. Each puts the same `Ripsaw.app` in your Applications folder, with the `ripsaw` command inside it.

**One-command installer**

```sh
curl -fsSL https://raw.githubusercontent.com/shreeve/ripsaw/main/install.sh | bash
```

**Homebrew**

```sh
brew install --cask shreeve/tap/ripsaw-app
```

**Download.** Get [`Ripsaw.dmg`](https://github.com/shreeve/ripsaw/releases/latest/download/Ripsaw.dmg), open it, and drag Ripsaw to Applications. This way does not put the `ripsaw` command on your path; the other two do. To add it:

```sh
mkdir -p ~/.local/bin && ln -s /Applications/Ripsaw.app/Contents/Helpers/ripsaw ~/.local/bin/ripsaw
```

Releases are signed with a Developer ID and notarized by Apple. Ripsaw checks for updates once a day, and **Check for Updates…** in the Ripsaw menu checks now. An update replaces the app and its command, and moves the pool over with your runs still going. `ripsaw update` does the same from a terminal.

### Mac quick start

After installing, paste this into Terminal (zsh or bash). It starts your local pool, opens the [dashboard](#mac-dashboard) and runs a short demo.

```sh
export PATH="$HOME/.local/bin:$PATH"
ripsaw && open -a Ripsaw && ripsaw run -j demo:batch -n 12 --max 2 --progress -- sleep 2
```

Watch **demo:batch** run up to two tasks at a time. The bar advances as tasks finish. Sleeping tasks use almost no CPU. Keep the terminal open until the demo finishes, then try your own build with `ripsaw run -- make` in a project that uses Make.

**Already have the command from before v0.5.11?** `ripsaw update --app` updates it and the app, and it stays a separate copy that both kinds of update keep current. To have only the one inside the app, quit Ripsaw and run the installer above again. It puts a link where the separate copy was.

### First install

**The command alone, on Linux or macOS.** Skip this step if you installed the Mac app.

Run this once on each host as the user who runs work. The [installer](install.sh) picks the native ARM64 or x86-64 release and installs it in `~/.local/bin`. No Go toolchain or sudo required. On a Mac, end the first line with `| bash -s -- --cli-only`.

```sh
curl -fsSL https://raw.githubusercontent.com/shreeve/ripsaw/main/install.sh | bash
export PATH="$HOME/.local/bin:$PATH"
ripsaw version
ripsaw run -- echo 'Hello from Ripsaw'
```

Keep the PATH line in your shell profile if needed. For an offline install or a pinned version, see [installation options](#installation-options).

**Homebrew.** `brew install shreeve/tap/ripsaw` installs the command on Linux, or by itself on a Mac. Update it with `brew upgrade ripsaw`; `ripsaw update` refuses this kind of install. A pool already running keeps its release until it exits, normally after an idle minute. On a Mac, use this or the `ripsaw-app` cask above, not both. See [contrib/homebrew](contrib/homebrew/README.md).

**From source.** With Go 1.24 or later, `go install github.com/shreeve/ripsaw/cmd/ripsaw@latest` builds the CLI into `$(go env GOPATH)/bin`. Use `ripsaw update` only for installs made by the installer.

## Try it

Run this in a quiet shell. Three commands go to sleep. Check their CPU use, then submit a fourth command while the first three are still alive.

```sh
ripsaw run -j demo:wait -n 3 -- sleep 10 &
sleepers=$!
sleep 1
ripsaw status
ripsaw run -j demo:check -- echo 'The check got a turn.'
wait "$sleepers"
```

Look for three live tasks under `demo:wait` using close to zero CPUs. The check can finish before the sleepers wake. Other runs and pool limits can affect the result. For an isolated test, follow [Check a new installation](RUNNERS.md#check-a-new-installation-in-isolation).

### Work with AI agents

Give each agent its own worktree and the same pool. This example runs one command per terminal, from the relevant project directory.

```sh
ripsaw run -j api:build -- make build
ripsaw run -j web:tests -- npm test
ripsaw run -j api:lint -- make lint
```

The prefix before `:` identifies the project for fairness. Here the build and lint jobs share the API project’s recent CPU history. Use a job name you can recognize in `ripsaw status`. If omitted, the default comes from the project directory and command.

**Suggested `AGENTS.md` entry**

> Use the shared Ripsaw pool for builds and tests. From the project directory, wrap the usual foreground command once with `ripsaw run --` and preserve its flags. Use `-n N` only for independent inputs. If blocked, inspect `ripsaw status --json` and explain the run’s `held` reason. Leave shared settings alone, keep the client connected, and report the exit code.

The [runner guide](RUNNERS.md) includes a complete agent prompt, batch patterns, cancellation rules, and checks for uncertain results.

### Share builds through a jobserver

Three `make -j10` builds admitted in quiet moments can still run 30 compilers at once. With `--jobserver`, drop `-j` and let the pool size each build:

```sh
ripsaw run --jobserver -j app:build -- make
ripsaw run --jobserver -j app:build -- ninja -C out
ripsaw run --jobserver -j app:build -- cargo build --release
```

The command gets a GNU make jobserver in `MAKEFLAGS` and `CARGO_MAKEFLAGS` (`--jobserver-auth=fifo:PATH`). Every jobserver client runs one job for free and takes a token for each extra job. About twice a second the client asks the pool for its available CPUs. While some are spare and nothing queued waits for them, it adds tokens: half the spare CPUs at a time, and only once the build has used the ones it has. While the pool is over budget, or another task waits for a CPU, it takes tokens back as the build returns them. So a build grows into idle CPUs and shrinks when other work arrives, and three builds share the host instead of each running `-j10`. `--jobserver-max N` caps the build at N jobs, its free one included (default: the host's CPUs). The FIFO is private to that one run and removed when the client exits; one left by a killed client is removed by the next `--jobserver` run. Tokens held by a try that was killed (by `-t`, a memory limit or a cancel) come back once none of the run's tasks is live, so a retry gets its share again.

| Tool | Works | Notes |
| --- | --- | --- |
| GNU make 4.4 or newer | yes | Verified with 4.4.1. On macOS install it with Homebrew (`gmake`). |
| GNU make 4.2 and 4.3 | yes | They abort on a FIFO, so Ripsaw passes the jobserver as two inherited file descriptors (`--jobserver-auth=R,W`) when the command is such a make, or is not make while the `make` on `PATH` is. ninja 1.13 reads only the FIFO form, so on such a host it runs without the jobserver. Tested with a stand-in make 4.3. |
| macOS `/usr/bin/make` (3.81) | no | Ignores the FIFO and runs one job at a time. |
| ninja 1.13 or newer | yes | Verified with 1.13.2. Prints `Jobserver mode detected`. |
| cargo, rustc | yes | Verified with cargo 1.98 (Linux) and 1.100 (macOS). Build scripts see `CARGO_MAKEFLAGS`. |

An explicit `-jN` on the command line overrides the jobserver: make warns `-jN forced in submake`. Tokens limit jobs, not memory; keep `--memory-need` for heavy links. `--jobserver` needs the client attached, so it cannot be combined with `--detach`, and only the outermost `ripsaw run` can serve one. An older pool cannot report its CPUs; the build then runs one job at a time and the client says so.

### Batch independent inputs

`-n 12` runs the command **twelve times**. For a single parallel build, submit once and keep its normal flags.

```sh
ripsaw run -j demo:batch -n 12 --progress -- sh -c 'echo "$RIPSAW_INDEX of $RIPSAW_COUNT"'
```

The indices run from 1 through 12 and can finish in any order. Use `--max` to limit live tasks within a submission or `--max-job` across submissions with the same full job name.

### See why work is waiting

```sh
ripsaw status           # current runs, tasks, holds and CPU balance
ripsaw status --json    # match jobs[].id to tasks[].job
ripsaw watch --jsonl    # read-only event stream, Ctrl-C to leave
```

| Observation | What to check |
| --- | --- |
| No running pool | Normal before first use and after one idle minute. Bare `ripsaw` starts or joins a pool. Status, version and watch are passive. `status` says `No pool running; the next ripsaw run starts one.` and exits 0; to wait for a pool, check `"running":true` in `status --json`. |
| Negative balance | A command expanded after launch. New work needs one full token. Existing work continues. |
| Spare tokens, queued run | Check `jobs[].held` for a live limit, a Solo owner, memory pressure or disk pacing. [Wait guide](RUNNERS.md#inspect-a-wait-from-another-terminal) |
| Host busy, pool has capacity | The host includes unrelated processes. `available` is capped by `host_idle`, and `cpu_limit: "host idle"` means outside programs hold the CPUs. An empty pool still starts one task at a time. [Host idle](DESIGN.md#host-idle) |
| Terminal needs to close | An attached run cancels on disconnect. Submit with `--detach` up front and read `result.json` in the returned directory. [Detached runs](RUNNERS.md#work-that-outlives-the-shell) |

The pool numbers in `status --json`:

| Field | Meaning |
| --- | --- |
| `balance` | Budget minus Ripsaw's charge. Unchanged. |
| `charge` | Ripsaw's charge: the higher of its last two readings, unmeasured launches at one each. |
| `host_idle` | The host's idle CPUs, lower of the last two readings, less unmeasured launches. Absent when unread or with `serve --host-idle=false`. |
| `available` | `min(balance, host_idle)`. A start needs 1. |
| `cpu_limit` | `budget` or `host idle` while that term holds starts. |
| `done_total`, `failed_total` | Tasks that exited 0, or failed for good, since this server process started. |

Each run adds `max`, `timeout_ms`, `first_start_ms`, `retried`, `asleep`, `oldest_start_ms`, the sums `finished_n`, `finished_wall_ms`, `finished_cpu_ms` and `fast_exits` over exited attempts, and an ETA range `eta_lo_ms`/`eta_hi_ms` with `eta_reason` (`ok`, `too_few`, `waiting_for_cpu` or `starved`). A run held by `--after` lists the IDs it still waits for in `after`. A draining `solo` adds `oldest_start_ms`, `oldest_job`, `oldest_label` and `oldest_timeout_ms` for the oldest task it waits for, `wait_up_to_ms` (absent if any such task has no `-t`), and `wait`, the line its submitter saw. A partitioned solo adds `cpus`, `others_cpus`, `others_budget` and `moved_tasks`. `jobs[]` lists runs: `id` is the run ID and `label` the job name. [How these are computed](DESIGN.md#per-run-numbers-and-the-eta)

## Mac dashboard

[Install the app](#mac) first. For everyday use, start or join the local pool and open the dashboard with one command.

```sh
ripsaw && open -a Ripsaw
```

Opening the app alone only observes existing pools. An idle pool normally exits after one minute. Your next `ripsaw run` starts it again.

The app uses the command at `~/.local/bin/ripsaw` or from Homebrew if there
is one, and otherwise the one inside itself.

`ripsaw update` replaces the app and the command inside it together. A
command installed by itself also updates an installed app, or adds one with
`--app`. Use `--cli-only` to skip the app for one update. Machines with only
the command stay that way. The updater checks the app's signature, bundle
identifier, version and Git commit before swapping the whole bundle into
place. An open dashboard keeps running until you quit and reopen it.

Use the same account for installation and updates. If you cannot write to
`/Applications`, the installer uses `~/Applications`. To choose another
folder, export `RIPSAW_APPLICATIONS_DIR` with its absolute path in your shell
profile before installing and updating. To remove the app and its command,
run the installer again ending in `| bash -s -- --uninstall`, or
`brew uninstall --cask ripsaw-app`.

### Read the dashboard

- **Stacked** shows measured CPU use by workload. The line tracks the whole host, including programs outside the pool. Gray shows the space between measured workloads and host usage. Hover to inspect a sample. If a task is still waiting for its first CPU measurement or a reading is missing, the pool total can be unavailable even while the host line continues.
- **Heatmap** shows one row per logical CPU across all applications, with the fastest cores at the bottom. On a host with more than one kind of core, an icon marks each kind and a thin line shows how many there are, in both views. Hover to see which CPU a row is and how busy it was. A blank means no measurement. The heatmap cannot identify which run ran on a processor.
- **Time scale** gives the latest minute 20–80% of the chart width (50% by default, in 5% steps) while keeping 15 minutes in view. The dashed line marks the pool budget, which can differ from the logical CPU count.
- **Load** in the side panel is the system's load average over 1, 5, and 15 minutes: threads running or waiting for a CPU. On Linux it also counts threads waiting for a disk. Above the CPU count, work is waiting in line, which [is not the same as losing time](#the-math-finish-the-work-sooner). **Queue** under Disk I/O counts disk requests in progress or waiting.
- **Job rows** group runs with the same job name. A run is one submission, a task is one input, and a worker runs an attempt at that task. `12/12 started` means all tasks have begun. The bar tracks finishes. Select a row for details.

### Watch other hosts

Run the [command install](#first-install) on each Linux host. In a terminal on that host, run `~/.local/bin/ripsaw` to start or join its pool. Linux heatmaps also need Python 3. On the Mac, use an SSH alias with a verified host key and working key or agent authentication.

Open the host picker, choose **+** and enter the alias. Use **⌘1** through **⌘9** to switch hosts. Each active host collects up to 15 minutes of history in memory, even with the window closed. Pause telemetry in the picker without stopping work. Quit the app to stop all observers.

**⌘A** opens an Overview card for every host (in a text field it stays Select All), and **⌘G** switches the CPU chart between Stacked and Heatmap. **⌘=**, **⌘-** and **⌘0** change the size (Small, Medium, Large) and **⌘T** moves to the next color theme. **⌘N** submits a detached run on this Mac. Remote observation is read-only. See the [Mac guide](app/README.md) for setup, keyboard shortcuts and chart behavior.

## Where to run it

| Environment | Best fit |
| --- | --- |
| Mac developer workstation | Multiple terminals and agents sharing local builds, with native process accounting and an optional dashboard. |
| Linux builder or container | Headless runs using the same CLI. Automatic sizing considers visible CPU quotas, CPU sets and affinity. |
| Linux with delegated cgroup v2 | Stronger process-tree accounting and cleanup, kernel CPU weighting between running projects, and optional resource ceilings. [Setup](PLATFORMS.md#start-a-delegated-linux-pool) |

Install on each host where work runs. Each pool makes its own decisions. `run --host` chooses a host at submission and runs the run there over ssh; see [run on other hosts](#run-on-other-hosts). See [Linux and macOS](PLATFORMS.md) for placement, systemd, and platform differences.

## How it works

One process makes every admission decision. One batch is one request with a cursor. A batch of 20,000 tasks has no need for 20,000 processes, goroutines or queue files. Each launched task gets its own process session. Ripsaw measures CPU seconds per wall second across the session or, on a delegated Linux pool, the attempt's entire cgroup.

* **At launch** debit one token immediately. A batch starts with one attempt until the first measurement or completion. During a parallel phase its batch gets at most one more unmeasured launch at a time. Two quieter readings restore normal dispatch even while the parent stays alive.
* **While running** read cumulative CPU time every 100 ms by default. Charge the larger aggregate from the two latest readings of live tasks. A rise counts immediately. A fall needs two readings. A sleeping command has no permanent one-token minimum.
* **During a burst** the balance can go negative. On a ten-CPU host with a budget of eight, six CPUs of compiler work plus four busy tests leaves a balance of −2. Ripsaw holds new launches until at least one token is available. There is no historical debt to repay.
* **On exit** remove that attempt from both readings and dispatch the next eligible task immediately. Short tasks can finish and refill multiple times between measurements.

The project with the least recent CPU time per unit of weight goes first. Within that project the run with the least recent CPU time goes first. On a delegated Linux pool, the same weights also guide the kernel when running projects compete. A project can use spare CPU while its peers sleep. A queued project still needs a token to start. [The admission rules](DESIGN.md) walk through the arithmetic, failure handling and tests.

## The math: finish the work sooner

A full CPU chart is not the goal. Finishing the queue is. Useful work per second is:

```text
CPUs  ×  share of time they are busy  ×  share of that time spent on useful work
```

Too few tasks waste the second term, because CPUs sit idle. Too many waste the third: threads wait in line, caches go cold, the kernel does more switching, and tests time out. Both can show 100% busy.

The **Universal Scalability Law** describes that trade-off. For N tasks at once, throughput relative to one task is:

```text
C(N) = N / (1 + α(N − 1) + βN(N − 1))
```

* **α is contention:** tasks wait their turn for something shared, such as a lock or a disk. It makes the curve level off.
* **β is coherency:** tasks slow each other down by keeping shared state consistent. Its cost grows with the number of *pairs* of tasks, so past a point more tasks get **less** done.

Setting the slope to zero gives the best number of tasks:

```text
N* = √((1 − α) / β)
```

The paper's own example, a WebSphere benchmark with α = 0.18169 and β = 0.00047, peaks near 42 users. Both costs depend on the workload and the machine, so there is no single best number for every job. They have to be measured.

**A long line alone does not lower throughput.** In the paper's basic queueing model, throughput levels off and stays there however long the line gets. It falls only when each task costs more because others are waiting. So watch the CPU time used per finished task, not the load average.

**The end of a batch is a different problem.** The law describes steady work. A batch also has an end, when a few long tasks can run on while other CPUs sit idle, and there the order matters. Graham proved that for independent tasks of known, fixed length on identical CPUs, any order that never leaves a CPU idle while work waits takes less than twice the best possible time, and longest first takes at most 4/3 of it. Real tasks slow each other down, so treat that as a guide, not a guarantee.

**Find it for your job.** Run the same batch at a few limits, such as `--max 12`, `--max 24`, and `--max 48`, and compare the finish times and the CPU time used. Finish times include the end of the batch, so do not fit the curve to them. Repeat each one, since runs vary. If some tasks take much longer than the rest, put them first in the list. If the fastest is below your CPU count, each task is probably parallel inside: cap its own threads or workers, or keep the lower `--max`.

**We measured it, and the obvious fix was slower.** On a 96-CPU Linux host, 192 test tasks of a compiler project, each with its own build and helper programs, pushed the load average past 1,000. Each row is two runs on the otherwise idle host:

| Tasks at once | Order | Finished in | CPU time used | CPU time idle |
|---:|---|---:|---:|---:|
| 96 | as listed | 298 s | 24,882 s | 3,633 s |
| 48 | as listed | 345 s | 23,214 s | 9,724 s |
| 96 | longest first | **286 s** | 24,685 s | 2,733 s |
| 48 | longest first | 294 s | 22,244 s | 5,801 s |

Halving the tasks saved 7% of the CPU time, so the crowd did have a cost. It still finished 16% later, because CPUs sat idle while a few long tasks ran on alone at the end. A high load average shows a line, not lost time. Starting the longest tasks first helped at both limits. This is one workload on one machine, and too few points to fit α and β.

**What Ripsaw does with this.** It starts work only when measured CPU use and the host's idle CPUs leave room, which guards the second term. It does not fit this curve for you, and it cannot take threads away from a task that is already running.

Read more: Jim Holtman and Neil J. Gunther, [Getting in the Zone for Successful Scalability](https://arxiv.org/pdf/0809.2541) (2008), which covers the law, its link to queueing theory, and Amdahl's law as the special case β = 0. R. L. Graham, [Bounds on Multiprocessing Timing Anomalies](https://doi.org/10.1137/0117039) (1969), Theorem 2, has the longest-first result.

## Commands

| Command | Effect |
| --- | --- |
| `run -j project:job -n N -- command` | Run N tasks, numbered 1 through N. Defaults to one task and a job name based on the project directory and command. |
| `run --name TEXT` | Give this run its own name, such as a test case, up to 120 bytes on one line. Status, history, the end of the solo lines and the Mac app's run rows show it; the job, and so learned memory, `--max-job` and the app's grouping, stay shared. |
| `run --ok-exit 1,2,134` | Count these exit codes as success for this run: done, not failed, not retried, and a sample for learned memory. The task's own code is still recorded (history `ok_exits`) and a single task still exits with it. A code the pool produced itself (124 for `-t`, 130 for a cancel, 125 for a failed cleanup, a memory kill, a 137 while the kernel was killing for memory on Linux) stays a failure. A one-task slice or fan-out chunk counts as a batch. Codes 1 to 255; 0 always succeeds. |
| `run --solo` | Wait for current tasks to finish, then run alone in the pool. |
| `run --solo --on 0-3` | On Linux, reserve only CPUs 0-3 for this run. Other runs keep running on the rest. On macOS the solo stays host-wide. |
| `run --after ID` | Queue now, start once run ID has exited, whatever its outcome. Repeat for several runs. |
| `run --max N` | Limit live tasks in this run. No CPUs are set aside. |
| `run --max-job N` | Limit live tasks across all runs with the same job name. |
| `run --memory-max 8G` | Apply a per-attempt memory ceiling on [delegated Linux](PLATFORMS.md#linux-pool-controls) or [macOS](PLATFORMS.md#macos-memory-watchdog). Without `--memory-need` it is also the memory each start waits for. |
| `run --memory-need 6G` | Start each task only when that much memory is free, after what running tasks may still grow into. Once five tasks of the job have run, what they used replaces it; `6G!` pins it. See [memory need](PLATFORMS.md#memory-need). |
| `run --disk-need 5G` | Start each task only when the working directory's filesystem has that much free, beyond what running tasks with a need may still write there and the host's reserve (`set --disk-reserve 15G`, 2 GB unless set). See [disk need](PLATFORMS.md#disk-need). |
| `run --on 6` | Choose an exact CPU list or [named group](PLATFORMS.md#linux-cpu-placement) on Linux. |
| `run --weight N` | Ask for a project weight when its first run arrives, at most the pool's `--max-weight` (4 unless set). The weight holds while the project remains active, unless `set --project` sets one. |
| `run -r N -t 30s` | Retry each failure up to N times behind fresh tasks. Timeout applies to each attempt. Both options default to off. |
| `run --jobserver [--jobserver-max N]` | Give make, ninja or cargo a [jobserver](#share-builds-through-a-jobserver) that follows the pool's spare CPUs. |
| `run --progress` | Print counts and throughput to stderr. |
| `run --host NAME\|auto` | Run on another host from the [host list](#run-on-other-hosts) over ssh. `auto` picks the host with the most CPUs to spare and spreads `-n` over several. |
| `run --index-base B --count-total N` | Number this batch's tasks B+1 onward, with `RIPSAW_COUNT` N, as one slice of a larger batch. |
| `run --job-total N` | Tasks in the whole job, when you submit it as several runs with the same `-j`. The Mac app then shows one bar for the job, such as 7 of 23 done. |
| `hosts [--json]` | One row per host in the host list: CPUs, busy, available, memory to spare, waiting and running tasks, solo, version and tags. |
| `run --detach` | Return a [private output directory](RUNNERS.md#work-that-outlives-the-shell) once accepted. The run survives client exit. Read `result.json` for the actual result. |
| `set` | Change the pool's `--cpus`, `--max`, `--sample`, `--idle`, `--disk`, `--max-weight` or `--solo-gap`. Add `--json` for a machine-readable snapshot. `--idle` is kept in `state.json`: a pool a run starts later exits after it (1m unless set); an explicit `serve --idle` wins. |
| `status` or `status --json` | Inspect an existing pool, including its PID, limits, signed balance, host activity, runs and tasks. Without a pool, which is normal once an idle pool has exited, it prints `No pool running; the next ripsaw run starts one.` and exits 0, and `--json` prints `{"running":false,"client_version":…}`; a pool's status has `"running":true`. |
| [`watch --jsonl`](WATCH.md) | Stream a bounded read-only overview and solo and run completion events. Use `--interval 1s` for a quieter feed. |
| `update [--app \| --cli-only]` | Update the CLI and any installed Mac dashboard. The pool hands over at once. |
| `version` or `--version` | Show this client's build and the current pool's build and PID without starting a pool. |
| `cancel RUN [JOB]` | Cancel a run by the run ID in status. Running tasks are stopped. With a job name, only if the run still belongs to that job. |
| `cancel --waiting RUN [JOB]` | Drop only the run's unstarted tasks. Running tasks finish; the run ends with them. |
| `history [-n N] [--json] [RUN]` | List recently ended runs, newest first, or show one run's full record, without a running pool. See [run history](#run-history). |
| `set --run ID --max N` | Change a run's `--max`. `0` or `none` removes it. Raising starts more at once; lowering stops no task. |
| `set --run ID --memory-need SIZE` | Change a run's `--memory-need`; `SIZE!` pins it. `0` or `none` removes it, so the learned need or `--memory-max` applies. May be combined with `--max`. |
| `set --run ID --last K` | Start no task of the run whose `RIPSAW_INDEX` is above K, to hand the rest to another host. Waiting tasks above K are left out and counted as handed off, not cancelled; tasks above K that already started carry on. Prints the flags that submit exactly the rest elsewhere, `--index-base B -n M --count-total N` (`--json` for an object). `RIPSAW_COUNT` is unchanged; K is absolute and at least the run's `--index-base`. |
| `set --job L --max-job N` | Set a standing `--max-job` for that exact job name. It applies to outstanding and later runs until set to `none`. |
| `set --project P --weight N` | Give project P a standing weight at once, even with runs outstanding. It beats any `run --weight` and is kept across restarts until set to `none`. |
| `serve` | Run in the foreground. Accepts the limits from `set`, `--trace`, `--host-idle=false` and [Linux pool controls](PLATFORMS.md#linux-pool-controls). Idle exit defaults to off. The older `--max-live` spelling remains an alias for `--max` here. |
| `stop` | Stop an idle pool. Refuses while runs remain. |

Each command gets the original working directory and environment, plus `RIPSAW_INDEX`, `RIPSAW_COUNT`, `RIPSAW_TRY`, `RIPSAW_RUN` (the run ID) and `RIPSAW_JOB`, which holds the same run ID and is kept through v0.5.x. By default, standard output and error go directly to the caller, so concurrent output can interleave. Only a connected one-task run inherits stdin. A single task returns its exit code, 124 for timeout, or 128 plus its signal, also when `--ok-exit` lists that code. A batch returns 1 if any task ultimately fails; a task that exits with an `--ok-exit` code has not failed. Use retries only for work safe to repeat.

## Names before v0.5

A project such as `rig` holds jobs (`rig:views`), a job holds runs (run 2621326, one `ripsaw run`), and a run holds tasks. Before v0.5 a job was called a label and a run was called a job. The old flags still work as hidden aliases.

| Before v0.5 | Now |
| --- | --- |
| `run -l NAME`, `--label NAME` | `run -j NAME`, `--job NAME` |
| `run --max-label N` | `run --max-job N` |
| `set --job ID --max N`, `--memory-need SIZE` | `set --run ID ...` |
| `set --label NAME --max-label N` | `set --job NAME --max-job N` |
| `cancel [--waiting] ID [LABEL]`, `history [ID]` | `cancel [--waiting] RUN [JOB]`, `history [RUN]` (same positions) |
| `RIPSAW_JOB` (the run ID) | `RIPSAW_RUN`; `RIPSAW_JOB` keeps the same value through v0.5.x |

`run --max N` (live tasks per run) and `run --after ID` (a run ID) are unchanged. `set --job` decides by the shape of its value: all digits is a run ID, as before, and anything else is a job name.

These stay as they were until v0.6, because scripts read them:

- Every JSON field name in `status --json`, `watch --jsonl`, history and `result.json`. `jobs[]` lists runs: `id` is the run ID and `label` the job name. Others include `tasks[].job` (the run ID), `max_label`, `label_limits`, `job_id` and `omitted_jobs`. New names may be added beside them (`tasks[].run`, history `run`); the old names go in v0.6.
- The JSON `held` values `label limit` (job limit), `job limit` (run limit), `after job N`, `solo job N` and `waiting for ordinary jobs`. The status text shows `job limit`, `run limit`, `after run N`, `solo run N` and `waiting for ordinary runs`.
- The stderr lines `ripsaw: SOLO job N (NAME) <state>` and `ripsaw: detached job N`.
- The history file name `jobs.jsonl`, the wire operation names and the trace keys (`job=`, `label=`).

Status text headers changed: the run table reads `RUN JOB WAITING LIVE DONE FAILED HELD BY`, the task table `RUN TASK TRY PID AGE LATEST CPU`, and the standing limits line `Job limits`.

## Change a run in progress

```sh
ripsaw set --run 704 --max 4          # let run 704 run four tasks at once
ripsaw set --run 704 --max none       # remove its limit
ripsaw set --run 704 --memory-need 1G # its tasks need 1G, not their 8G --memory-max
ripsaw set --job app:test --max-job 2
ripsaw set --project rig --weight 8   # rig's next starts come first, now
ripsaw cancel --waiting 704 app:test  # drop what has not started; let the rest finish
```

`set --run` changes one run's `--max` or `--memory-need` in place, or both at once. A higher limit starts more tasks on the next scheduling pass. A lower one never stops a task: new starts wait until the live count drops below it. It is refused for an unknown or finished run. Status (`jobs[].max`, `max_label`), the watch feed and `result.json` (`max`, `max_label`) show the current value, and the run's own client gets a notice.

A new `--memory-need` takes effect on the next scheduling pass too: a lower need starts waiting tasks at once if they now fit, so a run whose `--memory-max` far exceeds its real use need not be cancelled and resubmitted. The run's running tasks set aside memory by the new need at once. A need above the run's `--memory-max` is refused, since a task can never use it. Like a submitted need, it gives way to the [learned need](PLATFORMS.md#memory-need) once the job has one, unless pinned with a trailing `!` (`--memory-need 2G!`); the reply says so. Status (`jobs[].memory_need_bytes`, `memory_need_source`) and `result.json` (`memory_need_bytes`) show the need in force.

`set --project` gives a project a standing weight. It applies at once to the project's outstanding runs, its cgroup's `cpu.weight` on delegated Linux, and later submissions, and it beats any `run --weight`. The project's recent CPU time is rescaled as for a new batch, so it neither jumps the queue nor stalls: its next starts follow the new weight within a few seconds. `--weight none` returns the weight to the project's submissions. A submitted `--weight` is clamped to `set --max-weight N` (default 4), so no submitter can take most of a shared host by asking; the host owner raises the limit or sets project weights. Standing weights, `--max-weight` and `--solo-gap` are kept in `state.json` beside the pool's socket, so they survive restarts and updates. Status shows a `Project weights` line with each standing weight and each clamped request, and JSON adds `project_weights`, `max_weight` and `jobs[].requested_weight`.

`set --job` sets a standing limit for that exact job. It replaces `--max-job` on every outstanding run with the job and also holds later submissions, after those runs finish. A later submission can ask a lower `--max-job` while it is outstanding; a higher one is capped. `--max-job none` removes the standing limit and the outstanding runs' values. A job with no outstanding run is accepted, and the reply says the limit applies to later submissions, so check the spelling. Status lists standing limits (`label_limits`, and a `Job limits` line).

Standing limits are kept in `state.json`, so they survive `ripsaw update`, a reboot and a crash, and last until set to `none`: remove yours when the work is done. An idle pool with one does not exit.

`cancel --waiting` drops the unstarted tasks and queued retries, and a running task that fails is not retried. Running tasks continue to completion. The command prints, for example, `ripsaw: 12 waiting tasks of run 704 cancelled; 6 running continue`, and the run's attached client prints the same line as a notice, `ripsaw: note: 12 waiting tasks…`. Dropped tasks count as **cancelled**, never as finished or failed: `jobs[].cancelled` in status, `withdrawn` and `cancelled` in the watch feed, `cancelled` in `result.json`. When the last running task exits, the client prints `ripsaw: cancelled: 6 done, 0 failed, 12 cancelled` and exits 130, or 1 if a running task failed.

## Run history

Every run that ends, succeeded, failed or cancelled, leaves one JSON line in `jobs.jsonl` beside the pool's socket (`$RIPSAW_HOME`, or `ripsaw` in your user cache directory), so it outlives an idle pool. The record holds the run ID, job name, command, working directory, submit, first start and end times, task counts, outcome, exit code and reason, the submitting client's PID, for a cancellation the PID and directory of the client that ran `cancel`, and the largest memory peak of its tasks and their p90 (`memory_peak`, `memory_p90`). It never holds the environment. `ripsaw history` lists the last 20 runs under the header `RUN OUTCOME ENDED JOB DIR COMMAND`: run ID, outcome, end time, job name, directory and the start of the command. `ripsaw history 704` prints one run's full record, starting `run 704 (NAME) outcome, exit C`, `-n` shows more, and `--json` prints the records as stored: `id` is the run ID and `label` the job name, and `run` repeats the run ID. The first start and end time bound when a run ran, so two runs that ran at once can be told apart afterwards; a run cancelled before any task started has no start. Run IDs restart with the pool, so an ID shows its newest run unless `-n` asks for more. Past 4 MB the file moves to `jobs.jsonl.1`, replacing the older one. A record that cannot be written is dropped and never delays work. It also holds the run's `weight`, `solo` for a solo run, and `waits_ms`, how long the run had tasks waiting for each reason in status's words, read once a second: `history RUN` shows `waited for  memory turn 2m10s, cpu 4s`.

## Adjust a running pool

The defaults follow measured CPU use. If you want to change a limit while work is running, use the same binary from any terminal.

```sh
ripsaw set --cpus 4       # set the pool budget to four CPU equivalents
ripsaw set --cpus auto    # resume automatic sizing without restarting workers
ripsaw set --max 12       # allow at most twelve live commands across runs
ripsaw set --max 0        # return to automatic concurrency
ripsaw status --json
```

`set` starts a pool if needed. Only supplied fields change, together in one operation. Lowering a limit pauses new starts as needed. Running tasks keep their PIDs and the queue keeps its place. Raising a limit can release queued work immediately. CPU measurement stays active even with a fixed concurrency limit.

Settings last for the life of that pool, except `--max-weight`, `--solo-gap` and `--disk-reserve`, which are kept for later pools. Use `set --idle 0` to keep it alive until stopped. For foreground diagnostics, start `ripsaw serve --trace` when no pool is running.

## When storage is busy

A command can saturate a drive while using a fraction of a CPU. Ripsaw reports
storage pressure separately. Shared pools start with `--disk auto`: after
repeated stalls with matching traffic, Ripsaw spaces out further starts under
the same job. `ripsaw set --disk observe` reports stalls without delaying
work; an isolated pool (`RIPSAW_HOME`) observes by default. Active commands keep their CPU and I/O settings. Other jobs
remain eligible.

Look for `disk I/O` in `ripsaw status`. The report names the participating
runs, the measured delay and the time to the next trial. A busy disk alone
does not establish a queue delay. [How it works](DESIGN.md#disk-io) covers
the evidence, limitations and recovery rules.

## Give a benchmark the pool

Ordinary runs start as soon as capacity permits. For measurements that need a quiet pool, request a solo run explicitly.

```sh
ripsaw run --solo --why "compare timings" -t 5m -j perf:timing -- go test -run '^$' -bench . ./...
```

When a solo request takes its turn, it **pauses new starts for other runs**. Running tasks finish naturally, even if they're asleep. Once they have all exited, the solo run gets the pool through its last attempt. A solo batch can use several CPUs. Add `--max 1` to run its tasks one at a time.

Connected callers waiting behind it get notices on stderr, even without `--progress`. The command's stdout stays clean. `status` names the run holding the pool and shows whether it is waiting, draining or active. Include `--why "compare compiler timings"` to explain the pause in notices and status.

```text
ripsaw: SOLO job 7 (perf:timing) draining. New starts paused until 2 running tasks finish.
ripsaw: SOLO job 7 (perf:timing) active. Only this job may start tasks.
ripsaw: SOLO job 7 (perf:timing) ended. Normal scheduling resumed.
```

These lines, and `ripsaw: detached job N`, keep the word "job" until v0.6 because scripts match them. Here `perf:timing` is the job name and `7` the run ID.

If the solo must wait for running work, the submitter hears so at once, with the worst case taken from each task's `-t`:

```text
ripsaw: note: solo waits for 2 running tasks; oldest is emdb:test run 525, running 34m, limit 150m (may wait up to 1h56m)
```

A task without `-t` gives no bound (`no time limit`). `status --json` carries the same line in `solo.wait`.

Solo requests run in arrival order. When one that ran on the whole pool ends while ordinary work waits, an **interlude** opens: ordinary runs run as usual, and the next solo may not take the pool until it ends, after `max(30s, run × gap / (1 − gap))` where run is the solo's own run time and gap is `set --solo-gap` (25% unless set). So back-to-back solos leave ordinary work at least that share of the time. The interlude ends early once no ordinary run could use it: runs held by `--max`, `--max-job`, memory, disk space or `--after` don't hold the next solo. Every ordinary run waiting when the solo ended still gets at least one start before the next solo takes over; new arrivals cannot extend that turn. `set --solo-gap 0` keeps only those turns. A partitioned solo opens no interlude. Status shows `SOLO job 9 (perf:timing) waits for the interlude (2m14s left) so other work can run.` and, in JSON, `solo.state` `waiting` with `solo.interlude_ms`. A long-running task can delay a solo run, and a long solo run can delay everyone else. Use `cancel ID` to withdraw a request or end a run. A timeout (`-t`) applies to each running attempt. Solo access covers only commands in the same pool. Other programs can still affect timings.

### Reserve some CPUs instead of the pool

On Linux, a timing run that needs a few quiet CPUs need not stop the host:

```sh
ripsaw run --solo --on 0-3 --why "bench" -t 10m -j perf:timing -- ./bench
```

The solo runs pinned to CPUs 0-3. While it holds its turn, other runs start pinned to the remaining CPUs, and **Ripsaw moves other projects' running tasks off 0-3 without asking them**, by changing each thread's affinity. The solo waits only for tasks it cannot move: those started with their own `--on` overlapping 0-3, or with a thread the kernel refuses to re-pin. Other runs share the budget less the four reserved CPUs. When the solo ends, moved tasks get the reserved CPUs back. Notices and status name the CPUs:

```text
ripsaw: SOLO job 7 (perf:timing) on CPUs 0-3 active. Only this job may start tasks on those CPUs. Other jobs keep running on CPUs 4-21.
```

macOS has no CPU pinning, so `--solo --on` there keeps the whole pool, and its notice says `on all CPUs (--on 0-3 needs Linux)`. A list covering every pool CPU is host-wide too. Other programs, interrupts and shared caches can still affect timings on the reserved CPUs. [Partitioned solo](DESIGN.md#partitioned-solo)

## Run after another run

```sh
id=$(ripsaw run --detach -j app:build -- make 2>&1 >/dev/null | sed -n 's/^ripsaw: detached job //p')
ripsaw run --after "$id" -j app:test -- make test
```

The second run is accepted and queued at once. Status shows it held as `after run N` (`after job N` in JSON `held`) until every attempt of run N has exited, retries included. It starts then **even if run N failed or was cancelled**; the client prints which, and a detached run's `result.json` lists each prerequisite's `outcome` and `code` under `after`. Check that yourself if the second run must not run after a failure. An ID the pool never issued is an error at submission. A run that already finished is not waited for, and the client says how it ended if the pool still remembers. Run IDs restart when a pool restarts, so use `--after` within one pool's lifetime. `--after` works with `-n`, `--detach` and `--solo`; a solo waiting for its prerequisite does not hold the pool.

## Run on other hosts

The host list is `~/.config/ripsaw/config.json`, the same file the [Mac dashboard](#watch-other-hosts) keeps. Each target has a `name` and an `ssh` alias, except the local host, which comes first with `"local": true`. These optional fields steer placement:

```json
{"targets": [
  {"name": "pop", "local": true},
  {"name": "pup", "ssh": "pup", "tags": ["zfs", "real-disk"]},
  {"name": "dude", "ssh": "dude.local", "root": "~/Data/Ripsaw/runs", "env": "~/Data/Ripsaw/env.sh"}
]}
```

| Field | Meaning |
| --- | --- |
| `tags` | Labels for `--tag`. Every host also carries its OS and architecture as Go names it: `linux`, `darwin`, `amd64`, `arm64`. |
| `root` | Where placed work runs when the caller's directory is missing there. |
| `env` | A file the remote shell sources first, for example to put tools on `PATH`. |
| `ripsaw` | The remote executable. Defaults to `~/.local/bin/ripsaw`. |
| `paused` | `ripsaw hosts` skips the host and `--host auto` never picks it. |

`ripsaw hosts` asks every host at once, over `ssh -o BatchMode=yes` with a 5 s connect timeout and 10 s in all. A host without a running pool shows as `idle` and offers all its CPUs. One ssh cannot reach shows as `unreachable`.

```sh
ripsaw run --host pup -- make test         # run there, stream output, return its exit code
ripsaw run --host auto --tag linux -- make # the Linux host with the most CPUs to spare
ripsaw run --host auto -n 2000 -- ./case.sh # spread a batch over every host with room
```

**`--host NAME`** runs the same `ripsaw run` on that host and returns its exit code. The remote command runs in the caller's directory if the host has the same path, else the same path under the remote home, else `root`. `--dir D` names the remote directory instead; a relative or `~/` path starts from the home directory, on this host too. The source tree and tools must already be there: Ripsaw copies nothing. The remote run follows the connection: if the caller exits or ssh drops, the remote client leaves and its pool cancels the run, as for any attached client. Stdin is not forwarded. Add `--detach` for remote work that must outlive the connection; its output stays on that host.

**`--host auto`** asks every host and keeps those that are reachable, not paused, not held by a host-wide solo and carry every `--tag`. A run with `--memory-need`, or else `--memory-max`, also needs that much memory to spare there. The best host has the most available CPUs less waiting tasks; the local host gets one CPU of credit, so a remote host must be clearly better. stderr names the choice. If memory alone rules out every host, the run queues on the host with the most to spare. `auto` never chooses for `--solo`, `--after` or `--on`, which name one host's runs or CPUs: name the host.

**`-n N --host auto`** spreads the batch over every eligible host with CPUs to spare (or the best one). The tasks go out in chunks of about N / (hosts × 4); each host runs two chunks at a time and asks for the next as one finishes, so faster hosts take more. Each chunk is a `ripsaw run` there with `--index-base` and `--count-total`, so `RIPSAW_INDEX` and `RIPSAW_COUNT` keep their meaning across the whole batch. Output arrives a line at a time; stderr lines carry the host's name. At the end each host gets a summary line. The exit code is 0 only if every chunk succeeded, else the first failed chunk's code: 1 for a failed task, since a chunk is part of a batch even when it holds one task. A host that fails before its pool admits a chunk (unreachable, an older ripsaw, no such directory, an unreadable env file) gets no more chunks, and the chunk goes to another host, so a host that fails fast cannot swallow the batch; its summary line says it was left out. If every host refuses, the first refusal's code is the batch's. A host whose connection drops gets no more chunks. If the chunk had certainly not started, another host takes it. Otherwise its tasks may have run, so by default it counts as failed and is not run again; the summary names its `RIPSAW_INDEX` range and the flags that rerun just that part (`--index-base`, `-n`, `--count-total`, with `--host NAME`). With `-r N` you have said tasks may run again, so another host takes the lost chunk, at most N times per chunk; if no host is left, it counts as failed. Each host that takes it applies `-r N` to its tasks afresh. **The lost host may still be running the same tasks when the rerun starts:** it stops them once its sshd notices the break, which can take long if the network failed (`ClientAliveInterval` in its `sshd_config` bounds it). Use `-r` with `--host auto` only for tasks that can run twice at once, and check the lost host before you rerun by hand. A host whose pool predates v0.5.0 cannot take a share (`--index-base`) and is left out of a fan-out, with a note. `--max` limits one run, and each chunk is its own run, so a fan-out refuses it: name the host, or use `--max-job`, which applies on each host. Chunks on this host stop with the client, even after `kill -9`, as remote ones do.

## Scope and limits

* The budget is a soft admission target in logical CPUs. Automatic sizing considers the CPU count and Go's parallelism setting. On Linux it also checks affinity, effective CPU sets and visible cgroup v2 quotas. The optional `demand` reading estimates threads waiting for CPU. Work outside the pool still competes for the same hardware.
* For a CPU budget of N, the pool normally allows 4N live commands. If those include confirmed sleepers, other runs can use up to N additional places while memory pressure is known to be normal and tokens are available. The absolute automatic limit is 5N. A positive `set --max` or `serve --max` sets a fixed ceiling instead. These bounds count root commands only.
* A macOS memory warning allows ordinary work to continue. Critical pressure or high Linux memory stalls prevent additional starts until conditions improve or the pool empties. `status --json` shows the [memory reading and recovery rules](DESIGN.md#memory-pressure). The pool does not reserve predicted memory for future work.
* Ripsaw supervises foreground commands. A disconnect cancels the run unless you explicitly submit with `--detach`. A nested single command inherits the current session. Submit batches at the top level. With session accounting, creating a new session or process group can escape measurement or cleanup. With cgroup accounting, changing sessions keeps the command inside the attempt. Avoid daemonizing commands.
* The queue lives in memory. A pool crash loses queued work and may leave running commands. There is no automatic replay. Use a private directory with mode 0700 in `RIPSAW_HOME` for an isolated pool. The default is under your user cache directory.

## Update to the latest release

```sh
ripsaw update
```

Run this on each host as the installing user, outside any Ripsaw task.
Leave `RIPSAW_HOME` unset to reach the shared pool. The command updates
the executable you invoked to the latest stable release, then the pool
**hands over to it at once**, busy or idle. Queued tasks, running tasks,
connected and detached runs, retries, solo turns, settings and run numbers
all carry over. The pool keeps its socket and PID. Connected clients keep
their connection and get their usual result and exit code. Observers
reconnect. No running pool means the next launch uses the new executable.

Before switching, the new executable checks the pool's saved state. If the
check fails, the pool keeps serving everything on the old version and the
command prints why. `status --json` shows it in `update_error`.

A pool older than v0.2.2 can only switch when idle. For that one update the
command returns once the pool accepts it, and the pool switches at its first
idle moment. `ripsaw update --drain 2m` holds new submissions at the client
for up to two minutes while it empties. Continuous work can defer that
switch, so a busy host may need a planned restart once.

```sh
ripsaw version
ripsaw status --json    # when a pool is running
```

`Client` and `Pool` show the two Git commits. `Release` identifies the installed
client. While an idle switch is pending on an older pool, the Pool line names the target.
JSON reports `client_release`, `pool_release` and, during such a wait,
`pending_release`. On an idle laptop, `Pool   not running` is normal.

### Upgrade from v0.1.0 or a source build

The command requires a release installation starting at v0.1.1.
For an older version or a development build, run the first-install command again.
The installer replaces only the file. An on-demand pool will exit naturally
and pick up the new binary on its next start.

For a persistent pool, pause submissions, let all runs finish, then run
`ripsaw stop`. A busy refusal means wait and retry. After a successful stop,
start the [Linux user service](PLATFORMS.md#use-a-persistent-linux-user-service)
with `systemctl --user start ripsaw.service` if you use it. Reapply any
temporary settings after this one-time manual restart. Check
`ripsaw version` again. Future releases use `ripsaw update`.

### Installation options

<details>
<summary>Pin a version, install offline, verify a download or uninstall</summary>

```sh
url=https://raw.githubusercontent.com/shreeve/ripsaw/main/install.sh
curl -fsSL "$url" | bash -s -- v0.2.0
```

Pin the same tag on multiple machines. To roll back, install the previous
tag and follow the manual idle handoff above. The update command refuses
downgrades. To change the destination, use
`curl -fsSL "$url" | BIN="$HOME/bin" bash`.

The [installer](install.sh) checks SHA-256, stages the executable on the
destination filesystem, checks its embedded tag and commit, then renames
it into place. With a recent authenticated GitHub CLI it also verifies
build provenance against this repository, release workflow and tag.
Verification failure stops the install. Use `RIPSAW_REQUIRE_PROVENANCE=1 bash`
on the right of the pipe to require that check even when `gh` is missing.
The same option works with `RIPSAW_REQUIRE_PROVENANCE=1 ripsaw update`.

For an offline install, download the matching archive and checksums from
[Releases](https://github.com/shreeve/ripsaw/releases). Match `shasum -a 256`
or `sha256sum` against `ripsaw-<tag>-checksums.txt` before extracting.
Run `./install.sh` inside the extracted directory. You can also run the
binary from that directory. The Linux service unit is optional.

A pinned version and an offline install are the command alone, on a Mac too.
On a Mac the installer checks the app's Developer ID and Apple's
notarization. `RIPSAW_REQUIRE_PROVENANCE=1` adds the checks above.

To uninstall, drain all pools and retire any managed service first. Run
`curl -fsSL "$url" | bash -s -- --uninstall`. It removes the command, and on
a Mac the app, and preserves configuration and run data.

</details>

## Development

Use Go 1.24 or later on Linux or macOS. The native macOS meter needs the
Command Line Tools. The Go build has no third-party modules.

```sh
go build -o bin/ripsaw ./cmd/ripsaw
go vet ./...
go test -race ./...
```

Reproduce the busy-to-idle transition in a private test pool with Go. The test checks that a second command waits during a burst and finishes while the original parent is still alive. It repeats the transition with the same parent.

```sh
go test -count=1 -v -run '^TestFanOut$' ./cmd/ripsaw
```

For the [SwiftUI app](app/README.md#build-from-source), use full Xcode on a Mac. To see the dashboard without running work, [launch the built-in preview](app/README.md#native-design-review) with synthetic data.

The [website](website/README.md) uses Rip and Tailwind. GitHub Pages publishes the committed static build independently of the native release workflow.

For [release builds](.github/workflows/release.yml), a `vX.Y.Z` tag runs
the test suite, builds and tests four native archives and `Ripsaw.dmg`, and
leaves them in a draft release with their checksums and build attestations.
A manual workflow run builds test archives without a release. The owner cuts
a release from the Homebrew tap with `release/release ripsaw X.Y.Z`, the same
script as for the other Mac apps. It pushes the tag, waits for that build,
checks the files, publishes them and updates Homebrew. Add the release's
section to [CHANGELOG.md](CHANGELOG.md) first: it becomes the release notes on
GitHub and in the Mac app's update window. From a clean checkout, run
`scripts/package-release.sh v0.0.1` and pass the resulting tarball to
`scripts/test-install.sh` to exercise upgrades in a temporary home.

The policy in [internal/pool](internal/pool) takes explicit times and readings. [internal/meter](internal/meter) supplies platform data. [internal/cgroup](internal/cgroup) reads CPU limits and manages delegated Linux workers. [cmd/ripsaw](cmd/ripsaw) owns execution, the private Unix socket and the terminal.

A separate [Lean 4 model](lean) checks admission, refunds, memory pressure, solo access and the tradeoff between bounded concurrency and idle capacity. CI also compares the Go scheduler with cases generated from those definitions. Lean is optional for Go development.

## License

Ripsaw is released under the [MIT license](LICENSE). Copyright (c) 2026 Steve Shreeve.
