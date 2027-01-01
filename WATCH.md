# Watching a pool

Use one long-lived process for each machine you want to observe.

```sh
"$HOME/.local/bin/ripsaw" watch --jsonl
"$HOME/.local/bin/ripsaw" watch --jsonl --interval 1s
ssh -T -o BatchMode=yes -o ClearAllForwardings=yes buildhost '~/.local/bin/ripsaw watch --jsonl'
```

Replace `buildhost` with a trusted SSH alias. Use host-key verification and keep
stderr separate. A monitoring-only login can restrict the key to the fixed
command. A normal login retains its other privileges. Keep the pool socket
private on its host. Both the CLI and the pool need watch support.

Observation never starts a pool or resets its idle timer. Closing the
observer leaves the runs alone. A missing pool exits 1 with `no running pool`
on stderr. Invalid options and an older pool without watch support exit 2.
A transport failure or EOF exits 1. Mark previous readings stale on lost
contact. Reconnect with backoff and begin again from the new snapshot.
An idle update can keep the manager PID while changing `pool_id`. Use
the generation from `hello` to detect that boundary, even when no run
numbers were reused.

## Version 1

Each LF-terminated UTF-8 JSON object fits in 65,536 bytes including the LF.
Buffer partial reads up to that limit. Ignore unknown fields. Every record
carries these fields. Field names keep their pre-v0.5 words, so `jobs` counts runs and `label` names a job; new names may be added beside them and the old ones go in v0.6.

| Field | Meaning |
| --- | --- |
| `v` | Schema version, currently 1. |
| `type` | Record type from the table below. |
| `pool_id` | Opaque pool generation. Clear selections and rate baselines when it changes. |
| `seq` | Consecutive records starting at 1 on each connection. Use this for ordering. |
| `ts_ms` | Unix milliseconds on the source machine. Use a local monotonic clock for time since last contact. |

| Record | Contents |
| --- | --- |
| `hello` | Server `version` (build revision), optional `release` (tag), optional `pool_started_ms` (when the pool started; an in-place update keeps it), `hostname`, `os`, `capabilities` and `interval_ms`. Always first. |
| `overview` | Complete current overview immediately after hello and at the requested interval, 250 ms by default or 1 s. Also serves as a heartbeat. |
| `solo` | The updated `solo` object or explicit `null` on release. A new owner can replace a previous one directly. |
| `job_finished` | One terminal `job` (a run) with `id` (the run ID), `label` (the job name), `total`, `done`, `failed`, `result` (`success`, `failure` or `cancelled`) and `code`. A nonzero `cancelled` counts inputs that never started. The elapsed-time timestamps below can also appear. A retry is part of its run. |
| `gap` | `reason: "overflow"` means transitions were lost. The very next record is an authoritative overview. History across the gap is incomplete. |

See [an example stream](cmd/ripsaw/testdata/watch-v1.jsonl) with synthetic
runs and anonymized host metadata. The pool sends transitions in event-loop
order. Discard a partial last record. On malformed input, a sequence
discontinuity, a changed generation within a stream or an unsupported
version, discard the stream and reconnect. Never infer a successful run or
a solo release from a gap or disconnect.

## Reading an overview

