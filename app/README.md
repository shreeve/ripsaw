# Ripsaw for macOS

The native viewer targets macOS 14 and later. [Install it](../README.md#mac)
with one command, Homebrew or `Ripsaw.dmg`. The `ripsaw` command is inside it,
at `Contents/Helpers/ripsaw`, and the installers link to that. The app uses an
installed command first and falls back to its own.

The app updates itself with Sparkle, and `ripsaw update` replaces it too. After
an update the app moves the pool to the new version, and updates a separate
command if there is one. If `ripsaw update` replaces the app while it is open,
the window says so and offers Relaunch.

## Build from source

Open this folder’s Xcode project with the shared Ripsaw scheme,
or use full Xcode and Go from a terminal in this directory. An app built in
Xcode itself has no command inside; `build.sh` adds it.

```sh
swift test
bash build.sh --open
```

The build script signs ad hoc, checks the signature and writes
`DerivedData/Build/Products/Release/Ripsaw.app`.
This build is unsandboxed so it can launch the CLI and SSH. It is for local use.
It has no Developer ID signature or notarization. To make one that does, set
`SIGN` to your Developer ID identity and `NOTARY_PROFILE` to a `notarytool`
profile (default `notary-tool`); see `scripts/sign-app.sh`.

## Switching machines

The header's target switcher and the Target menu use the ordered list in
`~/.config/ripsaw/config.json`. The first slot always represents this Mac. Without
a config file the list contains only This Mac. A minimal example follows.

```json
{
  "targets": [
    { "name": "This Mac", "local": true },
    { "name": "Builder", "ssh": "build-host" }
  ]
}
```

The Overview icon beside the switcher (⌘A, outside a text field) opens a card for every host. Open
the chevron, then use + to save an SSH alias and − to forget one. Removing the selected remote
returns to the local Mac. The Telemetry switch beside each host pauses or
resumes its observers without changing any runs. New hosts collect by default.
A paused host stays in the list and shows a pause icon. The setting is saved
as `"paused": true` on that target. The app also recognizes `"active": false`
and `"inactive": true`. Use Target → Reload Targets after external edits.
⌘1 through ⌘9 follow file order. ⌘F filters the job list by name.
Select a workload to see details. In a narrow window the side panel moves
behind an Inspector button in the status bar. The status bar reads
"Connected · Ripsaw 0.3.2 · running 3d 4h" (the pool's release and uptime, each
left out when an older pool omits it) and says how long the feed has been quiet
when it is stale. A host that has dropped offers Reconnect. ⌘R refreshes the current local snapshot or reconnects the observer.
⌘N starts a detached local run. Use ⌘, for appearance, size and CLI settings.

The theme menu in the header picks a color theme: Apple, Vibrant, Forest,
Winter or Pastel, each in light and dark. ⌘T cycles to the next one. View → View
Size offers Small, Medium and Large, which scale the whole window. ⌘= and ⌘-
step the size and ⌘0 returns to Medium, the default. The choices are remembered.

Each SSH alias must already work with public-key or agent authentication and a
verified host key. The main observer uses the remote `~/.local/bin/ripsaw`. SSH
runs without a terminal, forwarding or interactive prompts. The app never writes
SSH configuration. Switching targets keeps the current machine and readings together
until the next host supplies a full overview or reports an error. Ripsaw starts
an independent observer for every active target at launch, including hosts you
have yet to select. Each keeps up to 15 minutes of history in memory. Closing
the window leaves collection running in the menu bar. Quit to stop all observers.

## Reading the dashboard

The large CPU count is the host's logical processor count. The adjacent
percentage includes all activity on the host. The dashed line marks the
pool budget, which can differ from the number of logical CPUs.

The chart switch remembers your selection across hosts. ⌘G (View → Show CPU Heatmap
or Show Stacked CPU Chart) toggles it.

- **Stacked** breaks down CPU use by workload color.
- **Heatmap** puts one logical CPU in each row. The fastest kind of core is at
  the bottom, and each kind is in OS order, so a CPU never changes rows. A
  thin line beside the numbers breaks between the kinds, so its parts show how
  many CPUs of each kind there are. An icon
  names each: a filled bolt for the fastest, an outlined bolt for a Mac's
  Performance cores below Super ones, a leaf for Efficiency and a battery for
  Low-power. Hover over them for the name and count. Stacked shows the icons
  and the line too, though its heights are amounts of work and not particular
  CPUs. A host with one kind of core, or a pool before v0.5.13, has neither,
  and plain OS order. Hover to see the
  CPU's number and kind and the average percentage busy for that time slice. Darker cells indicate more work in Light mode.
  Brighter cells indicate more work in Dark mode. A blank means missing data.
  Hover over a gap in the grid to check whether the host total is still available.
  The grid stays fixed as time passes. Each cell averages measured activity
  over the time it represents, so older cells cover longer intervals.
  The blue line shows total host usage.

Each connected watch collects separate processor counters about every 250 ms
in both chart modes. The reader runs independently of the dashboard and
buffers up to 128 samples per host (about 32 seconds) while the UI is busy.
A gap in pool events leaves the separate CPU reader running. Pausing a host
or reconnecting still starts a fresh counter baseline. When the dashboard
falls behind, the watch batches adjacent run completions in order to leave
room for CPU updates.

The reader uses Mach on this Mac. On Linux, a second read-only SSH connection
runs a fixed Python 3 command to read /proc/stat. It requires no host
installation when Python 3 is available. Switching hosts or chart modes keeps
both streams running. A failed processor stream retries independently. No per-CPU history
is inferred from a host total. CPU rows represent processing activity across
all applications and do not identify which run used each processor.

The stacked CPU chart shows measured CPU equivalents by workload. The line is
whole-machine usage. A triangle marks a reading above the scale. Hover for the
raw numbers and observed Solo details. With the CPU chart focused, use the
left and right arrows to inspect samples and Escape to exit inspection.
Amber marks draining and violet marks
exclusive intervals. During a partial reading the chart keeps measured workloads
visible and withholds the pool total. Gray fills the space between the colored
workloads and the whole-host line. This can include other applications and work
without a CPU reading. Hover identifies workloads with missing readings.
CPU traces show a trend. After projecting timestamps onto the curved axis,
the renderer averages neighboring measurements with a smooth weight across
each sample’s visible width and draws a point about every 1.5 screen points.
This reduces fine detail in compressed history and softens short peaks.
Each workload uses only its measured samples. A missing host measurement
breaks the host line and its fill. Stream gaps break the traces.
Hover, the live counters and overshoot flags still use the original readings. Six colors distinguish
workloads. Additional groups share a neutral color. CPU, disk and network share a
15-minute axis. The live edge moves at one chart width per minute and slows
continuously toward the left. Charts move 10 times a second while Ripsaw is the
active app and 5 times a second behind another app. The heatmap moves with the
window's own redraws there. Nothing is drawn when out of view. **Time scale** sets the share of the width
given to the latest minute (20–80% in 5% steps, default 50%). Reset restores the default.
Changing the curve preserves recorded samples and the observer cadence.
Disk I/O and Network lines show a time-weighted trend, with faint shading
up to the measured peaks. The smoothing window extends 1.5 seconds on each
side near Now and widens to 8 seconds per side in older history. It stops
at missing readings. The live numbers and hover values use raw samples.
After time projection, dense spans use a width-weighted mean within each
physical pixel column. A translucent range preserves short spikes. Sparse
segments retain their subpixel positions. Metal and the Canvas fallback use
the same geometry. The graph uses a monotonic clock with a 1,150 ms buffer.
Near Now, a 550 ms smoothing radius and fixed 50 ms time steps let the
line and its dot ease through changes together as new readings arrive.
The window redraws for new figures twice a second, when they change, and at
once for a solo run or a lost feed. A zero-bounce spring eases the CPU meter
between samples on the same host and stream. Reduce Motion disables this
animation and continuous scrolling. The charts then step with each reading,
behind the same buffer.

## Jobs, runs and tasks

A job is a name such as `rig:views`. Each `ripsaw run` under it is a run, and a
run has tasks. The list shows one row per job, closed at first. Click the row
or its chevron to show its runs; Option-click opens or closes every job. Several
jobs can stay open, and the open set is kept per host across refreshes and
relaunches. A job with one run opens straight to that run's details. A job with
more lists its runs, running first (longest running first) and then waiting
(longest waiting first). The first 20 show, then "Show N more". The feed lists
16 runs per job; on this Mac local status lists the rest, and a remote host
says "and N more runs". Click a run to see its holds, command, results folder,
timing, limits, running tasks and failures. The solo mark follows a run's name.

Hover a job row for its ⓘ button (always present for VoiceOver, and as "Show
Details" in the row's context menu and accessibility actions). Its popover says
why the job's runs wait, its job, run, time and host limits and where each comes
from, its project weight and memory need with their sources, and its CPU,
memory in use, average task time and outlook. Weight, memory need and memory in
use come from this Mac's status; the watch feed doesn't carry them, so a remote
host's popover says so.

A row with a known total shows `7 of 23 done (2 failed) · 14 running · 2 waiting`
with the percentage at the right, a bar whose full width is every task (green done, red
failed, yellow running, gray not started), and the times below it with the time left at the right. Done includes failed tasks,
and so does the percentage. The parts always add up to the total; tasks
that no run has submitted yet are "to come", and cancelled ones have their own
count. The total comes from the `-n` of a job's only run, or from
`run --job-total N` when a job is submitted as many runs. Without one there is
no bar and no percentage: `7 done · 21 running`, still counting the runs that
ended (pools from v0.5.13), and the longest-running task's time instead of the
time elapsed. A narrow row leaves out the waiting count, then the running one;
the done count, failures and percentage always stay. The job's name has its
number of runs under it unless every run is a single task, where the counts
already say it.
A run's completion rate comes from up to 60 seconds of uninterrupted
observations. It counts successful and failed tasks and requires at least 10
seconds, three done tasks, ongoing work and recent progress. The time left uses
that rate while a queue remains; gaps and identity changes reset it. With
`--job-total` it uses the job's own pace since its first start, from five done
tasks on.
Elapsed time starts at the first launch reported by the host.
Only an explicit successful completion of a matched run can fill and fade a row.
The strip above the list totals tasks done, with the failures among them in red. A pool
that reports totals gives counts since it started. For an older pool the app
counts the runs it saw end since it connected. The chart tooltip shows tasks
started per second, counting attempts including retries over a rolling
three-second window. The host panel's free figure is the spare CPU: the budget
balance, never more than the host's idle CPU.

Older observers show running tasks and nonzero waits without a progress bar. Remote disk and network rates
require the rates extension. Disk pressure and disk waits remain available where
reported. Local host counters are used only for this Mac.

## Behavior and limits

The viewer requests 250 ms updates for each active host, even in the menu bar. A read-only watch never starts the pool. A local CLI without watch
support can provide a passive snapshot. Open rows load full local details
on demand. Recent results come from
terminal events. A disconnected view retains its last reading. Gaps break charts.
The live protocol reports no CPU total for omitted runs and no guaranteed
alignment between host and pool CPU windows. These readings are kept separate.

Starting a run explicitly runs the local CLI with detached output. Closing the
app leaves accepted work running. Use one argument per line. The output sheet
reads a known result file and can reveal its directory. No remote controls are
available. Pool settings are informational and cancellation is unavailable until
the engine supports atomic identity checks.

## Verification

```sh
TEST_RIPSAW="$HOME/.local/bin/ripsaw" swift test
TEST_RIPSAW_SSH=build-host swift test --filter testOptionalRemoteObserver
```

The optional local test uses a fresh temporary home. The SSH test reads only
the first overview or a no-pool response. The checked-in engine replay is in
`../cmd/ripsaw/testdata/watch-v1.jsonl`. Use WATCH_TRACE to test an equivalent
private recording. The legacy schema is tested separately when present.

For isolated testing, start the built app with the same absolute private directory
used by the test CLI. Do not submit tests to the normal pool.

```sh
export RIPSAW_HOME="$(mktemp -d /tmp/ripsaw-ui.XXXXXXXX)"
bash build.sh --open -poolHome "$RIPSAW_HOME" -cli "$HOME/.local/bin/ripsaw"
```

With a live local pool and two trusted, running Linux pools, run
`bash Checks/telemetry.sh host-one host-two` to exercise background collection,
a 12-second main-thread stall, pause, resume, removal and relaunch with a
temporary target list. The check uses read-only connections and never edits
your target list.

For the native switching regression, use a dedicated Ripsaw test instance in
Light appearance at 1240 × 792 points with three configured, reachable pools.
The check needs screen recording and keyboard event permissions. It posts 30
target shortcuts to that instance, checks the window in memory and stops on a
missing dashboard region or unexpected selection sequence.

```sh
swiftc -parse-as-library Checks/Switching.swift -o /tmp/ripsaw-check-switching
/tmp/ripsaw-check-switching "$RIPSAW_TEST_PID"
```

## CPU meter regression check

Launch a separate window with a synthetic watch stream from the app directory.

```sh
open -n DerivedData/Build/Products/Release/Ripsaw.app --args \
  -ApplePersistenceIgnoreState YES -cli "$PWD/Checks/Meter.py"
```

The 20-CPU fixture alternates between 40%, 60%, 70% and 90% at 250 ms intervals.
As Pool, Host and Idle cross 10 CPUs, each dot, label and decimal point
should stay in place.
At 60 fps the blue edge should move through multiple positions between changes,
including rapid reversals, and settle during the 60% hold. The number should
always match an actual sample. With Reduce Motion enabled, expect immediate
width changes. Quit the test instance when finished.

## Native design review

To preview a busy 96-CPU host without starting a pool, paste this from the
`app` directory on a Mac with full Xcode. The Debug build generates the data
for scene 37 in memory. The `-fixture` flag enables preview mode.

```sh
xcodebuild -project Ripsaw.xcodeproj -scheme Ripsaw -configuration Debug \
  -destination 'platform=macOS' -derivedDataPath "$PWD/DerivedData" build &&
open -n DerivedData/Build/Products/Debug/Ripsaw.app --args \
  -ApplePersistenceIgnoreState YES -fixture "$PWD" -cpuChartStyle stacked \
  -scene 37 -appearance Light -uiSize 1
```

Use `-scene 36` for a still example or `-appearance Dark` for dark mode. Both
progress scenes show synthetic workload counts and timings in Stacked view.
They do not generate per-CPU readings for the heatmap. Other design scenes
such as 27, 32 and 34 need a separate fixture directory passed to `-fixture`.
Those private reference files are excluded from Git and the app bundle.

The website's pictures come from scenes 40 (at work), 41 (solo) and 42
(overview), which do fill the heatmap. Add `-viewing builder` for the Linux
host and `-expand label:web:tests` to open a job. Both light and dark work.

Capture the native window without shadow on a 2× display. Screen 35 hosts
the same Tray view in an isolated window for review.

| Design screens | Implementation and review status |
| --- | --- |
| 27, 34, 35 | Overview, exclusive owner, queue, inspector and menu content captured in both appearances. The system supplies native window buttons and menu chrome. |
| 28–31, 33 | Scheduling context is now inline on the CPU chart. Network display remains optional. |
| 01–05, 13–14, 23, 32 | Jobs, attempt expansion, holds, progress, filtering, compact inspector and job drill-down. Captured Jobs, compact and job views. The live table uses on-demand details. |
| 08–12, 18–22, 24–26 | Local submission modes, Solo status, detached results, idle and offline views, menu, preferences and token help. Alternate sheets and recovery paths still need visual review. |
| 06–07, 15–17 | Read-only settings and stale state. Pool mutations, cancellation and expired confirmation flows await guarded engine operations. |

The native app uses system typography. Reference-only navigation and simulated
recovery buttons are omitted. Keyboard and VoiceOver coverage, physical sleep
and wake, long-duration profiling and full visual parity across all states still
need review.
