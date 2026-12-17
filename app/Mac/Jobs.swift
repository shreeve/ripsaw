import SwiftUI

/// An open job row: what runs, its limits, its slowest running tasks and
/// latest failures, and a way to cancel it. Live from the feed and, on this
/// Mac's host, from local status refreshed every second.
struct JobDetails: View {
    @Bindable var m: Monitor
    let group: Group
    @State private var confirming = false

    var body: some View {
        let job = m.session.detail?.job(for:group)
        let id = job?.id ?? group.progress?.job_id
        let d = JobDetail(group:group,job:job,tasks:job.flatMap { m.session.detail?.byJob[$0.id] } ?? [],
                          sent:id.flatMap { m.session.commands[$0] })
        VStack(alignment:.leading,spacing:10) {
            if group.other == true {
                Text("Labels past the busiest 16 share this row as one sum, so it has no per-job detail.").foregroundStyle(Ink.muted)
            }
            if let command = d.command {
                Text(command).font(.system(size:12,design:.monospaced)).lineLimit(1).truncationMode(.middle)
                    .textSelection(.enabled).help(command)
            } else if d.id != nil && !m.session.supportsDetail {
                Text("Command shown after the pool updates").foregroundStyle(Ink.muted)
            }
            if let hold = group.holdLine { Text(hold).foregroundStyle(Ink.warn) }
            if let limits = d.limits { Text(limits).foregroundStyle(Ink.muted) }
            if let why = m.session.history.blocker(for:group,host:m.endpoint.name) {
                Label(why,systemImage:"clock").foregroundStyle(Ink.warn)
                    .fixedSize(horizontal:false,vertical:true)
                    .padding(10).frame(maxWidth:.infinity,alignment:.leading)
                    .background(Color("RSWarnbg"),in:RoundedRectangle(cornerRadius:8))
            }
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