- `pid` identifies the server. `budget`, signed `balance`, `available`, `charge`,
  optional `host_idle` and `cpu_limit`, `done_total`, `failed_total`, `max_live`, `sample_ms`,
  `accounting` and `starts` follow [status](RUNNERS.md#inspect-a-wait-from-another-terminal)
  and the [README](README.md#see-why-work-is-waiting).
  Read `starts` as an unsigned 64-bit count of launched attempts including retries.
- `counts` gives `jobs` (outstanding runs), `running` (live attempts)
  and `waiting` (remaining inputs or retries). `groups` lists at most 16 exact
  job names (`label`), solo owner first, then running and waiting job names in
  submission order. `omitted` gives the remaining distinct `groups` count
  and the same three counts. Visible totals plus omitted totals equal `counts`.
  From v0.5.2 `omitted` also gives the omitted jobs' `cpus`, or `cpus_measured`
  while one of their tasks is unmeasured, as a group does; earlier pools sent neither.
  A viewer's Jobs figure is the sum over all groups and `omitted` of `cpus`, else
  `cpus_measured`, else 0: a lower bound while any of them is not `cpus`.
- Each group is one job name. It includes `label`, `jobs` (its outstanding runs), `running`, `waiting`, `cpus` and `holds`.
  `cpus` sums the latest rates and is null while a live reading is incomplete
  or pending. While it is null, `cpus_measured` can give what the measured
  tasks use, a lower bound. Zero can describe a live sleeper. `max_label`
  is the live `--max-job` limit shared by the job's runs, including a standing `set --job` limit, when set. The admission charge uses
  two aggregate windows. `holds` maps reasons to waiting input counts.
  `held` is present when one reason accounts for the entire waiting group.
- `solo` is null for shared use. Otherwise it gives `id` (the run ID), `label` (the job name), optional
  `why`, and `state`. `waiting` yields `ordinary_turns` starts, or with
  `interlude_ms` (v0.5.0) waits out an interlude of that many milliseconds
  while ordinary work runs; the phase stays `waiting` so that older viewers
  read it. `draining`
  reports the number of other live commands under `draining`, `active`
  restricts launches to this run and `ending` keeps the restriction until
  cleanup finishes. While draining, `oldest_start_ms`, `oldest_job`,
  `oldest_label` and `oldest_timeout_ms` name the oldest task the solo waits
  for. `wait_up_to_ms` bounds the wait from those tasks' `-t` limits and is
  absent when `no_limit_tasks` have none; `no_limit_job` names the oldest such task's run. `wait` is the same one-line summary
  the submitter saw. With the `solo_cpus` capability, a partitioned solo adds
  `cpus` (reserved), `others_cpus`, `others_budget` and `moved_tasks`, and
  `draining` counts only tasks that cannot leave the reserved CPUs. A solo
  given `--on` that still has the whole pool gives `requested_cpus` and
  `host_wide` (why). The same shape appears in `solo` events.
- With the `after` capability, a hold can read `after job N` (the status text says `after run N`): the run waits
  for run N to exit. Status lists the outstanding IDs in `jobs[].after`.
- `host` can be null before the first reading. Its `runnable_threads` is the
  whole machine's count of threads running or ready to run, averaged over about
  5 seconds and absent if unreadable. Above `cpus`, the rest are waiting for a
  turn. It never changes admission. `memory`, `memory_pressure` and
  `disk` have the same meaning as in status. Disk reports at most eight
  contributors and gives `omitted_contributors` if more matched.

### Progress for an exact job name

With the `group_progress` capability, each visible group can include this
optional `progress` object. For example, a group with 45 running and 482
waiting could show **317 of 844 done**.

```json
{"total":844,"done":317,"failed":0,"withdrawn":0,"job_id":27}
```

Count each input once. `done` counts successes and `failed` counts final
nonzero exits, including stopped attempts that end in failure. An input
waiting to retry still counts as waiting. During cancellation, `withdrawn`
counts inputs removed from the queue, including queued retries.

```text
total = done + failed + withdrawn + running + waiting
```

Show `done + failed` as resolved, distinguishing failures from successes.
Use running and waiting alone if progress is absent. Only a single outstanding
run has a `job_id` (its run ID). Pair it with `pool_id` for a stable identity and use
`job_finished` for the final result. A job name can be reused.

Each overview replaces the prior counts. Overlapping runs with the
same job name share a live total. When one finishes its inputs leave that total,
so the fraction can move backward. Never add historical completions to it;
`tally` below has them.
Project totals across multiple job names may be incomplete when groups are omitted.

With the `job_tally` capability (v0.5.13), a group also carries `tally` once a
run of the job has ended, or when a run gave `--job-total`:

```json
{"total":23,"done":5,"failed":2,"withdrawn":0,"first_start_ms":1798000000000}
```

Its counts cover the runs that ended as well as those in `progress`, so they
never move backward while the job is active. `total` is the latest
`--job-total`; without one it is absent and the size of the job is unknown.
Tasks that no run has submitted yet are in `total` alone. A total smaller than
the tasks submitted is wrong: show the counts without a fraction. The tally
starts over with the first run after the job ended: with nothing running or
waiting, it had reached its total, its last run was cancelled, the new run
gives another total, or a minute passed (ten minutes for a job with a total and
no failures). It survives `ripsaw update`, not a stopped pool.

### Elapsed time for one submission

Single-run `progress` and the terminal `job_finished.job` can carry two
optional Unix timestamps in milliseconds from the pool's clock. A group
with multiple runs omits both timestamps from `progress` and gives them
per run in `progress.jobs`.

- `submitted_ms` records when the pool accepted the submission.
- `first_start_ms` records when the pool confirmed the first successful
  process launch. It stays fixed across later inputs and retries. A run
  that never starts has no such field.

For elapsed time, subtract `first_start_ms` from the same frame's `ts_ms`.
This includes delays between attempts and excludes the initial queue wait.
While waiting to start, use `ts_ms - submitted_ms` for queue age. Clamp
negative results to zero if the source clock changes. A remote viewer's
local wall clock may differ from the pool's.

### Run story

With the `job_story` capability, a single run's `progress` also carries
`max`, `timeout_ms`, `retried`, `asleep`, `oldest_start_ms`, `finished_n`,
`finished_wall_ms`, `finished_cpu_ms`, `fast_exits`, optional `retries`, `eta_lo_ms`, `eta_hi_ms`
and `eta_reason`, as in status. [DESIGN](DESIGN.md#per-run-numbers-and-the-eta)
gives the formulas.

For a job name with several runs, `progress` carries the sums of the counts
and times, the earliest `oldest_start_ms`, and no limits or ETA. Its `jobs`
array has one entry per run, those with running tasks first, at most 40
per job and 120 per frame (16 before v0.5). `omitted_jobs` counts the rest.
A frame that would pass the line limit lists fewer, down to none. Each entry has `job_id` (the run ID), `total`, `done`,
`failed`, `withdrawn`, `running`, `waiting`, optional `held`, `submitted_ms`
and `first_start_ms`, plus the story fields above. The group's own `jobs`
field stays the count of runs.

### Run detail

With the `job_detail` capability, `progress` and each `progress.jobs` entry can
also carry `command` (the leading arguments as submitted, with `command_more`
counting those left out), `failures` (the latest few tasks that failed for good,
each with `index`, `code` and, when the pool knows why, `error`: `memory limit`,
`pool out of memory`, `host out of memory`, `timeout` or a cgroup cleanup
failure; `failed_more` counts the rest) and, when
`held` is `fair share`, a `share` object. Each connection receives a run's
`command` once, in the first frame with room for it. Keep it from the earlier
frame. A frame near the size limit drops detail and keeps the counts. Commands
can hold private details, so show them only where the run's owner may see them.

With the `run_dir` capability (v0.5), the same entries carry `dir`, the run's
working directory, sent once per connection together with `command`. Status
gives it as `jobs[].dir`.

With the `run_name` capability (v0.5.1), the same entries carry `name`, the
run's `run --name`, sent once per connection with `command`; keep it from
the earlier frame. Status gives it as `jobs[].name`.

### Job facts

With the `job_facts` capability (v0.5), each group carries what the job's
details show without local status, with the names status uses:

| Field | Meaning |
| --- | --- |
| `weight` | The project's weight in force. |
| `requested_weight` | The largest `run --weight` of its runs not in force, if any. |
| `weight_source` | `standing` (`set --project`), `capped` (by `--max-weight`) or `submitted`. |
| `memory_need_bytes`, `memory_need_source` | The memory one task needs and where it comes from (`learned`, `declared`, `pinned` or `cap`), from a running run first. Absent: memory never holds it. |
| `memory_p90_bytes`, `memory_samples` | With a need: the learned p90 peak and how many tasks it comes from, counting only the clean exits that run may learn from (peaks under a `--memory-max` at least as large as its own). |
| `memory_bytes`, `memory_tasks` | Memory its running tasks use now, and how many of them reported a reading. |

Each overview also carries `label_limits` (standing `set --job` limits for
the jobs listed), `project_weights` (standing `set --project` weights),
`max_weight` and `solo_gap_pct`.

### Optional host rates

When `hello.capabilities` includes `rates` (Linux; macOS from v0.5.1), an
overview may contain a `rates` object. These are host totals, including
work outside Ripsaw. The byte rates are integers per second. They have no
effect on admission.

| Fields | Source |
| --- | --- |
| `disk_read_bps`, `disk_write_bps` | Linux: [whole disk counters](https://docs.kernel.org/block/stat.html) from device-backed entries in `/sys/block`. macOS: IOKit block storage driver statistics. |
| `net_rx_bps`, `net_tx_bps` | Linux: [network byte counters](https://docs.kernel.org/networking/statistics.html) from device-backed interfaces in `/sys/class/net`. macOS: 64-bit counters of up, non-loopback interfaces from the routing sysctl. |
| `disk_write_iops` | Completed writes per second from the same disk counters. |
| `disk_flush_iops` | Linux only: completed flushes per second. Flushes need Linux 5.5 or later. |
| `cpu_load` | The kernel's load average over 1, 5 and 15 minutes, as in `uptime`: threads running or waiting for a CPU. Linux also counts threads in uninterruptible sleep, mostly waiting for a disk. |
| `disk_load` | Three averages (10 s, 1 min, 5 min) of requests in flight, like the CPU load average. On macOS, from the drivers' total read and write time. |
| `disk_stall_pct` | Linux only: three averages (10 s, 1 min, 5 min) of the percent of time every non-idle task waited on storage, from the kernel's io pressure. |

### Host memory

When `hello.capabilities` includes `host_memory` (v0.5.2, Linux and macOS),
overviews carry `host_memory`: `total_bytes` (physical memory: MemTotal, or
the Mac's RAM), `available_bytes` (the host's available memory:
MemAvailable plus reclaimable ZFS cache, or free, purgeable and file-backed
pages on macOS; under a pool memory limit the memory guard reads the
smaller of this and the limit's headroom, so admission can be tighter than
this figure shows), `jobs_bytes` (the live tasks' memory as the pool
measures it, at most `total_bytes`) and `reserved_bytes` (what running
tasks with a memory need may still grow into; it can exceed
`available_bytes`, and then new work with a need waits). A missing field is
unavailable: without `total_bytes` or `available_bytes` there is no split. The rates sampler reads it on its one-second tick, so the first
overviews may go without, and a reading over two seconds old is not sent.
Other programs use `total − available − jobs`. The Mac app draws its Memory
bar and free-memory sparkline from it.

### Memory turn and low disk

When `hello.capabilities` includes `memory_turn` (v0.5.3), an overview
carries `memory_turn` while any run is held for `memory need` or
`memory turn`: the run at the front of the memory queue (`run`, `label`,
`name`), its `need_bytes` and `source` (`pinned`, `learned`, `declared` or
`cap`), `fits_bytes`, the largest need that fits now, and `held` when
something else holds that run itself, such as `disk space`. When it includes
`disk_low` (v0.5.3), an overview carries `disk_low` while a filesystem the
pool can see has less free space than the host's warning level: one entry
per filesystem with `mount`, `free_bytes` and `threshold_bytes`. Both are
absent otherwise. The Mac app shows them in the Memory and Disk I/O panels,
in the warning color.

### Per-CPU ticks

When `hello.capabilities` includes `cpu_ticks` (v0.5.1, Linux and macOS),
overviews carry `cpu_ticks`: `stamp` (Unix milliseconds of the reading), and
`busy` and `idle`, arrays of each logical CPU's cumulative ticks by CPU
number. Subtract two overviews' arrays for each CPU's busy share over that
interval; an offline CPU reads 0 and 0, so treat a CPU with no ticks either
side as a gap. A sampler reads them every 250 ms, so the first overview, two
overviews with the same `stamp`, or a frame trimmed to fit may go without. A
host with more than 512 logical CPUs, or one whose counters cannot be read,
sends none: fall back to another source. At 96 CPUs the field adds about
2 KB per frame. See [Host stats](DESIGN.md#host-stats).

The first observer starts a shared sampler. Allow two readings about a
second apart. Faster streams can repeat the latest rates. Missing fields
mean unavailable. Zero is a measured rate. A counter reset, device change
or incomplete scan invalidates the affected pair until two readings agree
on the device set. Readings expire after two seconds. A host exposing only
virtual interfaces such as loopback and bridges may have no network rates.

## Bounds

One shared producer serves up to eight observers. It stops when the last
observer disconnects. Socket writes and encoding run outside dispatch.
Each connection has a pending batch of up to 64 records. Adjacent
measurements can coalesce. A slow writer may be disconnected.
The stream carries job names, voluntary solo explanations and, with the
`job_detail` and `run_dir` capabilities, each run's leading arguments and
working directory. Keep names and explanations free of private details.
It omits the environment, output paths, logs and individual process lists.
