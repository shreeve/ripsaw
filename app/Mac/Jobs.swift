import SwiftUI

struct JobsPanel: View {
    @Bindable var m: Monitor
    let r: Reading
    let narrow: Bool
    private var recent: Bool { m.showRecent }
    @FocusState private var search: Bool

    var body: some View {
        VStack(spacing:0) {
            HStack(spacing:12) {
                Text(m.label ?? "Jobs").font(.system(size:18,weight:.bold)).lineLimit(1)
                if m.label == nil { Text(r.pool.jobs.formatted()).foregroundStyle(Ink.muted) }
                if m.label != nil { Button("Clear") { m.label = nil }.foregroundStyle(Ink.link) }
                Spacer()
                Button(recent ? "Running jobs" : "Ended") { m.showRecent.toggle() }.foregroundStyle(Ink.link)
                if !m.endpoint.remote && !recent {
                    Button { m.refreshDetails() } label: { Image(systemName:"arrow.clockwise") }
                        .disabled(m.busyDetail || !m.session.connected).help("Refresh job snapshot")
                }
                TextField("Filter jobs  ⌘F",text:$m.query).textFieldStyle(.roundedBorder).frame(width:180).focused($search)
            }.padding(.horizontal,26).frame(height:58)
            if recent {
                ScrollView {
                    LazyVStack {
                        if m.session.outcomes.isEmpty { Text("No jobs have ended since the app connected.").foregroundStyle(Ink.muted).padding() }
                        ForEach(m.session.outcomes.filter { fits($0.label,$0.id,"") }) { job in
                            HStack {
                                Mark(label:job.label)
                                Text("#\(String(job.id))  \(job.label)").bold()
                                Spacer()
                                Text("\(job.done.formatted()) of \(job.total.formatted()) finished")
                                if job.failed > 0 { Text("· \(job.failed.formatted()) failed").foregroundStyle(Ink.bad) }
                                if let start = job.first_start_ms, let end = m.session.current?.stamp, end > start {
                                    Text("· took about " + duration((end-start)/1000)).foregroundStyle(Ink.muted)
                                        .help("Measured to the latest reading, which can trail the job's end by a moment")
                                }
                                Text(job.result == "success" ? "Finished" : job.result.capitalized).foregroundStyle(job.result == "success" ? Ink.good : Ink.bad)
                                Text("exit \(job.code)").foregroundStyle(Ink.muted)
                            }.padding(.horizontal,22).frame(height:m.jobRow)
                        }
                    }
                }
            } else if let s = m.session.detail, let d = s.detail {
                JobTable(m:m,snapshot:s,rows:d.jobs.filter { fits($0.label,$0.id,$0.held ?? "") },narrow:narrow)
                HStack {
                    Text("Snapshot").bold()
                    Text(s.reading.date,style:.time)
                    Spacer()
                    Text("Refresh for current tasks")
                }.font(.caption).foregroundStyle(Ink.muted).padding(.horizontal,24).frame(height:18)
            } else if m.endpoint.remote {
                ScrollView {
                    VStack(alignment:.leading,spacing:0) {
                        ForEach(r.groups.filter { (m.label == nil || m.label == $0.label) && (m.query.isEmpty || $0.label.localizedCaseInsensitiveContains(m.query)) }) { g in
                            LabelStory(group:g,history:m.session.history,host:m.endpoint.name)
                            Divider()
                        }
                    }.padding(.horizontal,24)
                }
            } else {
                Spacer()
                if m.busyDetail { ProgressView() }
                else { Button("Load job snapshot") { m.refreshDetails() }.buttonStyle(Pill()).disabled(!m.session.connected) }
                Spacer()
            }
        }.frame(maxWidth:.infinity,maxHeight:.infinity)
        .onChange(of:m.session.generation) { m.selected = nil; m.label = nil; m.refreshDetails() }
        .onReceive(NotificationCenter.default.publisher(for:.findJob)) { _ in search = true }
        if !narrow {
            Ink.line.frame(width:1)
            if !recent && !m.endpoint.remote { Inspector(m:m).frame(width:341) }
            else { Machine(m:m,r:r).frame(width:341) }
        }
    }

    func fits(_ name: String,_ id: Int,_ wait: String) -> Bool {
        (m.label == nil || name == m.label) &&
        (m.query.isEmpty || "\(name) #\(id) \(wait)".localizedCaseInsensitiveContains(m.query))
    }
}

