import SwiftUI

/// An open row. A job shows what runs, why it waits, its limits, its slowest
/// running tasks, its latest failures and a Cancel button. A label with
/// several jobs lists them, one line each, then details one of them: the
/// job with a running task, or the first. Live from the feed and, on this
/// Mac's host, from local status refreshed every second.
struct JobDetails: View {
    @Bindable var m: Monitor
    let group: Group
    /// The label's row when `group` is one of its jobs.
    var label: Group?
    /// Inside an open label, whose own line already says why it waits.
    var nested = false

    var body: some View {
        if group.other == true {
            Text("Labels past the busiest 16 share this row as one sum, so it has no per-job detail.")
                .foregroundStyle(Ink.muted).font(.system(size:ui(12)))
        } else if group.jobs > 1 {
            let jobs = group.members.isEmpty ? (m.session.detail?.members(of:group) ?? []) : group.members
            VStack(alignment:.leading,spacing:ui(10)) {
                HoldLines(words:holdWords(group,nil,running:jobs.filter { $0.live > 0 }.compactMap { $0.progress?.job_id }))
                if jobs.isEmpty {
                    if !m.session.supportsDetail { Text(oldPool).foregroundStyle(Ink.muted) }
                } else {
                    let stamp = m.session.current?.stamp ?? 0
                    VStack(alignment:.leading,spacing:ui(6)) {
                        ForEach(jobs) { job in
                            VStack(alignment:.leading,spacing:ui(2)) {
                                Text(jobLine(job,now:stamp,cpus:job.progress?.job_id.flatMap { m.session.detail?.cpus(job:$0) },
                                             hold:job.holdLine(labelLive:group.live)))
                                if let c = command(job) {
                                    Text(c).font(.system(size:ui(11),design:.monospaced)).foregroundStyle(Ink.muted)
                                        .lineLimit(1).truncationMode(.middle).textSelection(.enabled).help(c)
                                }
                            }
                        }
                        if let n = group.progress?.omitted_jobs, n > 0 { Text("and \(taskCount(n,"more job"))").foregroundStyle(Ink.muted) }
                        if jobs.allSatisfy({ command($0) == nil }) && !m.session.supportsDetail {
                            Text(oldPool).foregroundStyle(Ink.muted)
                        }
                    }
                    let shown = jobs.first { $0.live > 0 } ?? jobs[0]
                    Divider()
                    Text("Job " + String(shown.progress?.job_id ?? 0)).fontWeight(.semibold)
                    JobDetails(m:m,group:shown,label:group,nested:true)
                }
            }.font(.system(size:ui(12))).monospacedDigit().frame(maxWidth:.infinity,alignment:.leading)
        } else {
            let running = label.map { l in (l.members.isEmpty ? (m.session.detail?.members(of:l) ?? []) : l.members)
                .filter { $0.live > 0 }.compactMap { $0.progress?.job_id } } ?? (group.live > 0 ? [group.progress?.job_id].compactMap { $0 } : [])
            Single(m:m,group:group,holds:nested ? [] : holdWords(group,label,running:running),showCommand:!nested)
        }
    }

    /// A job's command from local status, the feed, or what the feed sent earlier.
    private func command(_ job: Group) -> String? {
        guard let id = job.progress?.job_id else { return nil }
        return m.session.detail?.job(for:job)?.commandLine ?? job.progress?.commandLine ?? m.session.commands[id]
    }

    /// Why work waits, in plain words. A solo blocker names who it waits behind.
    private func holdWords(_ g: Group,_ label: Group?,running: [Int]) -> [HoldWords] {
        var words = g.holdWords(label:label,running:running,pool:m.current?.pool)
        if let why = m.session.history.blocker(for:g,host:m.endpoint.name), why.hasPrefix("Blocked"),
           let i = g.holds.sorted(by:{ $0.value != $1.value ? $0.value > $1.value : $0.key < $1.key }).firstIndex(where:{ $0.key.hasPrefix("solo job ") }) {
            words[i].why = why
        }
        return words
    }
}

/// Each hold: why in warn color, the setting behind it muted, then what runs now.
private struct HoldLines: View {
    let words: [HoldWords]
    var body: some View {
        ForEach(words,id:\.text) { w in
            (Text(w.why).foregroundColor(Ink.warn)
             + Text(w.setting.map { " " + $0 } ?? "").foregroundColor(Ink.muted)
             + Text(w.after.map { " " + $0 } ?? "").foregroundColor(Ink.warn))
                .fixedSize(horizontal:false,vertical:true)
        }
    }
}

private struct Single: View {
    @Bindable var m: Monitor
    let group: Group
    let holds: [HoldWords]
    /// Inside an open label the job list already shows the command.
    var showCommand = true
    @State private var confirming = false

    var body: some View {
        let job = m.session.detail?.job(for:group)
        let id = job?.id ?? group.progress?.job_id
        let d = JobDetail(group:group,job:job,tasks:job.flatMap { m.session.detail?.byJob[$0.id] } ?? [],
                          sent:id.flatMap { m.session.commands[$0] })
        VStack(alignment:.leading,spacing:ui(10)) {
            HoldLines(words:holds)
            if !showCommand {
            } else if let command = d.command {
                Text(command).font(.system(size:ui(12),design:.monospaced)).lineLimit(1).truncationMode(.middle)
                    .textSelection(.enabled).help(command)
            } else if d.id != nil && !m.session.supportsDetail && job?.command == nil {
                // An older pool never sends it: say so once, not as if it were on its way.
                Text(oldPool).foregroundStyle(Ink.muted)
            }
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
                Button("Cancel job…") { confirming = true }.buttonStyle(Pill()).disabled(m.busy || !m.session.connected)
                    .confirmationDialog("Cancel job \(String(id)), \(group.label)?",isPresented:$confirming) {
                        Button("Cancel job",role:.destructive) { m.cancel(job:id,label:group.label) }
                        Button("Keep running",role:.cancel) {}
                    } message: { Text("Running tasks stop now. Waiting tasks never start.") }
            }
        }.font(.system(size:ui(12))).monospacedDigit().frame(maxWidth:.infinity,alignment:.leading)
    }
}

/// The pool's Ripsaw predates job detail. Updating it is the only way the
/// row fills in, so the line says that instead of sounding like a wait.
private let oldPool = "Commands and exit codes need a newer Ripsaw on this host"
