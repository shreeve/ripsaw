# Ripsaw

A machine-wide task runner that shares CPU capacity across builds, tests, and jobs as their actual usage changes.

Give Ripsaw the work. A task borrows one CPU token at launch. As it fans out, its children and threads draw on the same budget. While it waits on disk or a lock, it can give back **every token** and still be alive.

**[Running jobs with Ripsaw](RUNNERS.md)** is a self-contained guide for agents and job runners. It includes a copyable task prompt, an isolated smoke test, batch examples and a guide to wait reasons.

**[Linux and macOS](PLATFORMS.md)** covers CPU wait measurements, automatic container sizing and optional Linux cgroup v2 support for sharing CPU among running projects.

## Install or update

### First install

Run this once on each Mac or Linux host as the user who runs the jobs.
The installer selects the native ARM64 or x86-64 binary. No Go or sudo required.

```sh
curl -fsSL https://raw.githubusercontent.com/shreeve/ripsaw/main/install.sh | bash
export PATH="$HOME/.local/bin:$PATH"
ripsaw version
```

Keep the PATH line in your shell profile if needed. The executable lives at
`~/.local/bin/ripsaw`.

### Mac dashboard

On macOS 14 or newer, install the [native dashboard](app/README.md) once with

```sh
ripsaw update --app
open /Applications/Ripsaw.app
```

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

### Update to the latest release

```sh
ripsaw update
```

Run this on each host as the installing user, outside any Ripsaw task.
Leave `RIPSAW_HOME` unset to reach the shared pool. The command updates
the executable you invoked to the latest stable release. If the pool is
busy, the command returns once the
pool has accepted the update. You can close the terminal. New submissions
continue normally. The pool switches **at the first idle moment**, even if
its usual idle timeout is disabled.

A sleeping job still counts. Queued, detached, solo and retrying work must
finish too. No running pool means the next launch uses the new executable.
An idle pool switches immediately. The built-in and delegated Linux pools
keep their socket, PID, job numbering and settings. Observers should
reconnect to the new stream after the handoff.
Continuous work can defer a switch indefinitely.

```sh
ripsaw version
ripsaw status --json    # when a pool is running
```

`Client` and `Pool` show the two Git commits. `Release` identifies the installed
client. While a switch is pending, the Pool line names the target.
JSON reports `client_release`, `pool_release` and, during a wait,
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

<details>
<summary>Pin a version, install offline, verify a download or uninstall</summary>