struct JobTable: View {
    @Bindable var m: Monitor
    let snapshot: Snapshot
    let rows: [Job]
    let narrow: Bool
    @State private var inspecting = false

    var body: some View {
        VStack(spacing:0) {
            HStack(spacing:15) {
                Text("Job").frame(maxWidth:.infinity,alignment:.leading)
                Text("Finished").frame(width:190,alignment:.leading)
                column("Running",61); column("Waiting",70); column("CPUs",54)
                Text("Waiting for").frame(width:150,alignment:.leading)
            }.font(.system(size:12,weight:.semibold)).foregroundStyle(Ink.muted).padding(.horizontal,13).frame(height:27)
            Divider()
            if rows.isEmpty {
                Text(rows.isEmpty && m.query.isEmpty && m.label == nil ? "No active jobs" : "No matching jobs").foregroundStyle(Ink.muted).padding()
                Spacer()
            }
            ScrollViewReader { reader in
                ScrollView {
                LazyVStack(spacing:0) {
                    ForEach(Array(rows.enumerated()),id:\.element.id) { i,job in
                        Button {
                            m.selected = job.id
                            if narrow { inspecting = true }
                        } label: {
                            HStack(spacing:15) {
                                HStack(spacing:8) {
                                    Mark(label:job.label,side:min(m.jobRow-3,28))
                                    Text(job.label).bold()
                                    Text("#\(String(job.id))").foregroundStyle(Ink.muted)
                                }.frame(maxWidth:.infinity,alignment:.leading)
                                HStack {
                                    meter(Double(job.done)/Double(job.total),Ink.link).frame(width:62)
                                    Text("\(job.done.formatted()) of \(job.total.formatted())").fixedSize()
                                    if job.failed > 0 { Text("\(job.failed.formatted()) failed").foregroundStyle(Ink.bad).fixedSize() }
                                }.frame(width:190,alignment:.leading)
                                column(job.running.formatted(),61)
                                column(job.waiting == 0 ? "–" : job.waiting.formatted(),70)
                                column(decimal(snapshot.cpu(job)),54)
                                Text(job.held.map { waitWords($0).replacingOccurrences(of:"waiting for ",with:"").replacingOccurrences(of:"waiting: ",with:"") } ?? "—")
                                    .frame(width:150,alignment:.leading).foregroundStyle(job.held == nil ? Ink.muted : Ink.warn)
                            }.font(.system(size:m.font)).lineLimit(1).padding(.horizontal,13).frame(height:m.jobRow)
                                .background(job.id == m.selected ? Ink.selected : (i % 2 == 1 ? Ink.panel : Ink.paper),in:RoundedRectangle(cornerRadius:8))
                                .contentShape(Rectangle())
                        }.help(job.label + "  #" + String(job.id)).id(job.id).focusable(false)
                        .accessibilityLabel("\(job.label), job \(job.id), \(job.done) of \(job.total) finished, \(job.failed) failed, \(job.running) running, \(job.waiting) waiting, \(job.held.map(waitWords) ?? "not waiting")")
                    }
                }
            }
            .focusable()
            .onMoveCommand { direction in
                guard !rows.isEmpty, direction == .up || direction == .down else { return }
                let index = rows.firstIndex(where:{ $0.id == m.selected }) ?? -1
                let next = rows[max(0,min(rows.count-1,index+(direction == .up ? -1 : 1)))].id
                m.selected = next
                reader.scrollTo(next)
            }
            .onKeyPress(.return) {
                guard m.job != nil else { return .ignored }
                if narrow { inspecting = true }
                return .handled
            }
            }
        }.padding(.horizontal,12).frame(maxHeight:.infinity)
        .sheet(isPresented:$inspecting) {
            VStack(spacing:0) {
                Inspector(m:m).buttonStyle(.plain)
                Button("Done") { inspecting = false }.keyboardShortcut(.cancelAction).padding()
            }.frame(width:365,height:460).modifier(KeyboardFocusRings())
        }
    }
}

