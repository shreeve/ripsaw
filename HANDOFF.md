# Ripsaw handoff — 2026-12-19

Ripsaw moves from pop (the owner's Mac) to dude (`dude.local`, macOS arm64, 18 CPUs, 64 GiB). This page tells the next agent where things stand.

## State

- **Released and running everywhere:** v0.4.11 on pop, pup, burst and dude.
- **On `main`, not released:** v0.5.0. Everything is merged, and all tests, vet, the race tests and the app's `swift test` pass. CHANGELOG.md has the full v0.5.0 entry.
- **What v0.5.0 adds:**
  - learned memory needs, with a pin syntax `--memory-need 6G!`;
  - live project weights (`set --project P --weight N`) and `--max-weight`, default 4;
  - solo interludes (`--solo-gap`, default 25%);
  - `ripsaw hosts` and `run --host NAME|auto`, which fans `-n` out across hosts;
  - `run --jobserver` for make, ninja and cargo;
  - the MIT LICENSE and a Homebrew formula;
  - the rename from label to **job** and from job to **run**, with old flags kept as hidden aliases;
  - the Overview redesign: collapsed jobs, run rows and an ⓘ popover.
- **Review:** a cold review found 4 high and 6 medium bugs, and all are fixed with regression tests. The notes are in `~/Documents/Ripsaw-tests/v050/` (`review.md`, `fixpool-notes.md`, `fixcmd-notes.md`).

## Before tagging v0.5.0

1. Get a short second review of the fixes. Focus on the interlude rule in `internal/pool/interlude.go`, learned memory in `learned.go`, and fan-out re-queueing in `cmd/ripsaw/place.go`.
2. Check the new Overview on screen. No agent has looked at it visually.
3. Release as usual: `git tag -a v0.5.0 -m v0.5.0 && git push origin v0.5.0`. Then update every host: `ripsaw update --cli-only` on the Mac and `ssh HOST '~/.local/bin/ripsaw update'` for pup, burst and dude.local.
4. Update the coach playbook (`~/Documents/Ripsaw-tests/RIPSAW-COACH.md`) to the new words and flags, and tell the agents.

## Open decisions for the owner

1. Rename the JSON field names (`label`, `job_id`) in v0.6, keeping the old names alongside for one release.
2. Add `Formula/ripsaw.rb` from each release to the existing `shreeve/homebrew-tap`.
3. Whether burst stays up. It costs money and holds `~/gate-logs` (390 MB).

## Known gaps

- Standing `--max-job` limits are lost when a pool restarts.
- History lacks the solo flag, weight and hold reason.
- A fanned-out chunk that loses its connection is not retried elsewhere.
- There is no wake hook for burst.
- GNU make 4.2/4.3 support for `--jobserver` was tested only against a fake make.

## Terms

project `rig` → job `rig:views` → run 2621326 (one `ripsaw run`) → task.

The JSON and wire formats keep the old field names through v0.5.x.

See TRANSFER.md in `~/Documents/Ripsaw-tests/handoff/` for the move to dude.