```sh
url=https://raw.githubusercontent.com/shreeve/ripsaw/main/install.sh
curl -fsSL "$url" | bash -s -- v0.1.1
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

## Try it

```sh
ripsaw run -- echo 'Hello from Ripsaw'
ripsaw run -l demo:batch -n 12 --progress -- sh -c 'echo "$RIPSAW_INDEX of $RIPSAW_COUNT"'
ripsaw status
```

The first run starts a pool for your user. Other shells and agents join it automatically. Use `ripsaw run -- command` without estimating parallelism. Use `-n` only to submit multiple independent tasks. Bare `ripsaw` connects or starts the pool and prints its status. The background pool exits after one idle minute.

Try this from a second terminal to see idle tasks give back their tokens.

```sh
ripsaw run -l app:wait -n 8 -- sleep 10 &
sleep 1
ripsaw status
ripsaw run -- echo 'This can run while all eight are asleep.'
wait
```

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

Settings last for the life of that pool. Use `set --idle 0` to keep it alive until stopped. For foreground diagnostics, start `ripsaw serve --trace` when no pool is running.

## When storage is busy

A command can saturate a drive while using a fraction of a CPU. Ripsaw reports
storage pressure separately. The default, `--disk observe`, never delays work.
An operator can enable `ripsaw set --disk auto` for the running pool. After
repeated stalls with matching traffic, Ripsaw spaces out further starts under
the same label. Active commands keep their CPU and I/O settings. Other labels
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

Solo requests run in arrival order. When one ends, every ordinary job waiting at that moment gets a chance to launch one attempt before the next solo takes over. New arrivals cannot extend that turn. A long-running task can delay a solo run, and a long solo run can delay everyone else. Use `cancel ID` to withdraw a request or end a run. A timeout (`-t`) applies to each running attempt. Solo access covers only commands in the same pool. Other programs can still affect timings.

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
| `run --max N` | Limit live tasks in this job. No CPUs are set aside. |
| `run --max-label N` | Limit live tasks across all jobs with the same full label. |
| `run --memory-max 8G` | Apply a per-attempt memory ceiling on [delegated Linux](PLATFORMS.md#linux-pool-controls). |
| `run --on 6` | Choose an exact CPU list or [named group](PLATFORMS.md#linux-cpu-placement) on Linux. |
| `run --weight N` | Set the project weight when its first job arrives. The weight holds while the project remains active. |
| `run -r N -t 30s` | Retry each failure up to N times behind fresh tasks. Timeout applies to each attempt. Both options default to off. |
| `run --progress` | Print counts and throughput to stderr. |
| `run --detach` | Return a [private output directory](RUNNERS.md#work-that-outlives-the-shell) once accepted. The job survives client exit. Read `result.json` for the actual result. |
| `set` | Change the pool's `--cpus`, `--max`, `--sample`, `--idle` or `--disk`. Add `--json` for a machine-readable snapshot. |
| `status` or `status --json` | Inspect an existing pool, including its PID, limits, signed balance, host activity, jobs and tasks. |
| [`watch --jsonl`](WATCH.md) | Stream a bounded read-only overview and solo and job completion events. Use `--interval 1s` for a quieter feed. |
| `update [--app \| --cli-only]` | Update the CLI and any installed Mac dashboard. Switch the pool once idle. |
| `version` or `--version` | Show this client's build and the current pool's build and PID without starting a pool. |
| `cancel ID` | Cancel a job using the numeric ID in status. |
| `serve` | Run in the foreground. Accepts the limits from `set`, `--trace` and [Linux pool controls](PLATFORMS.md#linux-pool-controls). Idle exit defaults to off. The older `--max-live` spelling remains an alias for `--max` here. |
| `stop` | Stop an idle pool. Refuses while jobs remain. |

Each command gets the original working directory and environment, plus `RIPSAW_INDEX`, `RIPSAW_COUNT`, `RIPSAW_TRY` and `RIPSAW_JOB`. By default, standard output and error go directly to the caller, so concurrent output can interleave. Only a connected one-task run inherits stdin. A single task returns its exit code, 124 for timeout, or 128 plus its signal. A batch returns 1 if any task ultimately fails. Use retries only for work safe to repeat.

## Scope of this first version

* The budget is a soft admission target in logical CPUs. Automatic sizing considers the CPU count and Go's parallelism setting. On Linux it also checks affinity, effective CPU sets and visible cgroup v2 quotas. The optional `demand` reading estimates threads waiting for CPU. Work outside the pool still competes for the same hardware.
* For a CPU budget of N, the pool normally allows 4N live commands. If those include confirmed sleepers, other jobs can use up to N additional places while memory pressure is known to be normal and tokens are available. The absolute automatic limit is 5N. A positive `set --max` or `serve --max` sets a fixed ceiling instead. These bounds count root commands only.
* A macOS memory warning allows ordinary work to continue. Critical pressure or high Linux memory stalls prevent additional starts until conditions improve or the pool empties. `status --json` shows the [memory reading and recovery rules](DESIGN.md#memory-pressure). The pool does not reserve predicted memory for future work.
* Ripsaw supervises foreground commands. A disconnect cancels the job unless you explicitly submit with `--detach`. A nested single command inherits the current session. Submit batches at the top level. With session accounting, creating a new session or process group can escape measurement or cleanup. With cgroup accounting, changing sessions keeps the command inside the attempt. Avoid daemonizing commands.
* The queue lives in memory. A pool crash loses queued work and may leave running commands. There is no automatic replay. Use a private directory with mode 0700 in `RIPSAW_HOME` for an isolated pool. The default is under your user cache directory.

## Development

Use Go 1.24 or later on Linux or macOS. The native macOS meter needs the
Command Line Tools. The Go build has no third-party modules.

```sh
go build -o bin/ripsaw ./cmd/ripsaw
go vet ./...
go test -race ./...
```

For [release builds](.github/workflows/release.yml), a `vX.Y.Z` tag runs
the test suite and builds and tests four native archives before publishing
their checksums and build attestations. A manual workflow run builds
test archives without publishing. From a clean checkout, run
`scripts/package-release.sh v0.0.1` and pass the resulting tarball to
`scripts/test-install.sh` to exercise upgrades in a temporary home.

The policy in [internal/pool](internal/pool) takes explicit times and readings. [internal/meter](internal/meter) supplies platform data. [internal/cgroup](internal/cgroup) reads CPU limits and manages delegated Linux workers. [cmd/ripsaw](cmd/ripsaw) owns execution, the private Unix socket and the terminal.

A separate [Lean 4 model](lean) checks admission, refunds, memory pressure, solo access and the tradeoff between bounded concurrency and idle capacity. CI also compares the Go scheduler with cases generated from those definitions. Lean is optional for Go development.
