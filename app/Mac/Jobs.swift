import SwiftUI

/// What an open row shows below it. A run shows why it waits, its command,
/// folder and timing, its limits, its slowest running tasks, its latest
/// failures and a Cancel button. A job with one run opens straight to that
/// run. The "More jobs" row says why it has no detail. Live from the feed
/// and, on this Mac's host, from local status refreshed every second.
struct JobDetails: View {
    @Bindable var m: Monitor
    let group: Group
    /// The job's row when `group` is one of its runs.
    var job: Group?

    var body: some View {
        if group.other == true {
            Text("Jobs past the busiest 16 share this row as one sum, so it has no per-run detail.")
                .foregroundStyle(Ink.muted).font(.system(size:ui(12)))
        } else {
            let running = job.map { runs(of:$0,m).filter { $0.live > 0 }.compactMap { $0.progress?.job_id } }
                ?? (group.live > 0 ? [group.progress?.job_id].compactMap { $0 } : [])
            RunDetails(m:m,group:group,holds:holdWords(m,group,job,running:running))
        }
    }
}

/// A job's runs: the feed's list, then any more that local status names.
@MainActor func runs(of g: Group,_ m: Monitor) -> [Group] {
    guard g.jobs > 1 else { return [] }
    let local = m.endpoint.remote ? [] : (m.session.detail?.members(of:g) ?? [])
    return RunList(feed:g.members,local:local,limit:Int.max).shown
}

/// Why work waits, in plain words. A solo blocker names who it waits behind.
@MainActor func holdWords(_ m: Monitor,_ g: Group,_ job: Group?,running: [Int]) -> [HoldWords] {
    var words = g.holdWords(label:job,running:running,pool:m.current?.pool)
    if let why = m.session.history.blocker(for:g,host:m.endpoint.name), why.hasPrefix("Blocked"),
       let i = g.holds.sorted(by:{ $0.value != $1.value ? $0.value > $1.value : $0.key < $1.key }).firstIndex(where:{ soloHoldRun($0.key) != nil }) {
        words[i].why = why
    }
    return words
}

/// Each hold: why in warn color, the setting behind it muted, then what runs now.
struct HoldLines: View {
    let words: [HoldWords]
    var muted: Color = Ink.muted
    var body: some View {
        ForEach(words,id:\.text) { w in
            (Text(w.why).foregroundColor(Ink.warn)
             + Text(w.setting.map { " " + $0 } ?? "").foregroundColor(muted)
             + Text(w.after.map { " " + $0 } ?? "").foregroundColor(Ink.warn))
                .fixedSize(horizontal:false,vertical:true)
        }
    }
}

private struct RunDetails: View {
    @Bindable var m: Monitor
    let group: Group
    let holds: [HoldWords]
    @State private var confirming = false

    var body: some View {
        let job = m.session.detail?.job(for:group)
        let id = job?.id ?? group.progress?.job_id
        let d = JobDetail(group:group,job:job,tasks:job.flatMap { m.session.detail?.byJob[$0.id] } ?? [],
                          sent:id.flatMap { m.session.commands[$0] },sentDir:id.flatMap { m.session.dirs[$0] },now:m.current?.stamp)
        VStack(alignment:.leading,spacing:ui(10)) {
            HoldLines(words:holds)
            if let command = d.command {
                Text(command).font(.system(size:ui(12),design:.monospaced)).lineLimit(1).truncationMode(.middle)
                    .textSelection(.enabled).help(command)
            } else if d.id != nil && !m.session.supportsDetail && job?.command == nil {
                // An older pool never sends it: say so once, not as if it were on its way.
                Text(oldPool).foregroundStyle(Ink.muted)
            }
            if let dir = d.dir {
                Label(dir,systemImage:"folder").foregroundStyle(Ink.muted).lineLimit(1).truncationMode(.middle)
                    .textSelection(.enabled).help("Working directory: " + dir)
            }
            if let folder = d.folder {
                Label(folder,systemImage:"tray.full").foregroundStyle(Ink.muted).lineLimit(1).truncationMode(.middle)
                    .textSelection(.enabled).help("Results folder: " + folder)
            }
            if let timing = d.timing { Text(timing).foregroundStyle(Ink.muted) }
            if let limits = d.limits { Text(limits).foregroundStyle(Ink.muted) }
            if !d.running.isEmpty {
                Grid(alignment:.trailing,horizontalSpacing:22,verticalSpacing:4) {
                    GridRow {
                        Text("Running task").gridColumnAlignment(.leading)
                        Text("Try"); Text("Running for"); Text("CPUs")
                    }.font(.system(size:ui(11),weight:.semibold)).foregroundStyle(Ink.muted)
                    ForEach(d.running) { r in
                        GridRow {
                            Text(r.task.formatted())
                            Text(String(r.attempt))
                            Text(duration(Int(r.seconds)))
                            Text(decimal(r.cpus))
                        }
                    }
                }
                if d.moreRunning > 0 { Text("+\(d.moreRunning.formatted()) more running").foregroundStyle(Ink.muted) }
            }
            if !d.failures.isEmpty {
                VStack(alignment:.leading,spacing:ui(3)) {
                    Text("Failed").fontWeight(.semibold).foregroundStyle(Ink.bad)
                    ForEach(d.failures,id:\.self) { Text($0) }
                    if d.moreFailures > 0 { Text("+\(d.moreFailures.formatted()) more").foregroundStyle(Ink.muted) }
                }
            } else if let failed = group.progress?.failed, failed > 0 {
                Text(taskCount(failed,"task") + " failed").foregroundStyle(Ink.bad)
            }
            if let id = d.id, !m.endpoint.remote {
                Button("Cancel run…") { confirming = true }.buttonStyle(Pill()).disabled(m.busy || !m.session.connected)
                    .confirmationDialog("Cancel run \(String(id)) of \(group.label)?",isPresented:$confirming) {
                        Button("Cancel run",role:.destructive) { m.cancel(job:id,label:group.label) }
                        Button("Keep running",role:.cancel) {}
                    } message: { Text("Running tasks stop now. Waiting tasks never start.") }
            }
        }.font(.system(size:ui(12))).monospacedDigit().frame(maxWidth:.infinity,alignment:.leading)
    }
}