struct Inspector: View {
    @Bindable var m: Monitor
    @State private var expanded: String?
    var body: some View {
        ScrollView {
            LazyVStack(alignment:.leading,spacing:16) {
                if let j = m.job, let s = m.session.detail {
                    HStack(spacing:12) {
                        Mark(label:j.label,side:44)
                        VStack(alignment:.leading,spacing:4) {
                            Text(j.label).font(.system(size:19,weight:.bold)).textSelection(.enabled)
                            Text("#\(String(j.id))  ·  " + state(j)).foregroundStyle(Ink.muted)
                        }
                    }
                    Divider()
                    JobStory(job:j,snapshot:s,history:m.session.history)
                    if let reason = j.held {
                        VStack(alignment:.leading,spacing:6) {
                            Label(waitWords(reason).prefix(1).uppercased() + waitWords(reason).dropFirst(),systemImage:"clock").foregroundStyle(Ink.warn).bold()
                            Text(explanation(reason,j,s)).fixedSize(horizontal:false,vertical:true)
                        }.padding(14).frame(maxWidth:.infinity,alignment:.leading).background(Color("RSWarnbg"),in:RoundedRectangle(cornerRadius:10))
                    }
                    Divider()
                    Text("Running tasks").font(.headline)
                    HStack {
                        Text("Task"); Spacer(); Text("Try").frame(width:30,alignment:.trailing)
                        Text("Running for").frame(width:80,alignment:.trailing); Text("CPUs").frame(width:72)
                    }.font(.caption.bold()).foregroundStyle(Ink.muted)
                    ForEach(s.byJob[j.id] ?? []) { a in
                        Button {
                            expanded = expanded == a.id ? nil : a.id
                        } label: {
                            HStack {
                                Text("#\(a.index.formatted())")
                                Spacer()
                                Text(String(a.try)).frame(width:30,alignment:.trailing)
                                Text(duration(Int(a.seconds))).frame(width:80,alignment:.trailing)
                                Text(decimal(a.measured,places:2)).bold().frame(width:54,alignment:.trailing)
                                Image(systemName: expanded == a.id ? "chevron.up" : "chevron.down")
                            }.contentShape(Rectangle())
                        }
                        if expanded == a.id {
                            VStack(alignment:.leading,spacing:7) {
                                Pair("PID",String(a.pid))
                                if (a.missed_samples ?? 0) > 0 { Pair("Missed samples",String(a.missed_samples ?? 0)) }
                                if a.pending { Text("First measurement pending") }
                                if (a.missed_samples ?? 0) >= 3 { Text("One-CPU fallback estimate") }
                                if let d = a.demand {
                                    Pair("Runnable threads",decimal(d.runnable_threads,places:2))
                                    Pair("Waiting threads",decimal(d.waiting_threads,places:2))
                                    Text("Estimate over \(d.interval_ms) ms" + (d.partial == true ? " · partial" : ""))
                                }
                            }.padding(10).background(Ink.shade,in:RoundedRectangle(cornerRadius:8))
                        }
                    }
                    Divider()
                    Pair("Project weight",String(j.weight ?? 1))
                    if let dir = j.output_dir {
                        Button("Open output folder…") { m.output = dir; m.sheet = .output }.foregroundStyle(Ink.link)
                    }
                } else { Text("Select a job to see its story.").foregroundStyle(Ink.muted) }
            }.padding(23).frame(maxWidth:.infinity,alignment:.leading)
        }.background(Ink.panel)
    }

    func state(_ j: Job) -> String {
        if let outcome = m.session.outcomes.first(where:{ $0.id == j.id }) {
            return "Ended · exit \(outcome.code)"
        }
        return j.running > 0 ? "Running" : j.waiting > 0 ? "Waiting" : "Ending"
    }

    func explanation(_ hold: String,_ j: Job,_ s: Snapshot) -> String {
        let p = s.reading.pool
        switch hold.lowercased() {
        case "cpu": return "\(decimal(p.spare)) of \(p.budget) available; a task starts at 1.0. Running tasks continue."
        case "job limit": return "A running task must end first: this job runs at most \(j.max.map { $0.formatted() } ?? "its limit") at a time."
        case "live limit","label limit": return "A running task must end before another can start under this limit."
        case "draining other tasks": return "Every other job's running tasks must end, including any that use no CPU."
        case "memory pressure", "memory warning": return "New tasks wait until memory pressure eases or running tasks end."
        case "disk i/o":
            let disk = s.detail?.disk
            let evidence = disk?.contributors?.first(where: { $0.label == j.label })
            let info = evidence.map { "\($0.direction) · \($0.matched_bytes.formatted()) bytes in \(duration($0.span_ms/1000)). " } ?? ""
            return info + (disk?.release ?? "Pacing ends when matching pressure clears or the hold expires.")
        default: return p.solo?.why ?? "Ripsaw rechecks this as work changes."
        }
    }
}

