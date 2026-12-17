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
                Button(recent ? "Live jobs" : "Recent") { m.showRecent.toggle() }.foregroundStyle(Ink.link)
                if !m.endpoint.remote && !recent {
                    Button { m.refreshDetails() } label: { Image(systemName:"arrow.clockwise") }
                        .disabled(m.busyDetail || !m.session.connected).help("Refresh job snapshot")
                }
                TextField("Filter jobs  ⌘F",text:$m.query).textFieldStyle(.roundedBorder).frame(width:180).focused($search)
            }.padding(.horizontal,26).frame(height:58)
            if recent {
                ScrollView {
                    LazyVStack {
                        if m.session.outcomes.isEmpty { Text("No completions observed yet.").foregroundStyle(Ink.muted).padding() }
                        ForEach(m.session.outcomes.filter { fits($0.label,$0.id,"") }) { job in
                            HStack {
                                Mark(label:job.label)
                                Text("#\(String(job.id))  \(job.label)").bold()
                                Spacer()
                                Text("\(job.done.formatted()) done  ·  \(job.failed.formatted()) failed")
                                Text(job.result.capitalized).foregroundStyle(job.result == "success" ? Ink.good : Ink.bad)
                                Text("Exit \(job.code)")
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
                    Text("Refresh for current attempts")
                }.font(.caption).foregroundStyle(Ink.muted).padding(.horizontal,24).frame(height:18)
            } else if m.endpoint.remote {
                ScrollView {
                    VStack(alignment:.leading,spacing:14) {
                        Text("Read-only remote overview · individual jobs are private to the host.").foregroundStyle(Ink.muted)
                        ForEach(r.groups.filter { (m.label == nil || m.label == $0.label) && (m.query.isEmpty || $0.label.localizedCaseInsensitiveContains(m.query)) }) { g in
                            Pair(g.label,"\(g.jobs) " + (g.jobs == 1 ? "job" : "jobs") + " · \(g.live) live · \(g.queued) queued")
                            ForEach(g.holds.keys.sorted(),id:\.self) { reason in
                                Pair(reason,String(g.holds[reason] ?? 0)).padding(.leading,20)
                            }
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
                column("CPUs",54); column("Live",61); column("Queued",87)
                Text("Resolved").frame(width:190,alignment:.leading)
                Text("Held by").frame(width:124,alignment:.leading)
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
                                column(decimal(snapshot.cpu(job)),54)
                                column(job.running.formatted(),61)
                                column(job.waiting == 0 ? "–" : job.waiting.formatted(),87)
                                HStack {
                                    meter(Double(job.resolved)/Double(job.total),job.failed > 0 ? Ink.bad : Ink.link).frame(width:76)
                                    Text("\(job.resolved) / \(job.total)").fixedSize()
                                }.frame(width:190,alignment:.leading)
                                Text(job.held ?? "—").frame(width:124,alignment:.leading).foregroundStyle(job.held == nil ? Ink.muted : Ink.warn)
                            }.font(.system(size:m.font)).lineLimit(1).padding(.horizontal,13).frame(height:m.jobRow)
                                .background(job.id == m.selected ? Ink.selected : (i % 2 == 1 ? Ink.panel : Ink.paper),in:RoundedRectangle(cornerRadius:8))
                                .contentShape(Rectangle())
                        }.help(job.label + "  #" + String(job.id)).id(job.id).focusable(false)
                        .accessibilityLabel("\(job.label), job \(job.id), \(job.done) completed, \(job.failed) failed, \(job.running) live, \(job.waiting) queued, \(job.held ?? "no hold")")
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
            LazyVStack(alignment:.leading,spacing:18) {
                Text("Job inspector").font(.headline)
                if let j = m.job, let s = m.session.detail {
                    if let outcome = m.session.outcomes.first(where:{ $0.id == j.id }) {
                        Text("Left the pool · " + outcome.result.capitalized + " · Exit " + String(outcome.code)).foregroundStyle(Ink.muted)
                    }
                    HStack(spacing:12) {
                        Mark(label:j.label,side:44)
                        VStack(alignment:.leading,spacing:4) {
                            Text(j.label).font(.system(size:19,weight:.bold)).textSelection(.enabled)
                            Text("#\(String(j.id))  ·  \(decimal(s.cpu(j))) CPUs").foregroundStyle(Ink.muted)
                        }
                    }
                    Divider()
                    HStack(spacing:22) {
                        let fraction = Double(j.resolved)/Double(j.total)
                        ZStack {
                            Circle().stroke(Ink.line,lineWidth:8)
                            Circle().trim(from:0,to:fraction).stroke(j.failed > 0 ? Ink.warn : Color("RSP0"),lineWidth:8).rotationEffect(.degrees(-90))
                            Text(fraction,format:.percent.precision(.fractionLength(0))).font(.title2.bold())
                        }.frame(width:82,height:82)
                        VStack(spacing:9) {
                            Pair("Done",j.done.formatted()); Pair("Live",j.running.formatted())
                            Pair("Queued",j.waiting.formatted()); Pair("Failed",j.failed.formatted())
                        }
                    }
                    if let reason = j.held {
                        VStack(alignment:.leading,spacing:6) {
                            Label(reason,systemImage:"clock").foregroundStyle(Ink.warn).bold()
                            Text(explanation(reason,j,s)).fixedSize(horizontal:false,vertical:true)
                        }.padding(14).frame(maxWidth:.infinity,alignment:.leading).background(Color("RSWarnbg"),in:RoundedRectangle(cornerRadius:10))
                    }
                    Text("Live attempts").font(.headline)
                    HStack {
                        Text("Task / PID"); Spacer(); Text("Age"); Text("CPUs").frame(width:72)
                    }.font(.caption.bold()).foregroundStyle(Ink.muted)
                    ForEach(s.byJob[j.id] ?? []) { a in
                        Button {
                            expanded = expanded == a.id ? nil : a.id
                        } label: {
                            HStack {
                                Text("#\(a.index) · \(String(a.pid))")
                                Spacer()
                                Text(elapsed(Int(a.seconds)))
                                Text(decimal(a.measured)).bold().frame(width:54,alignment:.trailing)
                                Image(systemName: expanded == a.id ? "chevron.up" : "chevron.down")
                            }.contentShape(Rectangle())
                        }
                        if expanded == a.id {
                            VStack(alignment:.leading,spacing:7) {
                                Pair("Try",String(a.try))
                                Pair("Missed samples",String(a.missed_samples ?? 0))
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
                        Button("Inspect detached output…") { m.output = dir; m.sheet = .output }.foregroundStyle(Ink.link)
                    }
                } else { Text("Select a current job to inspect it.").foregroundStyle(Ink.muted) }
            }.padding(23).frame(maxWidth:.infinity,alignment:.leading)
        }.background(Ink.panel)
    }

    func explanation(_ hold: String,_ j: Job,_ s: Snapshot) -> String {
        switch hold.lowercased() {
        case "cpu": return "A start needs at least 1 CPU available. This snapshot has \(available(s.reading.pool.balance)). Running attempts continue."
        case "live limit","job limit","label limit": return "A running attempt must free a slot under this limit."
        case "draining other tasks": return "All other attempts must exit, including any measured at zero CPU."
        case "memory pressure": return "The guard blocks starts until pressure eases or running work finishes."
        case "disk i/o":
            let disk = s.detail?.disk
            let evidence = disk?.contributors?.first(where: { $0.label == j.label })
            let info = evidence.map { "\($0.direction) · \($0.matched_bytes) bytes in \($0.span_ms) ms. " } ?? ""
            return info + (disk?.release ?? "Pacing ends when matching pressure clears or the hold expires.")
        default: return s.reading.pool.solo?.why ?? "The pool rechecks this hold as work changes."
        }
    }
}
