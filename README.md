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
ripsaw run -l api:tests -- go test ./...
```

The first submission starts a shared pool for your user on that host. Other terminals and agents join automatically. Only work you submit to the pool counts against its budget. Each tool keeps control of its own parallelism.

<p align="center">
  <a href="https://shreeve.github.io/ripsaw/#dashboard"><img src="https://raw.githubusercontent.com/shreeve/ripsaw/main/website/dist/assets/progress.webp" alt="Native Mac dashboard showing CPU use by workload, three job progress bars and host activity" width="900"></a><br>
  <em>Optional Mac dashboard with sample data. The CLI runs independently on macOS and Linux.</em>
</p>

## Install or update

### Mac quick start

On macOS 14 or newer, paste this whole block into Terminal (zsh or bash). It installs the CLI and [dashboard](#mac-dashboard), starts your local pool, opens Ripsaw and runs a short demo. No Go, Xcode or project checkout required.

```sh
export PATH="$HOME/.local/bin:$PATH"
(
  set -eo pipefail
  curl -fsSL https://raw.githubusercontent.com/shreeve/ripsaw/main/install.sh | bash
  ripsaw update --app
  ripsaw
  open "${RIPSAW_APPLICATIONS_DIR:-/Applications}/Ripsaw.app"
  ripsaw run -l demo:batch -n 12 --max 2 --progress -- sleep 2
)
```

Watch **demo:batch** run up to two tasks at a time. The bar advances as tasks finish. Sleeping tasks use almost no CPU. Keep the terminal open until the demo finishes, then try your own build with `ripsaw run -- make` in a project that uses Make.

**Already installed?** Quit the dashboard before updating. With CLI v0.1.3 or newer, paste this to update both components, start or join the pool and reopen the window. For v0.1.1 or v0.1.2, run `~/.local/bin/ripsaw update` first.

```sh
export PATH="$HOME/.local/bin:$PATH"
ripsaw update --app && ripsaw && open "${RIPSAW_APPLICATIONS_DIR:-/Applications}/Ripsaw.app"
```

### First install

**CLI only on Linux or macOS.** Skip this step if you used the Mac quick start.

Run this once on each host as the user who runs jobs. The [installer](install.sh) picks the native ARM64 or x86-64 release and installs it in `~/.local/bin`. No Go toolchain or sudo required.

```sh
curl -fsSL https://raw.githubusercontent.com/shreeve/ripsaw/main/install.sh | bash
export PATH="$HOME/.local/bin:$PATH"
ripsaw version
ripsaw run -- echo 'Hello from Ripsaw'
```

Keep the PATH line in your shell profile if needed. For an offline install or a pinned version, see [installation options](#installation-options).

**Homebrew.** Each release also carries a formula, `ripsaw.rb`: `curl -fsSLO https://github.com/shreeve/ripsaw/releases/latest/download/ripsaw.rb && brew install --formula ./ripsaw.rb`. Update a Homebrew install with `brew upgrade`, not `ripsaw update`. See [contrib/homebrew](contrib/homebrew/README.md).

**From source.** With Go 1.24 or later, `go install github.com/shreeve/ripsaw/cmd/ripsaw@latest` builds the CLI into `$(go env GOPATH)/bin`. Use `ripsaw update` only for installs made by the installer.

## Try it

Run this in a quiet shell. Three commands go to sleep. Check their CPU use, then submit a fourth command while the first three are still alive.

```sh
ripsaw run -l demo:wait -n 3 -- sleep 10 &
sleepers=$!
sleep 1
ripsaw status
ripsaw run -l demo:check -- echo 'The check got a turn.'
wait "$sleepers"
```