/// The owner's story for one job, top to bottom. Each line appears only
/// when its data exists; derived values say how they were derived.
struct JobStory: View {
    let job: Job
    let snapshot: Snapshot
    let history: History

    private struct Line: Identifiable {
        let value: String
        let note: String
        var id: String { value }
    }

    // The watch row for this job carries its pace and first start.
    private var group: Group? { history.values.last?.groups.first { $0.progress?.job_id == job.id } }

    private var lines: [Line] {
        let j = job
        var out = [Line(value:"\(j.total.formatted()) tasks",note:"")]
        let now = snapshot.cpu(j)
        // CPU each: finished tasks first; otherwise the running ones right now.
        var each: Double?
        if let c = j.cpuEach ?? group?.progress?.cpuEach {
            each = c
            out.append(Line(value:"\(cpuEach(c)) CPU each",note:"average over finished tasks"))
        } else if let now, j.running > 0 {
            each = now / Double(j.running)
            out.append(Line(value:"\(cpuEach(now/Double(j.running))) CPU each",note:"average of the \(j.running.formatted()) running now"))
        }
        let limit = j.max ?? group?.progress?.max
        let width = limit.flatMap { $0 > 0 ? $0 : nil } ?? j.running
        if let limit, limit > 0 {
            out.append(Line(value:"× \(limit.formatted()) at a time",note:"limit set at submit (--max \(limit))"))
        } else if j.running > 0 {
            out.append(Line(value:"× \(j.running.formatted()) at a time",note:limit == 0 ? "running now; no limit" : "running now"))
        }
        if let each, width > 0 {
            let total = each * Double(width)
            let budget = snapshot.reading.pool.budget
            out.append(Line(value:"= \(decimal(total)) CPUs",note:"of the \(budget.formatted()) budget" + (now.map { abs($0 - total) >= 0.05 ? " · \(decimal($0)) now" : "" } ?? "")))
        }
        return out
    }

    var body: some View {
        let j = job
        VStack(alignment:.leading,spacing:9) {
            ForEach(lines) { line in
                HStack(alignment:.firstTextBaseline) {
                    Text(line.value).fontWeight(.semibold)
                    Spacer()
                    Text(line.note).foregroundStyle(Ink.muted).multilineTextAlignment(.trailing)
                }.font(.system(size:13))
            }
            Divider().padding(.vertical,3)
            meter(Double(j.done)/Double(j.total),Color("RSP0"))
            HStack(spacing:4) {
                Text("\(j.done.formatted()) finished · \(j.running.formatted()) running · \(j.waiting.formatted()) waiting")
                Text("· \(j.failed.formatted()) failed").foregroundStyle(j.failed > 0 ? Ink.bad : Ink.muted)
            }.font(.system(size:13,weight:.semibold)).lineLimit(1).minimumScaleFactor(0.8)
            let extras = [j.asleep.flatMap { $0 > 0 ? "\($0.formatted()) of the running use no CPU" : nil },
                          j.fast_exits.flatMap { $0 > 0 ? "\($0.formatted()) finished in under 1s (no-ops)" : nil },
                          j.retried.flatMap { $0 > 0 ? "\($0.formatted()) retried" : nil },
                          j.timeout_ms.map { "time limit " + duration($0/1000) + " per task" }].compactMap { $0 }
            if !extras.isEmpty { Text(extras.joined(separator:" · ")).foregroundStyle(Ink.muted).font(.system(size:12)) }
            Divider().padding(.vertical,3)
            if let pace = timeLine { Text(pace).font(.system(size:13)) }
            Text(etaLine).font(.system(size:15,weight:.semibold))
        }
    }

    // "4m 23s elapsed · 12.7s average · finishing 2.4 tasks/s"
    private var timeLine: String? {
        let stamp = snapshot.reading.stamp
        var parts = [String]()
        if let start = job.first_start_ms ?? group?.progress?.first_start_ms, start > 0 {
            parts.append(duration((stamp-start)/1000) + " elapsed")
        } else if let submitted = job.submitted_ms, job.running == 0, job.done + job.failed == 0 {
            parts.append("waiting " + duration((stamp-submitted)/1000) + " to start")
        }
        if let avg = job.averageTask {
            parts.append(taskTime(avg) + " average task")
        } else if let g = group, let avg = history.averageTask(for:g) {
            parts.append("~" + taskTime(avg.seconds) + " average task")
        }
        if let g = group, let pace = history.pace(for:g) { parts.append("finishing " + rateText(pace.rate)) }
        return parts.isEmpty ? nil : parts.joined(separator:" · ")
    }

