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
observer leaves the jobs alone. A missing pool exits 1 with `no running pool`
on stderr. Invalid options and an older pool without watch support exit 2.
A transport failure or EOF exits 1. Mark previous readings stale on lost
contact. Reconnect with backoff and begin again from the new snapshot.
An idle update can keep the manager PID while changing `pool_id`. Use
the generation from `hello` to detect that boundary, even when no job
numbers were reused.

## Version 1

Each LF-terminated UTF-8 JSON object fits in 65,536 bytes including the LF.
Buffer partial reads up to that limit. Ignore unknown fields. Every record
carries these fields.

| Field | Meaning |
| --- | --- |
| `v` | Schema version, currently 1. |
| `type` | Record type from the table below. |
| `pool_id` | Opaque pool generation. Clear selections and rate baselines when it changes. |
| `seq` | Consecutive records starting at 1 on each connection. Use this for ordering. |
| `ts_ms` | Unix milliseconds on the source machine. Use a local monotonic clock for time since last contact. |

| Record | Contents |
| --- | --- |
| `hello` | Server `version` (build revision), optional `release` (tag), `hostname`, `os`, `capabilities` and `interval_ms`. Always first. |
| `overview` | Complete current overview immediately after hello and at the requested interval, 250 ms by default or 1 s. Also serves as a heartbeat. |
| `solo` | The updated `solo` object or explicit `null` on release. A new owner can replace a previous one directly. |
| `job_finished` | One terminal `job` with `id`, `label`, `total`, `done`, `failed`, `result` (`success`, `failure` or `cancelled`) and `code`. A retry is part of its job. |
| `gap` | `reason: "overflow"` means transitions were lost. The very next record is an authoritative overview. History across the gap is incomplete. |

See [an example stream](cmd/ripsaw/testdata/watch-v1.jsonl) with synthetic
jobs and anonymized host metadata. The pool sends transitions in event-loop
order. Discard a partial last record. On malformed input, a sequence
discontinuity, a changed generation within a stream or an unsupported
version, discard the stream and reconnect. Never infer a successful job or
a solo release from a gap or disconnect.

## Reading an overview

- `pid` identifies the server. `budget`, signed `balance`, `max_live`, `sample_ms`,
  `accounting` and `starts` follow [status](RUNNERS.md#inspect-a-wait-from-another-terminal).
  Read `starts` as an unsigned 64-bit count of launched attempts including retries.
- `counts` gives `jobs` (outstanding submissions), `running` (live attempts)
  and `waiting` (remaining inputs or retries). `groups` lists at most 16 exact
  labels, solo owner first, then running labels and waiting labels in
  submission order. `omitted` gives the remaining distinct `groups` count
  and the same three counts. Visible totals plus omitted totals equal `counts`.
- Each group includes `label`, `jobs`, `running`, `waiting`, `cpus` and `holds`.
  `cpus` sums the latest rates and is null while a live reading is incomplete
  or pending. Zero can describe a live sleeper. The admission charge uses
  two aggregate windows. `holds` maps reasons to waiting input counts.
  `held` is present when one reason accounts for the entire waiting group.
- `solo` is null for shared use. Otherwise it gives `id`, `label`, optional
  `why`, and `state`. `waiting` yields `ordinary_turns` starts, `draining`
  reports the number of other live commands under `draining`, `active`
  restricts launches to this job and `ending` keeps the restriction until
  cleanup finishes. The same shape appears in `solo` events.
- `host` can be null before the first reading. `memory`, `memory_pressure` and
  `disk` have the same meaning as in status. Disk reports at most eight
  contributors and gives `omitted_contributors` if more matched.

## Bounds

One shared producer serves up to eight observers. It stops when the last
observer disconnects. Socket writes and encoding run outside dispatch.
Each connection has a pending batch of up to 64 records. Adjacent
measurements can coalesce. A slow writer may be disconnected.
The stream carries labels and voluntary solo explanations. Keep both
free of private details. It omits arguments, the environment, working
directories, output paths, logs and individual process lists.
