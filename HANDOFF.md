# Ripsaw handoff — 2026-12-19

Ripsaw moves from pop (the owner's Mac) to dude (`dude.local`, macOS arm64, 18 CPUs, 64 GB). This page tells the next agent where things stand.

## State

- **v0.5.17 is released** (2027-01-01). The hosts are dude, pup and burst. burst stops itself when idle; after it starts, check `ssh burst ~/.local/bin/ripsaw version`.
- **What v0.5.0 adds:**
  - learned memory needs, with `--memory-need 6G!` to pin one;
  - live project weights (`set --project P --weight N`) and `--max-weight`, default 4;
  - solo interludes (`--solo-gap`, default 25%);
  - `ripsaw hosts` and `run --host NAME|auto`, which fans `-n` out across hosts;
  - `run --jobserver` for make, ninja and cargo;
  - the MIT LICENSE and a Homebrew formula (`ripsaw.rb` is attached to each release);
  - the rename from label to **job** and from job to **run**, with old flags kept as hidden aliases;
  - the Overview redesign: collapsed jobs, run rows and an ⓘ popover.

  CHANGELOG.md has the full entry.
- **v0.5.17** (2027-01-01): the Mac app's CPU. `Session.redraws(after:)` lets only the readings that change a figure redraw the window, so `ChartClock.bufferMS` covers half a second between them. `RowProgress` is Equatable and `FittingLine` picks a wording by measured width, in place of ViewThatFits. The charts' samples are memoryless on Apple GPUs. Replay harness and results: `~/Documents/Ripsaw-tests/app-cost/`. No Go changes.
- **v0.5.16** (2026-12-31): `cpu_load` in the feed's `rates` (`meter.LoadAverage`) fills the side panel's Load row, and `host.runnable_threads` is a 5 second average of threads running or ready (`Counters.Since` in `internal/meter/meter.go`; macOS averages it itself). Admission uses neither. Ten runs on burst found that `--max 48` finished 192 of Neo's mutants 16% later than `--max 96`, and that longest first finished them 4% sooner, so the start rule stays as it is. Method, harness, and results: `~/Documents/Ripsaw-tests/oversubscription/`. A test on dude found that a hot, slowed Mac still finishes more with every CPU busy: `~/Documents/Ripsaw-tests/heat/`.
- **v0.5.15** (2026-12-30): `coreAxis` shows in Stacked as well as Heatmap, and the heatmap grid has no wider gap between kinds of core. No Go changes.
- **v0.5.14** (2026-12-30): `coreAxis` (`app/Mac/Charts.swift`) draws a thin line for each kind of core beside the heatmap. The website's pictures come from design scenes 40 to 42 (`siteExample` in `PreviewData.swift`). No Go changes.
- **v0.5.13** (2026-12-30): the pool keeps a tally of each job's ended runs (`tally.go`, `tally` in the watch feed, capability `job_tally`), and `run --job-total N` declares the size of a job submitted as many runs. `stale` in `tally.go` decides when a job starts over. The app's row takes its numbers from `TaskCounts` (`app/Core/Telemetry.swift`), and the bar's four colors are the same in every theme (`Progress` in `RipsawApp.swift`). The hello line names the kinds of core, for the heatmap's order.
- **v0.5.12** (2026-12-30): on a Mac, `exec` clears the CPU time a process inherited from its children. `family.delta` (`internal/meter/session.go`) took that for a bad scan and lost the whole task's readings until the process ended, so the task was charged one CPU. LESSONS.md has the account. No app changes.
- **v0.5.11** (2026-12-30): `Ripsaw.app` holds the `ripsaw` command (`Contents/Helpers/ripsaw`, built by `scripts/app-command.sh`), and `Ripsaw.dmg` replaces the `.zip`. `install.sh` installs the app on a Mac through `app/install.sh`, which is the installer all the Mac apps share: change it in `shreeve/homebrew-tap`, never here. Releases are cut from there with `release/release ripsaw X.Y.Z`; the workflow leaves a draft and the script publishes it. The Mac archives keep `Ripsaw.app` inside, because `ripsaw update` takes it from there. A command in the app needs the entitlement in `scripts/command.entitlements`, or macOS drops `DYLD_…` variables from every job.
- **v0.5.10** (2026-12-30): `PlotTrack.tip` returns nothing without a width; a zero-width chart gave `TipDot` a NaN position, and Core Animation ended the app. No Go changes.
- **v0.5.9** (2026-12-29): releases sign and notarize `Ripsaw.app` (`scripts/sign-app.sh`, four repository secrets, certificate expires 2028-01-29) and attach a cask, `ripsaw-app.rb`. The tap is updated by hand; see `contrib/homebrew/README.md`. The handover no longer makes client sockets blocking (`rawFD` in `handoff.go`), which could hang the switch; LESSONS.md has the account.
- **v0.5.8** (2026-12-29): with Reduce Motion on, the charts step behind the 900 ms buffer (`ChartClock.settled`), so the last heatmap cell keeps its width. The CLI is in `shreeve/homebrew-tap`; `contrib/homebrew/README.md` has the steps for each release. No Go changes.
- **v0.5.7** (2026-12-23): app CPU and memory. `Ticker` in `PlotRenderer.swift` scrolls the traces and dot outside SwiftUI while nothing else in the plot moves; `Presence` stops drawing while no window can be seen; the window frame reads `Monitor.standing`, never `session`; `Reading` is a reference with copy-on-write, and `History` slims readings over 65 s old. Two test readings looked hidden while the window was partly on screen, cause unknown, so a hidden app re-checks with every reading. Not tried: the menu bar panel with the main window closed. Evidence: `~/Documents/Ripsaw-tests/v057/`. No Go changes.
- **v0.5.6** (2026-12-23): the Mac app leaked every watch block it read; `Child.drain` now has an autorelease pool per read, and `testLongWatchReleasesMemory` guards it. No Go changes.
- **v0.5.5** (2026-12-22): `set --job` limits kept in `state.json`, wait reasons in history, two-step start for fan-out chunks. Review and the memory-queue study: `~/Documents/Ripsaw-tests/v055/`. The study's bounded turn (`memory-queue.patch` there) is not taken: no live case yet, and more large runs waited over 2 h.
- **v0.5.4** (2026-12-22): a run's tasks have memory reserved as a group once it has 20 clean tasks of its own and its job 50; quick small tasks may pass the memory queue; the app offers Relaunch when `ripsaw update` replaced it; sizes read MB and GB. Reviews and evidence: `~/Documents/Ripsaw-tests/v054/`.
- **v0.5.3 is released** (2026-12-21): an unmeasured one-task run is charged its job's learned CPU while it ramps (to 80% of the learned median or 30 s), and the next start of that job waits only when the learned figure does not fit; status names the run holding the memory turn with a set-aside breakdown; a low-disk warning (below the reserve, 5 GB by default) in status, the feed and the app; RUNNERS.md lessons on thread caps, job names and load tests. Notes and review: `~/Documents/Ripsaw-tests/v053/`.
- **v0.5.2 is released** (2026-12-21): macOS task CPU counts descendants that leave the task's session; the app's Jobs figure counts every job (overflow included, "~" when estimated); a `host_memory` feed block and a Memory panel (first, above Disk I/O and Network); focus rings only after keyboard navigation. Notes and review: `~/Documents/Ripsaw-tests/v052/`.
- **v0.5.1 is released** (2026-12-21): `run --name`, `run --ok-exit`, `set --run ID --last K`, idle kept across restarts with `status` exiting 0 without a pool, and the watch feed as the one host-stats source on Linux and macOS (`cpu_ticks`, `rates`). Build notes: `~/Documents/Ripsaw-tests/v051/BUILD.md`.
- **Reviews:** a cold review found 4 high and 6 medium bugs, all fixed with regression tests. A second review found one more, learned memory taken from runs that declared less, fixed in 19061c9. The notes are in `~/Documents/Ripsaw-tests/v050/` (`review.md`, `rereview.md`, `fixpool-notes.md`, `fixcmd-notes.md`).
- **Checked on screen:** the Overview's collapsed jobs and run rows. The ⓘ popover, which shows on hover, has not been checked.
- **Second-review nits, not fixed:**
  - with make 4.2/4.3, ninja runs without the jobserver;
  - during an interlude the pool sends a solo update about every 0.2 s.

## Open decisions for the owner

1. Rename the JSON field names (`label`, `job_id`) in v0.6, keeping the old names alongside for one release.
2. Whether burst stays up. It costs money and holds `~/gate-logs` (390 MB).

## Known gaps

- There is no wake hook for burst.
- GNU make 4.2/4.3 support for `--jobserver` was tested only against a fake make.
- **Remove in v0.6:** the Mac app's fallbacks for pools before v0.5.1, which send no `cpu_ticks` or (on macOS) `rates`: `Monitor.startProcessors`/`localTicks` and `sampleIO` with `HostIO.c`'s readers for the local Mac, and `Client.processorStream`'s python script over ssh for remote Linux. Each is marked in the code.

## Terms

project `rig` → job `rig:views` → run 2621326 (one `ripsaw run`) → task.

The JSON and wire formats keep the old field names through v0.5.x.

See TRANSFER.md in `~/Documents/Ripsaw-tests/handoff/` for the move to dude.