/// A job's details popover: why its runs wait, its limits and where they
/// come from, weight, memory need, counts and what it uses now.
struct JobPopover: View {
    @Bindable var m: Monitor
    let id: String
    /// The row's group, used when the job has just left the reading.
    let fallback: Group

    var body: some View {
        let g = m.current?.groups.first { $0.id == id } ?? fallback
        let list = runs(of:g,m)
        let history = m.session.history
        let local = !m.endpoint.remote
        let facts = JobFacts(group:g,runs:list,status:local ? m.session.detail?.detail : nil,
                             tasks:local ? m.session.detail?.byJob ?? [:] : [:],pool:m.current?.pool)
        let running = (list.isEmpty ? [g] : list).filter { $0.live > 0 }.compactMap { $0.progress?.job_id }
        let holds = holdWords(m,g,nil,running:running)
        VStack(alignment:.leading,spacing:ui(12)) {
            VStack(alignment:.leading,spacing:ui(3)) {
                Text(g.label).font(.system(size:ui(15),weight:.semibold)).lineLimit(1).truncationMode(.middle)
                Text(([g.taskSummary] + [g.jobs == 1 ? g.progress?.job_id.map { "run " + String($0) } : taskCount(g.jobs,"run")].compactMap { $0 })
                    .joined(separator:" · ")).foregroundStyle(.secondary)
            }
            if !holds.isEmpty {
                section("Why its runs wait") { HoldLines(words:holds,muted:.secondary) }
            }
            if let solo = facts.solo { section("Solo") { line(solo) } }
            if !facts.limits.isEmpty {
                section("Limits") { ForEach(facts.limits,id:\.name) { line($0) } }
            }
            let shares = [facts.weight,facts.memory].compactMap { $0 }
            if !shares.isEmpty {
                section("Share and memory") { ForEach(shares,id:\.name) { line($0) } }
            }
            section("Now") {
                let cpus = history.steadyCPUs(g)
                line(.init(name:"CPU",value:(history.cpusEstimated(g) ? "~" : "") + decimal(cpus) + " CPUs",
                           source:g.each(cpus)))
                if let mem = facts.memoryInUse { line(mem) }
                if let avg = history.averageTask(for:g) {
                    line(.init(name:"Average task",value:(avg.estimated ? "~" : "") + taskTime(avg.seconds)))
                }
                if let eta = history.outlook(for:g) { line(.init(name:"Outlook",value:eta)) }
            }
            if let note = facts.localOnly {
                Text(note).font(.system(size:ui(11))).foregroundStyle(.secondary).fixedSize(horizontal:false,vertical:true)
            } else if local && m.session.detail == nil {
                Text("Reading this Mac's status…").font(.system(size:ui(11))).foregroundStyle(.secondary)
            }
        }
        .font(.system(size:ui(12))).monospacedDigit().lineLimit(nil)
        .frame(width:ui(380),alignment:.leading).padding(ui(16))
        // System colors on the popover's own material, as the time-scale popover does.
        .foregroundStyle(.primary).presentationBackground(.regularMaterial)
    }

    private func section<C: View>(_ title: String,@ViewBuilder _ content: () -> C) -> some View {
        VStack(alignment:.leading,spacing:ui(5)) {
            Text(title).font(.system(size:ui(11),weight:.semibold)).foregroundStyle(.secondary)
            content()
        }
    }

    private func line(_ l: JobFacts.Line) -> some View {
        VStack(alignment:.leading,spacing:ui(1)) {
            HStack(alignment:.firstTextBaseline) {
                Text(l.name).foregroundStyle(.secondary)
                Spacer(minLength:ui(12))
                Text(l.value).fontWeight(.semibold).multilineTextAlignment(.trailing)
            }
            if let s = l.source {
                Text(s).font(.system(size:ui(11))).foregroundStyle(.secondary)
                    .frame(maxWidth:.infinity,alignment:.trailing).multilineTextAlignment(.trailing)
                    .fixedSize(horizontal:false,vertical:true)
            }
        }
        .accessibilityElement(children:.combine)
    }
}

/// The pool's Ripsaw predates run detail. Updating it is the only way the
/// row fills in, so the line says that instead of sounding like a wait.
let oldPool = "Commands and exit codes need a newer Ripsaw on this host"