    // "~5m 00s ETA (about 10:21 PM)", or why there is none.
    private var etaLine: String {
        func clock(_ seconds:Int) -> String {
            let at = snapshot.reading.date.addingTimeInterval(Double(seconds))
            return " (about " + at.formatted(date:.omitted,time:.shortened) + ")"
        }
        if let text = job.serverETA {
            let mid = job.eta_reason == "ok" ? job.eta_lo_ms.flatMap { lo in job.eta_hi_ms.map { (lo+$0)/2000 } } : nil
            return text + (mid.map(clock) ?? "")
        }
        if let g = group, let eta = history.pace(for:g)?.eta { return etaText(eta) + clock(eta) }
        if job.running == 0 && job.waiting > 0 { let w = waitWords(job.held ?? ""); return w.prefix(1).uppercased() + w.dropFirst() }
        if job.waiting == 0 && job.running > 0 { return "Last tasks running" }
        if job.done + job.failed < 5 { return "ETA after 5 finish" }
        return "No ETA: fewer than 3 tasks finished in the last minute"
    }
}

/// A label on a host whose feed sums jobs by label (remote hosts). Answers
/// what the work is, why it isn't moving, and when it will.
struct LabelStory: View {
    let group: Group
    let history: History
    let host: String

    var body: some View {
        let g = group
        VStack(alignment:.leading,spacing:9) {
            HStack(spacing:10) {
                Mark(label:g.label,side:28)
                Text(g.label).font(.system(size:15,weight:.bold))
                if let id = g.progress?.job_id { Text("#" + String(id)).foregroundStyle(Ink.muted) }
                else if g.jobs > 1 { Text(taskCount(g.jobs,"job")).foregroundStyle(Ink.muted) }
                Spacer()
                Text(decimal(g.cpus) + " CPUs").fontWeight(.semibold)
            }
            HStack(spacing:4) {
                if let c = g.counts, !c.rest.isEmpty {
                    Text(c.finished)
                    if let p = g.progress, p.failed > 0 { Text("· \(p.failed.formatted()) failed").foregroundStyle(Ink.bad) }
                    Text("· \(g.live.formatted()) running · " + c.rest)
                } else {
                    Text(g.counts?.finished ?? g.taskSummary)
                }
                if let p = g.progress, p.withdrawn > 0 { Text("· \(p.withdrawn.formatted()) cancelled").foregroundStyle(Ink.warn) }
            }.fontWeight(.semibold)
            if let t = history.timing(for:g) { Text(t).foregroundStyle(Ink.muted) }
            if g.jobs > 1 && g.members.isEmpty {
                Text("This host's Ripsaw sums these \(g.jobs.formatted()) jobs; update it for per-job counts and ETAs.")
                    .font(.caption).foregroundStyle(Ink.muted)
            }
            ForEach(g.members) { job in
                VStack(alignment:.leading,spacing:3) {
                    HStack(spacing:4) {
                        Text("Job #" + String(job.progress?.job_id ?? 0)).fontWeight(.semibold)
                        Text("· " + (job.live > 0 ? "\(job.live.formatted()) running · " : "") + job.taskSummary)
                    }
                    if let t = history.timing(for:job) { Text(t).foregroundStyle(job.live == 0 && job.queued > 0 ? Ink.warn : Ink.muted) }
                }.font(.system(size:12)).padding(.leading,38)
            }
            if let n = g.progress?.omitted_jobs, n > 0, !g.members.isEmpty {
                Text("and \(taskCount(n,"more job"))").font(.system(size:12)).foregroundStyle(Ink.muted).padding(.leading,38)
            }
            if let why = history.blocker(for:g,host:host) {
                Label(why,systemImage:"clock").foregroundStyle(Ink.warn)
                    .fixedSize(horizontal:false,vertical:true)
                    .padding(10).frame(maxWidth:.infinity,alignment:.leading)
                    .background(Color("RSWarnbg"),in:RoundedRectangle(cornerRadius:8))
            }
            Pair("Will move",history.nextMove(for:g))
        }.padding(.vertical,14)
    }
}
