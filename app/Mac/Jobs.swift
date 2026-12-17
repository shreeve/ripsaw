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
                .foregroundStyle(Ink.muted).font(.system(size:12))
        } else if group.jobs > 1 {
            let jobs = group.members.isEmpty ? (m.session.detail?.members(of:group) ?? []) : group.members
            VStack(alignment:.leading,spacing:10) {
                HoldLines(words:holdWords(group,nil,running:jobs.filter { $0.live > 0 }.compactMap { $0.progress?.job_id }))
                if jobs.isEmpty {
                    Text("Per-job detail shown after the pool updates").foregroundStyle(Ink.muted)
                } else {
                    VStack(alignment:.leading,spacing:3) {
                        ForEach(jobs) { job in Text(jobLine(job,label:group)) }
                        if let n = group.progress?.omitted_jobs, n > 0 { Text("and \(taskCount(n,"more job"))").foregroundStyle(Ink.muted) }
                    }
                    let shown = jobs.first { $0.live > 0 } ?? jobs[0]
                    Divider()
                    Text("Job #" + String(shown.progress?.job_id ?? 0)).fontWeight(.semibold)
                    JobDetails(m:m,group:shown,label:group,nested:true)
                }
            }.font(.system(size:12)).monospacedDigit().frame(maxWidth:.infinity,alignment:.leading)
        } else {
            let running = label.map { l in (l.members.isEmpty ? (m.session.detail?.members(of:l) ?? []) : l.members)
                .filter { $0.live > 0 }.compactMap { $0.progress?.job_id } } ?? (group.live > 0 ? [group.progress?.job_id].compactMap { $0 } : [])
            Single(m:m,group:group,holds:nested ? [] : holdWords(group,label,running:running))
        }
    }

    // "#12 · 3 finished · 2 failed · 5 waiting · label limit 1 (1 running)"
    private func jobLine(_ job: Group,label: Group) -> String {
        var parts = ["#" + String(job.progress?.job_id ?? 0)]
        if let p = job.progress {
            parts.append("\(p.done.formatted()) finished")
            if p.failed > 0 { parts.append("\(p.failed.formatted()) failed") }
        }
        if job.live > 0 { parts.append("\(job.live.formatted()) running") }
        if job.queued > 0 { parts.append("\(job.queued.formatted()) waiting") }
        if let hold = job.holdLine(labelLive:label.live) { parts.append(hold) }
        return parts.joined(separator:" · ")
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
    @State private var confirming = false

    var body: some View {
        let job = m.session.detail?.job(for:group)
        let id = job?.id ?? group.progress?.job_id
        let d = JobDetail(group:group,job:job,tasks:job.flatMap { m.session.detail?.byJob[$0.id] } ?? [],
                          sent:id.flatMap { m.session.commands[$0] })
        VStack(alignment:.leading,spacing:10) {
            HoldLines(words:holds)
            if let command = d.command {
                Text(command).font(.system(size:12,design:.monospaced)).lineLimit(1).truncationMode(.middle)
                    .textSelection(.enabled).help(command)
            } else if d.id != nil {
                Text("Command shown after the pool updates").foregroundStyle(Ink.muted)
            }
            Text(d.limits ?? "Time limit shown after the pool updates").foregroundStyle(Ink.muted)
            if !d.running.isEmpty {
                Grid(alignment:.trailing,horizontalSpacing:22,verticalSpacing:4) {
                    GridRow {
                        Text("Running task").gridColumnAlignment(.leading)
                        Text("Try"); Text("Running for"); Text("CPUs")
                    }.font(.system(size:11,weight:.semibold)).foregroundStyle(Ink.muted)
                    ForEach(d.running) { r in
                        GridRow {
                            Text("#" + r.task.formatted())
                            Text(String(r.attempt))
                            Text(duration(Int(r.seconds)))
                            Text(decimal(r.cpus))
                        }
                    }
                }
                if d.moreRunning > 0 { Text("+\(d.moreRunning.formatted()) more running").foregroundStyle(Ink.muted) }
            }
            if !d.failures.isEmpty {
                VStack(alignment:.leading,spacing:3) {
                    Text("Failed").fontWeight(.semibold).foregroundStyle(Ink.bad)
                    ForEach(d.failures,id:\.self) { Text($0) }
                    if d.moreFailures > 0 { Text("+\(d.moreFailures.formatted()) more").foregroundStyle(Ink.muted) }
                }
            } else if let failed = group.progress?.failed, failed > 0 {
                Text("\(failed.formatted()) failed · exit codes shown after the pool updates").foregroundStyle(Ink.bad)
            }
            if let id = d.id, !m.endpoint.remote {
                Button("Cancel job…") { confirming = true }.buttonStyle(Pill()).disabled(m.busy || !m.session.connected)
                    .confirmationDialog("Cancel job #\(String(id)), \(group.label)?",isPresented:$confirming) {
                        Button("Cancel job",role:.destructive) { m.cancel(job:id,label:group.label) }
                        Button("Keep running",role:.cancel) {}
                    } message: { Text("Running tasks stop now. Waiting tasks never start.") }
            }
        }.font(.system(size:12)).monospacedDigit().frame(maxWidth:.infinity,alignment:.leading)
    }
}