Look for three live tasks under `demo:wait` using close to zero CPUs. The check can finish before the sleepers wake. Other jobs and pool limits can affect the result. For an isolated test, follow [Check a new installation](RUNNERS.md#check-a-new-installation-in-isolation).

### Work with AI agents

Give each agent its own worktree and the same pool. This example runs one command per terminal, from the relevant project directory.

```sh
ripsaw run -l api:build -- make build
ripsaw run -l web:tests -- npm test
ripsaw run -l api:lint -- make lint
```

The prefix before `:` identifies the project for fairness. Here the build and lint jobs share the API project’s recent CPU history. Use a label you can recognize in `ripsaw status`. If omitted, the default comes from the project directory and command.

**Suggested `AGENTS.md` entry**

> Use the shared Ripsaw pool for builds and tests. From the project directory, wrap the usual foreground command once with `ripsaw run --` and preserve its flags. Use `-n N` only for independent inputs. If blocked, inspect `ripsaw status --json` and explain the job’s `held` reason. Leave shared settings alone, keep the client connected, and report the exit code.

The [runner guide](RUNNERS.md) includes a complete agent prompt, batch patterns, cancellation rules, and checks for uncertain results.

### Share builds through a jobserver

Three `make -j10` builds admitted in quiet moments can still run 30 compilers at once. With `--jobserver`, drop `-j` and let the pool size each build:

```sh
ripsaw run --jobserver -l app:build -- make
ripsaw run --jobserver -l app:build -- ninja -C out
ripsaw run --jobserver -l app:build -- cargo build --release
```

The command gets a GNU make jobserver in `MAKEFLAGS` and `CARGO_MAKEFLAGS` (`--jobserver-auth=fifo:PATH`). Every jobserver client runs one job for free and takes a token for each extra job. About twice a second the client asks the pool for its available CPUs. While some are spare and nothing queued waits for them, it adds tokens: half the spare CPUs at a time, and only once the build has used the ones it has. While the pool is over budget, or another task waits for a CPU, it takes tokens back as the build returns them. So a build grows into idle CPUs and shrinks when other work arrives, and three builds share the host instead of each running `-j10`. `--jobserver-max N` caps the build at N jobs, its free one included (default: the host's CPUs). The FIFO is private to that one run and removed when the client exits; one left by a killed client is removed by the next `--jobserver` run.

| Tool | Works | Notes |
| --- | --- | --- |
| GNU make 4.4 or newer | yes | Verified with 4.4.1. On macOS install it with Homebrew (`gmake`). |
| macOS `/usr/bin/make` (3.81) | no | Ignores the FIFO and runs one job at a time. |
| ninja 1.13 or newer | yes | Verified with 1.13.2. Prints `Jobserver mode detected`. |
| cargo, rustc | yes | Verified with cargo 1.98 (Linux) and 1.100 (macOS). Build scripts see `CARGO_MAKEFLAGS`. |

An explicit `-jN` on the command line overrides the jobserver: make warns `-jN forced in submake`. Tokens limit jobs, not memory; keep `--memory-need` for heavy links. `--jobserver` needs the client attached, so it cannot be combined with `--detach`, and only the outermost `ripsaw run` can serve one. An older pool cannot report its CPUs; the build then runs one job at a time and the client says so.

### Batch independent inputs

`-n 12` runs the command **twelve times**. For a single parallel build, submit once and keep its normal flags.

```sh
ripsaw run -l demo:batch -n 12 --progress -- sh -c 'echo "$RIPSAW_INDEX of $RIPSAW_COUNT"'
```

The indices run from 1 through 12 and can finish in any order. Use `--max` to limit live tasks within a submission or `--max-label` across submissions with the same full label.

### See why work is waiting

```sh
ripsaw status           # current jobs, tasks, holds and CPU balance
ripsaw status --json    # match jobs[].id to tasks[].job
ripsaw watch --jsonl    # read-only event stream, Ctrl-C to leave
```

| Observation | What to check |
| --- | --- |
| No running pool | Normal before first use and after one idle minute. Bare `ripsaw` starts or joins a pool. Status, version and watch are passive. |
| Negative balance | A command expanded after launch. New work needs one full token. Existing work continues. |
| Spare tokens, queued job | Check `jobs[].held` for a live limit, a Solo owner, memory pressure or disk pacing. [Wait guide](RUNNERS.md#inspect-a-wait-from-another-terminal) |
| Host busy, pool has capacity | The host includes unrelated processes. `available` is capped by `host_idle`, and `cpu_limit: "host idle"` means outside programs hold the CPUs. An empty pool still starts one task at a time. [Host idle](DESIGN.md#host-idle) |
| Terminal needs to close | An attached job cancels on disconnect. Submit with `--detach` up front and read `result.json` in the returned directory. [Detached jobs](RUNNERS.md#work-that-outlives-the-shell) |

The pool numbers in `status --json`:

| Field | Meaning |
| --- | --- |
| `balance` | Budget minus Ripsaw's charge. Unchanged. |
| `charge` | Ripsaw's charge: the higher of its last two readings, unmeasured launches at one each. |
| `host_idle` | The host's idle CPUs, lower of the last two readings, less unmeasured launches. Absent when unread or with `serve --host-idle=false`. |
| `available` | `min(balance, host_idle)`. A start needs 1. |
| `cpu_limit` | `budget` or `host idle` while that term holds starts. |
| `done_total`, `failed_total` | Tasks that exited 0, or failed for good, since this server process started. |

Each job adds `max`, `timeout_ms`, `first_start_ms`, `retried`, `asleep`, `oldest_start_ms`, the sums `finished_n`, `finished_wall_ms`, `finished_cpu_ms` and `fast_exits` over exited attempts, and an ETA range `eta_lo_ms`/`eta_hi_ms` with `eta_reason` (`ok`, `too_few`, `waiting_for_cpu` or `starved`). A job held by `--after` lists the IDs it still waits for in `after`. A draining `solo` adds `oldest_start_ms`, `oldest_job`, `oldest_label` and `oldest_timeout_ms` for the oldest task it waits for, `wait_up_to_ms` (absent if any such task has no `-t`), and `wait`, the line its submitter saw. A partitioned solo adds `cpus`, `others_cpus`, `others_budget` and `moved_tasks`. [How these are computed](DESIGN.md#per-job-numbers-and-the-eta)

## Mac dashboard

Use the [Mac quick start](#mac-quick-start) for installation. For everyday use, start or join the local pool and open the dashboard with one command.

```sh
"$HOME/.local/bin/ripsaw" && open "${RIPSAW_APPLICATIONS_DIR:-/Applications}/Ripsaw.app"
```

Opening the app alone only observes existing pools. An idle pool normally exits after one minute. Your next `ripsaw run` starts it again.

If you have a v0.1.1 or v0.1.2 CLI, run `ripsaw update` first to get
the command that understands `--app`. Once the app is installed, plain
`ripsaw update` keeps both the CLI and the app current. CLI-only machines
stay CLI-only. Use `--cli-only` to skip an installed app for one update.

The Mac archive contains both components. The updater checks the app's
signature, bundle identifier, version and Git commit before swapping the
whole bundle into place. An open dashboard keeps running until you quit
and reopen it. The app is ad hoc signed and has no Apple notarization.

Use the same account for installation and updates. If you cannot write to
`/Applications`, create `~/Applications` and export
`RIPSAW_APPLICATIONS_DIR="$HOME/Applications"` in your shell profile before
installing and updating. Open the app from that folder. To remove just
the dashboard, quit it and move Ripsaw.app to the Trash.

### Read the dashboard

- **Stacked** shows measured CPU use by workload. The line tracks the whole host, including programs outside the pool. Gray shows the space between measured workloads and host usage. Hover to inspect a sample. If a task is still waiting for its first CPU measurement or a reading is missing, the pool total can be unavailable even while the host line continues.
- **Heatmap** shows one row per logical CPU across all applications. Hover to see how busy it was. A blank means no measurement. The heatmap cannot identify which job ran on a processor.
- **Time scale** gives the latest minute 20–80% of the chart width (50% by default, in 5% steps) while keeping 15 minutes in view. The dashed line marks the pool budget, which can differ from the logical CPU count.
- **Job rows** group submissions with the same label. A job is one submission, a task is one input, and a worker runs an attempt at that task. `12/12 started` means all tasks have begun. The bar tracks finishes. Select a row for details.

### Watch other hosts

Run the [CLI install](#first-install) on each Linux host. In a terminal on that host, run `~/.local/bin/ripsaw` to start or join its pool. Linux heatmaps also need Python 3. On the Mac, use an SSH alias with a verified host key and working key or agent authentication.

Open the host picker, choose **+** and enter the alias. Use **⌘1** through **⌘9** to switch hosts. Each active host collects up to 15 minutes of history in memory, even with the window closed. Pause telemetry in the picker without stopping work. Quit the app to stop all observers.

**⌘A** opens an Overview card for every host (in a text field it stays Select All), and **⌘G** switches the CPU chart between Stacked and Heatmap. **⌘=**, **⌘-** and **⌘0** change the size (Small, Medium, Large) and **⌘T** moves to the next color theme. **⌘N** submits a detached job on this Mac. Remote observation is read-only. See the [Mac guide](app/README.md) for setup, keyboard shortcuts and chart behavior.

## Where to run it

| Environment | Best fit |
| --- | --- |
| Mac developer workstation | Multiple terminals and agents sharing local builds, with native process accounting and an optional dashboard. |
| Linux builder or container | Headless jobs using the same CLI. Automatic sizing considers visible CPU quotas, CPU sets and affinity. |
| Linux with delegated cgroup v2 | Stronger process-tree accounting and cleanup, kernel CPU weighting between running projects, and optional resource ceilings. [Setup](PLATFORMS.md#start-a-delegated-linux-pool) |

Install on each host where work runs. Each pool makes its own decisions. `run --host` chooses a host at submission and runs the job there over ssh; see [run on other hosts](#run-on-other-hosts). See [Linux and macOS](PLATFORMS.md) for placement, systemd, and platform differences.

## How it works

One process makes every admission decision. One batch is one request with a cursor. A batch of 20,000 tasks has no need for 20,000 processes, goroutines or queue files. Each launched task gets its own process session. Ripsaw measures CPU seconds per wall second across the session or, on a delegated Linux pool, the attempt's entire cgroup.

* **At launch** debit one token immediately. A batch starts with one attempt until the first measurement or completion. During a parallel phase its batch gets at most one more unmeasured launch at a time. Two quieter readings restore normal dispatch even while the parent stays alive.
* **While running** read cumulative CPU time every 100 ms by default. Charge the larger aggregate from the two latest readings of live tasks. A rise counts immediately. A fall needs two readings. A sleeping command has no permanent one-token minimum.
* **During a burst** the balance can go negative. On a ten-CPU host with a budget of eight, six CPUs of compiler work plus four busy tests leaves a balance of −2. Ripsaw holds new launches until at least one token is available. There is no historical debt to repay.
* **On exit** remove that attempt from both readings and dispatch the next eligible task immediately. Short tasks can finish and refill multiple times between measurements.

The project with the least recent CPU time per unit of weight goes first. Within that project the job with the least recent CPU time goes first. On a delegated Linux pool, the same weights also guide the kernel when running projects compete. A project can use spare CPU while its peers sleep. A queued project still needs a token to start. [The admission rules](DESIGN.md) walk through the arithmetic, failure handling and tests.

## Commands

| Command | Effect |
| --- | --- |
| `run -l project:job -n N -- command` | Run N tasks, numbered 1 through N. Defaults to one task and a label based on the project directory and command. |
| `run --solo` | Wait for current tasks to finish, then run this job alone in the pool. |
| `run --solo --on 0-3` | On Linux, reserve only CPUs 0-3 for this job. Other jobs keep running on the rest. On macOS the solo stays host-wide. |
| `run --after ID` | Queue now, start once job ID has exited, whatever its outcome. Repeat for several jobs. |
| `run --max N` | Limit live tasks in this job. No CPUs are set aside. |
| `run --max-label N` | Limit live tasks across all jobs with the same full label. |
| `run --memory-max 8G` | Apply a per-attempt memory ceiling on [delegated Linux](PLATFORMS.md#linux-pool-controls) or [macOS](PLATFORMS.md#macos-memory-watchdog). Without `--memory-need` it is also the memory each start waits for. |
| `run --memory-need 6G` | Start each task only when that much memory is free, after what running tasks may still grow into. Once five tasks of the label have run, what they used replaces it; `6G!` pins it. See [memory need](PLATFORMS.md#memory-need). |
| `run --disk-need 5G` | Start each task only when the working directory's filesystem has that much free, beyond what running tasks with a need may still write there and the host's reserve (`set --disk-reserve 15G`, 2 GiB unless set). See [disk need](PLATFORMS.md#disk-need). |
| `run --on 6` | Choose an exact CPU list or [named group](PLATFORMS.md#linux-cpu-placement) on Linux. |
| `run --weight N` | Ask for a project weight when its first job arrives, at most the pool's `--max-weight` (4 unless set). The weight holds while the project remains active, unless `set --project` sets one. |
| `run -r N -t 30s` | Retry each failure up to N times behind fresh tasks. Timeout applies to each attempt. Both options default to off. |
| `run --jobserver [--jobserver-max N]` | Give make, ninja or cargo a [jobserver](#share-builds-through-a-jobserver) that follows the pool's spare CPUs. |
| `run --progress` | Print counts and throughput to stderr. |
| `run --host NAME\|auto` | Run on another host from the [host list](#run-on-other-hosts) over ssh. `auto` picks the host with the most CPUs to spare and spreads `-n` over several. |
| `run --index-base B --count-total N` | Number this batch's tasks B+1 onward, with `RIPSAW_COUNT` N, as one slice of a larger batch. |
| `hosts [--json]` | One row per host in the host list: CPUs, busy, available, memory to spare, waiting and running tasks, solo, version and tags. |
| `run --detach` | Return a [private output directory](RUNNERS.md#work-that-outlives-the-shell) once accepted. The job survives client exit. Read `result.json` for the actual result. |
| `set` | Change the pool's `--cpus`, `--max`, `--sample`, `--idle`, `--disk`, `--max-weight` or `--solo-gap`. Add `--json` for a machine-readable snapshot. |
| `status` or `status --json` | Inspect an existing pool, including its PID, limits, signed balance, host activity, jobs and tasks. |
| [`watch --jsonl`](WATCH.md) | Stream a bounded read-only overview and solo and job completion events. Use `--interval 1s` for a quieter feed. |
| `update [--app \| --cli-only]` | Update the CLI and any installed Mac dashboard. The pool hands over at once. |
| `version` or `--version` | Show this client's build and the current pool's build and PID without starting a pool. |
| `cancel ID [LABEL]` | Cancel a job using the numeric ID in status. Running tasks are stopped. With a label, only if the ID still names that job. |
| `cancel --waiting ID [LABEL]` | Drop only the job's unstarted tasks. Running tasks finish; the job ends with them. |
| `history [-n N] [--json] [ID]` | List recently ended jobs, newest first, or show one job's full record, without a running pool. See [job history](#job-history). |
| `set --job ID --max N` | Change a running job's `--max`. `0` or `none` removes it. Raising starts more at once; lowering stops no task. |
| `set --job ID --memory-need SIZE` | Change a running job's `--memory-need`; `SIZE!` pins it. `0` or `none` removes it, so the learned need or `--memory-max` applies. May be combined with `--max`. |
| `set --label L --max-label N` | Set a standing `--max-label` for that exact label. It applies to outstanding and later jobs until set to `none`. |
| `set --project P --weight N` | Give project P a standing weight at once, even with jobs outstanding. It beats any `run --weight` and is kept across restarts until set to `none`. |
| `serve` | Run in the foreground. Accepts the limits from `set`, `--trace`, `--host-idle=false` and [Linux pool controls](PLATFORMS.md#linux-pool-controls). Idle exit defaults to off. The older `--max-live` spelling remains an alias for `--max` here. |
| `stop` | Stop an idle pool. Refuses while jobs remain. |

Each command gets the original working directory and environment, plus `RIPSAW_INDEX`, `RIPSAW_COUNT`, `RIPSAW_TRY` and `RIPSAW_JOB`. By default, standard output and error go directly to the caller, so concurrent output can interleave. Only a connected one-task run inherits stdin. A single task returns its exit code, 124 for timeout, or 128 plus its signal. A batch returns 1 if any task ultimately fails. Use retries only for work safe to repeat.

## Change a running job

```sh
ripsaw set --job 704 --max 4          # let job 704 run four tasks at once
ripsaw set --job 704 --max none       # remove its limit
ripsaw set --job 704 --memory-need 1G # its tasks need 1G, not their 8G --memory-max
ripsaw set --label app:test --max-label 2
ripsaw set --project rig --weight 8   # rig's next starts come first, now
ripsaw cancel --waiting 704 app:test  # drop what has not started; let the rest finish
```

`set --job` changes one job's `--max` or `--memory-need` in place, or both at once. A higher limit starts more tasks on the next scheduling pass. A lower one never stops a task: new starts wait until the live count drops below it. It is refused for an unknown or finished job. Status (`jobs[].max`, `max_label`), the watch feed and `result.json` (`max`, `max_label`) show the current value, and the job's own client gets a notice.

A new `--memory-need` takes effect on the next scheduling pass too: a lower need starts waiting tasks at once if they now fit, so a job whose `--memory-max` far exceeds its real use need not be cancelled and resubmitted. The job's running tasks set aside memory by the new need at once. A need above the job's `--memory-max` is refused, since a task can never use it. Like a submitted need, it gives way to the [learned need](PLATFORMS.md#memory-need) once the label has one, unless pinned with a trailing `!` (`--memory-need 2G!`); the reply says so. Status (`jobs[].memory_need_bytes`, `memory_need_source`) and `result.json` (`memory_need_bytes`) show the need in force.

`set --project` gives a project a standing weight. It applies at once to the project's outstanding jobs, its cgroup's `cpu.weight` on delegated Linux, and later submissions, and it beats any `run --weight`. The project's recent CPU time is rescaled as for a new batch, so it neither jumps the queue nor stalls: its next starts follow the new weight within a few seconds. `--weight none` returns the weight to the project's submissions. A submitted `--weight` is clamped to `set --max-weight N` (default 4), so no submitter can take most of a shared host by asking; the host owner raises the limit or sets project weights. Standing weights, `--max-weight` and `--solo-gap` are kept in `state.json` beside the pool's socket, so they survive restarts and updates. Status shows a `Project weights` line with each standing weight and each clamped request, and JSON adds `project_weights`, `max_weight` and `jobs[].requested_weight`.

`set --label` sets a standing limit for that exact label. It replaces `--max-label` on every outstanding job with the label and also holds later submissions, after those jobs finish. A later submission can ask a lower `--max-label` while it is outstanding; a higher one is capped. `--max-label none` removes the standing limit and the outstanding jobs' values. A label with no outstanding job is accepted, and the reply says the limit applies to later submissions, so check the spelling. Status lists standing limits (`label_limits`, and a `Label limits` line).

Standing limits survive `ripsaw update`, and an idle pool with one does not exit. A reboot or crash still ends the pool, and the next one starts with none: check `ripsaw status` and set them again.

`cancel --waiting` drops the unstarted tasks and queued retries, and a running task that fails is not retried. Running tasks continue to completion. The command prints, for example, `ripsaw: 12 waiting tasks of job 704 cancelled; 6 running continue`, and the job's attached client prints the same line as a notice, `ripsaw: note: 12 waiting tasks…`. Dropped tasks count as **cancelled**, never as finished or failed: `jobs[].cancelled` in status, `withdrawn` and `cancelled` in the watch feed, `cancelled` in `result.json`. When the last running task exits, the client prints `ripsaw: cancelled: 6 done, 0 failed, 12 cancelled` and exits 130, or 1 if a running task failed.

## Job history

Every job that ends, succeeded, failed or cancelled, leaves one JSON line in `jobs.jsonl` beside the pool's socket (`$RIPSAW_HOME`, or `ripsaw` in your user cache directory), so it outlives an idle pool. The record holds the ID, label, command, working directory, submit, first start and end times, task counts, outcome, exit code and reason, the submitting client's PID, for a cancellation the PID and directory of the client that ran `cancel`, and the largest memory peak of its tasks and their p90 (`memory_peak`, `memory_p90`). It never holds the environment. `ripsaw history` lists the last 20 jobs: ID, outcome, end time, label, directory and the start of the command. `ripsaw history 704` prints one job's full record, `-n` shows more, and `--json` prints the records as stored. The first start and end time bound when a job ran, so two jobs that ran at once can be told apart afterwards; a job cancelled before any task started has no start. Job IDs restart with the pool, so an ID shows its newest job unless `-n` asks for more. Past 4 MiB the file moves to `jobs.jsonl.1`, replacing the older one. A record that cannot be written is dropped and never delays work.

## Adjust a running pool

The defaults follow measured CPU use. If you want to change a limit while work is running, use the same binary from any terminal.

```sh
ripsaw set --cpus 4       # set the pool budget to four CPU equivalents
ripsaw set --cpus auto    # resume automatic sizing without restarting workers
ripsaw set --max 12       # allow at most twelve live commands across jobs
ripsaw set --max 0        # return to automatic concurrency
ripsaw status --json
```

`set` starts a pool if needed. Only supplied fields change, together in one operation. Lowering a limit pauses new starts as needed. Running tasks keep their PIDs and the queue keeps its place. Raising a limit can release queued work immediately. CPU measurement stays active even with a fixed concurrency limit.

Settings last for the life of that pool, except `--max-weight`, `--solo-gap` and `--disk-reserve`, which are kept for later pools. Use `set --idle 0` to keep it alive until stopped. For foreground diagnostics, start `ripsaw serve --trace` when no pool is running.

## When storage is busy

A command can saturate a drive while using a fraction of a CPU. Ripsaw reports
storage pressure separately. Shared pools start with `--disk auto`: after
repeated stalls with matching traffic, Ripsaw spaces out further starts under
the same label. `ripsaw set --disk observe` reports stalls without delaying
work; an isolated pool (`RIPSAW_HOME`) observes by default. Active commands keep their CPU and I/O settings. Other labels
remain eligible.

Look for `disk I/O` in `ripsaw status`. The report names the participating
jobs, the measured delay and the time to the next trial. A busy disk alone
does not establish a queue delay. [How it works](DESIGN.md#disk-io) covers
the evidence, limitations and recovery rules.

## Give a benchmark the pool

Ordinary jobs start as soon as capacity permits. For measurements that need a quiet pool, request a solo run explicitly.

```sh
ripsaw run --solo --why "compare timings" -t 5m -l perf:timing -- go test -run '^$' -bench . ./...
```

When a solo request takes its turn, it **pauses new starts for other jobs**. Running tasks finish naturally, even if they're asleep. Once they have all exited, the solo job gets the pool through its last attempt. A solo batch can use several CPUs. Add `--max 1` to run its tasks one at a time.

Connected callers waiting behind it get notices on stderr, even without `--progress`. The command's stdout stays clean. `status` names the job holding the pool and shows whether it is waiting, draining or active. Include `--why "compare compiler timings"` to explain the pause in notices and status.

```text
ripsaw: SOLO job 7 (perf:timing) draining. New starts paused until 2 running tasks finish.
ripsaw: SOLO job 7 (perf:timing) active. Only this job may start tasks.
ripsaw: SOLO job 7 (perf:timing) ended. Normal scheduling resumed.
```

If the solo must wait for running work, the submitter hears so at once, with the worst case taken from each task's `-t`:

```text
ripsaw: note: solo waits for 2 running tasks; oldest is emdb:test job 525, running 34m, limit 150m (may wait up to 1h56m)
```

A task without `-t` gives no bound (`no time limit`). `status --json` carries the same line in `solo.wait`.

Solo requests run in arrival order. When one that ran on the whole pool ends while ordinary work waits, an **interlude** opens: ordinary jobs run as usual, and the next solo may not take the pool until it ends, after `max(30s, run × gap / (1 − gap))` where run is the solo's own run time and gap is `set --solo-gap` (25% unless set). So back-to-back solos leave ordinary work at least that share of the time. The interlude ends early once no ordinary job waits. Every ordinary job waiting when the solo ended still gets at least one start before the next solo takes over; new arrivals cannot extend that turn. `set --solo-gap 0` keeps only those turns. A partitioned solo opens no interlude. Status shows `SOLO job 9 (perf:timing) waits for the interlude (2m14s left) so other work can run.` and `solo.interlude_ms`. A long-running task can delay a solo run, and a long solo run can delay everyone else. Use `cancel ID` to withdraw a request or end a run. A timeout (`-t`) applies to each running attempt. Solo access covers only commands in the same pool. Other programs can still affect timings.

### Reserve some CPUs instead of the pool

On Linux, a timing run that needs a few quiet CPUs need not stop the host:

```sh
ripsaw run --solo --on 0-3 --why "bench" -t 10m -l perf:timing -- ./bench
```

The solo runs pinned to CPUs 0-3. While it holds its turn, other jobs start pinned to the remaining CPUs, and **Ripsaw moves other projects' running tasks off 0-3 without asking them**, by changing each thread's affinity. The solo waits only for tasks it cannot move: those started with their own `--on` overlapping 0-3, or with a thread the kernel refuses to re-pin. Other jobs share the budget less the four reserved CPUs. When the solo ends, moved tasks get the reserved CPUs back. Notices and status name the CPUs:

```text
ripsaw: SOLO job 7 (perf:timing) on CPUs 0-3 active. Only this job may start tasks on those CPUs. Other jobs keep running on CPUs 4-21.
```

macOS has no CPU pinning, so `--solo --on` there keeps the whole pool, and its notice says `on all CPUs (--on 0-3 needs Linux)`. A list covering every pool CPU is host-wide too. Other programs, interrupts and shared caches can still affect timings on the reserved CPUs. [Partitioned solo](DESIGN.md#partitioned-solo)

## Run a job after another

```sh
id=$(ripsaw run --detach -l app:build -- make 2>&1 >/dev/null | sed -n 's/^ripsaw: detached job //p')
ripsaw run --after "$id" -l app:test -- make test
```

The second job is accepted and queued at once. Status shows it held as `after job N` until every attempt of job N has exited, retries included. It starts then **even if job N failed or was cancelled**; the client prints which, and a detached job's `result.json` lists each prerequisite's `outcome` and `code` under `after`. Check that yourself if the second job must not run after a failure. An ID the pool never issued is an error at submission. A job that already finished is not waited for, and the client says how it ended if the pool still remembers. Job IDs restart when a pool restarts, so use `--after` within one pool's lifetime. `--after` works with `-n`, `--detach` and `--solo`; a solo waiting for its prerequisite does not hold the pool.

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

**`--host NAME`** runs the same `ripsaw run` on that host and returns its exit code. The remote command runs in the caller's directory if the host has the same path, else the same path under the remote home, else `root`. `--dir D` names the remote directory instead. The source tree and tools must already be there: Ripsaw copies nothing. The remote job follows the connection: if the caller exits or ssh drops, the remote client leaves and its pool cancels the job, as for any attached client. Stdin is not forwarded. Add `--detach` for remote work that must outlive the connection; its output stays on that host.

**`--host auto`** asks every host and keeps those that are reachable, not paused, not held by a host-wide solo and carry every `--tag`. A job with `--memory-need`, or else `--memory-max`, also needs that much memory to spare there. The best host has the most available CPUs less waiting tasks; the local host gets one CPU of credit, so a remote host must be clearly better. stderr names the choice. If memory alone rules out every host, the job queues on the host with the most to spare. `auto` never chooses for `--solo`, `--after` or `--on`, which name one host's jobs or CPUs: name the host.

**`-n N --host auto`** spreads the batch over every eligible host with CPUs to spare (or the best one). The tasks go out in chunks of about N / (hosts × 4); each host runs two chunks at a time and asks for the next as one finishes, so faster hosts take more. Each chunk is a `ripsaw run` there with `--index-base` and `--count-total`, so `RIPSAW_INDEX` and `RIPSAW_COUNT` keep their meaning across the whole batch. Output arrives a line at a time; stderr lines carry the host's name. At the end each host gets a summary line. The exit code is 0 only if every chunk succeeded, else the first failed chunk's code. `--max` and `--max-label` apply on each host. A chunk that loses its connection counts as failed and its host gets no more chunks; nothing is retried elsewhere. The hosts need this release for `--index-base`.

## Scope and limits

* The budget is a soft admission target in logical CPUs. Automatic sizing considers the CPU count and Go's parallelism setting. On Linux it also checks affinity, effective CPU sets and visible cgroup v2 quotas. The optional `demand` reading estimates threads waiting for CPU. Work outside the pool still competes for the same hardware.
* For a CPU budget of N, the pool normally allows 4N live commands. If those include confirmed sleepers, other jobs can use up to N additional places while memory pressure is known to be normal and tokens are available. The absolute automatic limit is 5N. A positive `set --max` or `serve --max` sets a fixed ceiling instead. These bounds count root commands only.
* A macOS memory warning allows ordinary work to continue. Critical pressure or high Linux memory stalls prevent additional starts until conditions improve or the pool empties. `status --json` shows the [memory reading and recovery rules](DESIGN.md#memory-pressure). The pool does not reserve predicted memory for future work.
* Ripsaw supervises foreground commands. A disconnect cancels the job unless you explicitly submit with `--detach`. A nested single command inherits the current session. Submit batches at the top level. With session accounting, creating a new session or process group can escape measurement or cleanup. With cgroup accounting, changing sessions keeps the command inside the attempt. Avoid daemonizing commands.
* The queue lives in memory. A pool crash loses queued work and may leave running commands. There is no automatic replay. Use a private directory with mode 0700 in `RIPSAW_HOME` for an isolated pool. The default is under your user cache directory.

## Update to the latest release

```sh
ripsaw update
```

Run this on each host as the installing user, outside any Ripsaw task.
Leave `RIPSAW_HOME` unset to reach the shared pool. The command updates
the executable you invoked to the latest stable release, then the pool
**hands over to it at once**, busy or idle. Queued tasks, running tasks,
connected and detached jobs, retries, solo turns, settings and job numbers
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

For a persistent pool, pause submissions, let all jobs finish, then run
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

To uninstall, drain all pools and retire any managed service first. Run
`curl -fsSL "$url" | bash -s -- --uninstall`. It removes only the command
and preserves configuration and job data.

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

For the [SwiftUI app](app/README.md#build-from-source), use full Xcode on a Mac. To see the dashboard without running jobs, [launch the built-in preview](app/README.md#native-design-review) with synthetic data.

The [website](website/README.md) uses Rip and Tailwind. GitHub Pages publishes the committed static build independently of the native release workflow.

For [release builds](.github/workflows/release.yml), a `vX.Y.Z` tag runs
the test suite and builds and tests four native archives before publishing
their checksums and build attestations. A manual workflow run builds
test archives without publishing. Add the release's section to
[CHANGELOG.md](CHANGELOG.md) before tagging: it becomes the release notes on
GitHub and in the Mac app's update window. From a clean checkout, run
`scripts/package-release.sh v0.0.1` and pass the resulting tarball to
`scripts/test-install.sh` to exercise upgrades in a temporary home.

The policy in [internal/pool](internal/pool) takes explicit times and readings. [internal/meter](internal/meter) supplies platform data. [internal/cgroup](internal/cgroup) reads CPU limits and manages delegated Linux workers. [cmd/ripsaw](cmd/ripsaw) owns execution, the private Unix socket and the terminal.

A separate [Lean 4 model](lean) checks admission, refunds, memory pressure, solo access and the tradeoff between bounded concurrency and idle capacity. CI also compares the Go scheduler with cases generated from those definitions. Lean is optional for Go development.

## License

Ripsaw is released under the [MIT license](LICENSE). Copyright (c) 2026 Steve Shreeve.
