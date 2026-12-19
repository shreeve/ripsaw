import SwiftUI
import AppKit

struct Overview: View {
    @Bindable var m: Monitor
    let r: Reading
    @FocusState private var searching: Bool
    @State private var showSearch = false
    @AppStorage("cpuChartStyle") private var cpuStyle = CPUStyle.stacked
    private var locked: Bool { r.pool.solo?.exclusive == true }
    var body: some View {
        VStack(spacing:ui(0)) {
            chart
            Ink.line.frame(height:ui(1))
            table
        }.frame(maxWidth:.infinity,maxHeight:.infinity)
    }

    private func closeSearch() {
        m.filter = ""
        searching = false
        showSearch = false
    }

    // The server's totals count tasks since Ripsaw started. Without them the
    // app counts the tasks of jobs it saw end since it connected. Either way
    // the unit is tasks: a host can end thousands of one-task jobs a minute.
    private var tally: (text: String, failed: Int, help: String) {
        if let done = r.pool.done_total {
            let failed = r.pool.failed_total ?? 0
            return ("Since Ripsaw started: " + taskCount(done,"task") + " finished", failed,
                    "Tasks on this host since its Ripsaw started: \(done.formatted()) finished, \(failed.formatted()) failed for good. Counted by Ripsaw, not by this app.")
        }
        // An older pool keeps no totals: say whose count this is and from when.
        let s = m.session
        let since = s.since.map { "Since this app connected (" + $0.formatted(date:.omitted,time:.shortened) + ")" } ?? "Since this app connected"
        return (since + ": " + taskCount(s.tasksFinished,"task") + " finished", s.tasksFailed,
                "Tasks in jobs this app saw end since it connected: \(s.tasksFinished.formatted()) finished, \(s.tasksFailed.formatted()) failed, in \(taskCount(s.finished,"job"))")
    }

    // Name the gray band: overflow labels share one neutral color.
    private var grayLabels: [Group] { r.groups.filter { $0.band == 6 } }

    var chart: some View {
        let heat = cpuStyle == .heatmap
        return VStack(spacing:ui(0)) {
            HStack {
                Text("CPU").font(.system(size:ui(21),weight:.bold))
                    .help("The line shows total host use." + (r.pool.budget < r.system.host?.cpus ?? r.pool.budget ? " The dashed line marks Ripsaw's budget of " + taskCount(r.pool.budget,"CPU") + "." : ""))
                if !heat, !grayLabels.isEmpty {
                    let names = grayLabels.map(\.label)
                    HStack(spacing:ui(5)) {
                        Dot(Ink.muted)
                        Text("Gray: " + (names.count == 1 ? names[0] : "\(names.count) labels"))
                    }.font(.system(size:ui(12))).foregroundStyle(Ink.muted).padding(.leading,ui(10))
                    .help("The gray band sums labels past the first six colors: " + names.joined(separator:", "))
                }
                Spacer()
                TimeScaleControl(setting:m.timeScale)
            }
            .overlay {
                CPUChartSwitch(selection:$cpuStyle)
                    .padding(.leading,Plot.leftAxisWidth+ui(12))
                    .help("Stacked shows workloads. Heatmap shades each logical CPU by activity. The line shows total host usage.")
            }
            .lineLimit(1).frame(height:ui(26)).padding(.bottom,ui(8))
            Plot(history:m.session.history,mode:.cpu,host:m.endpoint.name,timeScale:m.timeScale,style:cpuStyle,
                 processors:heat ? m.processorHistory : [],unavailable:heat && m.processorFailure)
                .frame(minHeight:ui(102),maxHeight:192).layoutPriority(1)
            status
        }.padding(.horizontal,ui(26)).padding(.top,ui(22)).padding(.bottom,ui(14)).frame(height:ui(297))
    }

    var eventTitle: String {
        if let s = r.pool.solo { return s.title + " · " + s.label }
        if let e = m.session.history.released { return e.resumed ? "Other jobs resumed" : "\(e.label) finished its solo run" }
        if r.system.memory_guard == true { return "Holding new tasks: memory pressure" }
        if let n = r.system.disk_waiting, n > 0 { return taskCount(n,"task") + " waiting for disk" }
        return r.pool.jobs == 0 ? "Nothing running" : "Running normally"
    }

    private var status: some View {
        HStack(spacing:ui(9)) {
            if m.session.stale {
                Image(systemName:"wifi.exclamationmark")
                Text("Last known state · " + m.session.message).bold()
                Spacer()
                Button(m.paused ? "Resume telemetry" : "Reconnect") {
                    if m.paused { m.resume() } else { m.start() }
                }.fontWeight(.semibold).buttonStyle(.plain)
            } else if let solo = r.pool.solo {
                Image(systemName:locked ? "lock.fill" : "clock")
                Text(solo.title).bold()
                Text(solo.label + " · Job " + String(solo.id)).bold()
                if let why = solo.why { Text(why).layoutPriority(-1) }
                Spacer()
                if locked, let timer = m.session.history.soloTimer {
                    Text(timer.banner(at:r.stamp)).bold().monospacedDigit().fixedSize()
                } else if let n = solo.draining { Text("waiting for " + taskCount(n,"running task") + " to end") }
                else if let n = solo.ordinary_turns { Text("other jobs take " + taskCount(n,"turn") + " first") }
            } else {
                Image(systemName:m.session.history.released?.resumed == true ? "checkmark" : "waveform.path.ecg")
                Text(eventTitle).bold()
                if let e = m.session.history.released, e.resumed {
                    Text("\(e.label) finished solo \(duration((r.stamp-e.stamp)/1000)) ago")
                        .foregroundStyle(Ink.muted).layoutPriority(-1)
                }
                Spacer()
                let t = tally
                Text(t.text).bold().help(t.help)
                if t.failed > 0 { Text("· \(t.failed.formatted()) failed").foregroundStyle(Ink.bad).bold().help(t.help) }
            }
        }
        .padding(.horizontal,ui(14)).frame(height:ui(34))
        .foregroundStyle(m.session.stale ? Ink.warn : locked ? Color.white : r.pool.solo == nil ? Ink.good : Ink.warn)
        .background {
            if m.session.stale { themed("RSWarnbg") }
            else if locked { Ink.red }
            else { (r.pool.solo == nil ? themed("RSP0") : Ink.warn).opacity(0.11) }
        }.clipShape(RoundedRectangle(cornerRadius:ui(9)))
        .font(.system(size:ui(12))).lineLimit(1)
    }

    // The label column fits the widest label on screen: at least the old
    // fixed width, at most about 24 characters. Longer labels end in "…".
    private func labelColumn(_ rows: [Group], narrow: Bool) -> CGFloat {
        let font = NSFont.systemFont(ofSize:ui(15),weight:.semibold)
        func width(_ s: String) -> CGFloat { ceil((s as NSString).size(withAttributes:[.font:font]).width) }
        let widest = rows.map { width($0.label) }.max() ?? 0
        return max(narrow ? ui(156) : ui(185), min(widest,width(String(repeating:"n",count:24))) + ui(44))
    }

    // Every row opens in place; a label with several jobs also opens per job.
    private func toggle(_ g: Group) { m.expanded = m.isOpen(g.id) ? nil : g.id }

    private var workloadRows: [Group] {
        var groups = r.groups
        for item in m.session.finishing where !groups.contains(where:{ $0.id == item.group.id }) {
            groups.insert(item.group,at:min(item.index,groups.count))
        }
        return groups
    }

    var table: some View {
        let visible = workloadRows
        let rows = visible.filter { m.filter.isEmpty || $0.label.localizedCaseInsensitiveContains(m.filter) }

        return GeometryReader { area in
            let labelWidth = labelColumn(rows,narrow:area.size.width < ui(865))
            VStack(spacing:ui(0)) {
                HStack(spacing:ui(16)) {
                    Text(headerText(r.pool,labels:r.groups.filter { $0.other != true }.count))
                        .font(.system(size:ui(17),weight:.bold))
                    Spacer()
                    if showSearch || !m.filter.isEmpty {
                        HStack(spacing:ui(6)) {
                            Image(systemName:"magnifyingglass").foregroundStyle(Ink.muted)
                            TextField("Filter labels",text:$m.filter).textFieldStyle(.plain).focused($searching)
                                .onAppear { searching = true }
                                .onExitCommand { closeSearch() }
                            Button { closeSearch() } label: { Image(systemName:"xmark.circle.fill") }
                                .foregroundStyle(Ink.muted).accessibilityLabel("Clear filter")
                        }.padding(.horizontal,ui(10)).frame(width:ui(165),height:ui(28))
                            .background(Ink.panel,in:Capsule())
                            .overlay(Capsule().strokeBorder(searching ? Ink.link : Ink.line))
                    } else {
                        Button { showSearch = true } label: {
                            Image(systemName:"magnifyingglass").frame(width:ui(24),height:ui(28)).contentShape(Rectangle())
                        }.foregroundStyle(Ink.muted).help("Filter labels  ⌘F").accessibilityLabel("Filter labels")
                    }
                }.lineLimit(1).padding(.horizontal,ui(13)).frame(height:ui(61))
                .onReceive(NotificationCenter.default.publisher(for:.findJob)) { _ in
                    if m.sheet == nil { showSearch = true; searching = true }
                }
                .onChange(of:m.endpoint.alias) { closeSearch() }
                Ink.line.frame(height:ui(1)).padding(.horizontal,ui(13))
                if rows.isEmpty {
                    Spacer()
                    Text(!m.filter.isEmpty ? "No matching labels" : "Ready for the next job").foregroundStyle(Ink.muted)
                    Spacer()
                } else {
                    ScrollViewReader { list in
                    ScrollView {
                        VStack(spacing:ui(0)) {
                            ForEach(rows) { g in
                                let ended = m.session.finishing.first { $0.group.id == g.id && $0.group.progress?.job_id == g.progress?.job_id }
                                let open = ended == nil
                                Button { if open { toggle(g) } } label: {
                                    WorkloadRow(group:ended?.group ?? g, history:m.session.history,
                                                finished:ended != nil, compact:m.viewSize == 0, narrow:area.size.width < ui(865),
                                                labelWidth:labelWidth, open:open ? m.isOpen(g.id) : nil, solo:r.pool.solo)
                                        .padding(.horizontal,ui(13)).frame(height:m.row+41)
                                        .contentShape(Rectangle())
                                }
                                .accessibilityHint(open ? (m.isOpen(g.id) ? "Hides the job's details" : "Shows the job's details") : "")
                                .modifier(FinishedFade(time:ended?.time))
                                .help(g.holds.keys.sorted().map { "\(waitWords($0)) · \((g.holds[$0] ?? 0).formatted())" }.joined(separator:"\n"))
                                if open && m.isOpen(g.id) {
                                    JobDetails(m:m,group:g).padding(.leading,ui(55)).padding(.trailing,ui(26)).padding(.bottom,ui(14)).id("open:" + g.id)
                                }
                                Ink.line.frame(height:ui(1)).padding(.horizontal,ui(13))
                                // A label with several jobs heads one row per job.
                                ForEach(g.members) { job in
                                    Button { toggle(job) } label: {
                                        WorkloadRow(group:job, history:m.session.history, finished:false,
                                                    compact:m.viewSize == 0, narrow:area.size.width < ui(865),
                                                    labelWidth:labelWidth, open:m.isOpen(job.id), solo:r.pool.solo)
                                            .padding(.leading,ui(55)).padding(.trailing,ui(13)).frame(height:m.row+33)
                                            .contentShape(Rectangle())
                                    }
                                    .accessibilityHint(m.isOpen(job.id) ? "Hides the job's details" : "Shows the job's details")
                                    if m.isOpen(job.id) {
                                        JobDetails(m:m,group:job,label:g).padding(.leading,ui(84)).padding(.trailing,ui(26)).padding(.bottom,ui(12)).id("open:" + job.id)
                                    }
                                    Ink.line.opacity(0.5).frame(height:ui(1)).padding(.leading,ui(55)).padding(.trailing,ui(13))
                                }
                                if let n = g.progress?.omitted_jobs, n > 0, !g.members.isEmpty {
                                    Text("and \(taskCount(n,"more job"))").foregroundStyle(Ink.muted).font(.system(size:ui(12)))
                                        .frame(maxWidth:.infinity,alignment:.leading).padding(.leading,ui(55)).frame(height:ui(26))
                                    Ink.line.frame(height:ui(1)).padding(.horizontal,ui(13))
                                }
                            }
                        }.padding(.top,ui(3))
                    }
                    // An opened row scrolls into view once its detail has laid out.
                    .onChange(of:m.expanded) { _, id in
                        guard let id else { return }
                        DispatchQueue.main.asyncAfter(deadline:.now() + 0.3) {
                            withAnimation(.easeOut(duration:0.2)) { list.scrollTo("open:" + id) }
                        }
                    }
                    }
                }
            }.padding(.horizontal,ui(13)).padding(.bottom,ui(10)).frame(maxHeight:.infinity)
        }
    }

}

private struct FinishedFade: ViewModifier {
    let time: TimeInterval?
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    func body(content: Content) -> some View {
        if let time, !reduceMotion {
            TimelineView(.animation(minimumInterval:1.0/60)) { _ in
                let age = ProcessInfo.processInfo.systemUptime - time
                content.opacity(min(1,max(0,2-age)))
            }
        } else { content }
    }
}

private struct WorkloadRow: View {
    let group: Group
    let history: History
    let finished: Bool
    let compact: Bool
    let narrow: Bool
    /// The label column, icon included. Member rows start under the label name:
    /// 42 points in, past the 32-point icon and its 10-point gap.
    let labelWidth: CGFloat
    /// nil when the row doesn't open; otherwise whether it is open.
    let open: Bool?
    /// The pool's solo run; the row of its job carries a lock.
    let solo: Solo?
    private var color: Color { workloadColor(group.band) }

    private var member: Bool { group.member == true }

    // A label row names its job only when it has one.
    private var soloJob: Solo? {
        guard let s = solo, !finished, s.id == group.progress?.job_id, member || group.jobs == 1 else { return nil }
        return s
    }

    private func soloMark(_ s: Solo) -> some View {
        Image(systemName:s.exclusive ? "lock.fill" : "clock")
            .foregroundStyle(s.exclusive ? Ink.bad : Ink.warn)
            .help(s.exclusive ? "Runs alone: other jobs start again when it ends" : "Runs alone next")
            .accessibilityLabel(s.title)
    }

    // The counts beside it carry running and waiting, so this names the
    // job, or how many jobs share the label.
    private var subtitle: String {
        if finished { return "Finished" }
        if member { return "" }
        if group.jobs != 1 || group.progress?.job_id == nil { return taskCount(group.jobs,"job") }
        return "Job " + String(group.progress?.job_id ?? 0)
    }

    var body: some View {
        HStack(spacing:narrow ? ui(12) : ui(20)) {
            HStack(spacing:ui(10)) {
                if !member {
                    Image(systemName:finished ? "checkmark" : "terminal")
                        .font(.system(size:ui(14),weight:.semibold)).foregroundStyle(workloadInk(group.band))
                        .frame(width:ui(32),height:ui(32)).background(color.opacity(0.12),in:RoundedRectangle(cornerRadius:ui(9)))
                }
                VStack(alignment:.leading,spacing:ui(5)) {
                    HStack(spacing:ui(6)) {
                        if member, let s = soloJob { soloMark(s) }
                        Text(member ? "Job " + String(group.progress?.job_id ?? 0) : group.label)
                            .truncationMode(.tail).help(member ? "" : group.label)
                    }.font(.system(size:compact ? 13 : member ? 14 : 15,weight:.semibold))
                    if !subtitle.isEmpty {
                        HStack(spacing:ui(5)) {
                            if !member, let s = soloJob { soloMark(s) }
                            Text(subtitle).foregroundStyle(finished ? Ink.good : Ink.muted)
                        }
                    }
                }
            }.frame(width:labelWidth - (member ? ui(42) : 0),alignment:.leading).clipped()
            VStack(alignment:.leading,spacing:compact ? ui(4) : ui(6)) {
                HStack(spacing:ui(0)) {
                    if let c = group.counts {
                        Text(c.finished).fontWeight(.semibold).fixedSize().layoutPriority(2)
                        if let p = group.progress, p.failed > 0, p.total > 1 {
                            Text(" · \(p.failed.formatted()) failed").foregroundStyle(Ink.bad).fontWeight(.semibold)
                        }
                        if let p = group.progress, p.withdrawn > 0 {
                            Text(" · \(p.withdrawn.formatted()) cancelled").foregroundStyle(Ink.warn)
                        }
                        if !c.rest.isEmpty { Text(" · " + c.rest).fontWeight(.semibold).layoutPriority(1) }
                    } else {
                        Text(group.taskSummary).fontWeight(.semibold).layoutPriority(1)
                    }
                    Spacer(minLength:0)
                    if let p = group.progress, p.completed > 0 {
                        Text("\(p.percent)%").fontWeight(.semibold).padding(.leading,ui(6))
                    }
                }.font(.system(size:narrow ? ui(12) : ui(13))).minimumScaleFactor(0.8)
                if let p = group.progress { progressBar(p) }
                if !finished, let timing = history.timing(for:group) {
                    Text(timing).foregroundStyle(group.live == 0 && group.queued > 0 ? Ink.warn : Ink.muted)
                        .font(.system(size:narrow ? ui(11) : ui(12))).minimumScaleFactor(0.8)
                }
            }
            if !finished {
                VStack(alignment:.trailing,spacing:ui(5)) {
                    // The feed has no per-job CPU; the label row above carries it.
                    let cpus = history.steadyCPUs(group)
                    if !member {
                        let estimated = history.cpusEstimated(group)
                        Text((estimated ? "~" : "") + decimal(cpus) + " CPUs").fontWeight(.semibold)
                            .help(estimated ? "The last full reading. A task that just started isn't measured yet." : "")
                    }
                    if let each = group.each(cpus) { Text(each).foregroundStyle(Ink.muted) }
                }.frame(width:ui(110),alignment:.trailing)
            } else {
                Label("Finished",systemImage:"checkmark.circle.fill").foregroundStyle(Ink.good).frame(width:ui(110),alignment:.trailing)
            }
            Image(systemName:open == true ? "chevron.up" : "chevron.down").foregroundStyle(Ink.muted).font(.caption)
                .opacity(open == nil ? 0 : 1)
        }.lineLimit(1)
    }

    private func progressBar(_ p:InputProgress) -> some View {
        GeometryReader { geo in
            let width = geo.size.width * p.fraction
            color.frame(width:width)
                .overlay(alignment:.trailing) {
                    if p.failed > 0 {
                        Ink.bad.frame(width:geo.size.width * Double(p.failed) / Double(p.total))
                    }
                }
                .frame(maxWidth:.infinity,alignment:.leading)
                .background(themed("RSEdge").opacity(0.5))
                .clipShape(Capsule())
        }
        .frame(height:compact ? ui(6) : ui(8))
        .help("Finished tasks fill the bar. Failed tasks show in red. Running and waiting tasks leave it empty.")
        .accessibilityElement(children:.ignore)
        .accessibilityLabel("Tasks finished")
        .accessibilityValue("\(p.done) of \(p.total) finished, \(p.failed) failed")
    }
}

func column(_ string: String,_ width: CGFloat) -> some View {
    Text(string).lineLimit(1).frame(width:width,alignment:.trailing)
}
func meter(_ fraction: Double,_ color: Color) -> some View {
    GeometryReader { proxy in
        ZStack(alignment:.leading) {
            Capsule().fill(Ink.muted.opacity(0.2))
            Capsule().fill(color).frame(width:max(0,min(1,fraction))*proxy.size.width)
        }
    }.frame(height:ui(5))
}

struct Machine: View {
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Bindable var m: Monitor
    let r: Reading
    var showOwner = false
    private var rule: some View { Ink.line.frame(height:ui(1)) }
    var body: some View {
        GeometryReader { proxy in
            ScrollView {
                VStack(alignment:.leading,spacing:ui(0)) {
                    if showOwner, let s = r.pool.solo, s.exclusive {
                        exclusive(s)
                    } else {
                        host
                        io(false)
                        io(true)
                        HStack {
                            title("Memory","memorychip")
                            Spacer()
                            let memory = memoryState
                            Dot(memory.color)
                            Text(memory.text).fontWeight(.semibold).foregroundStyle(memory.color)
                        }.frame(height:ui(58))
                        .help("Memory pressure reading: \(r.system.memory_state)" + (r.system.memory_cause.map { " (\($0))" } ?? "")
                              + (r.system.memory_guard == true ? ". Ripsaw holds new tasks until it eases." : "."))
                        Spacer(minLength:14)
                    }
                }.padding(.horizontal,ui(23)).padding(.bottom,ui(21)).frame(minHeight:proxy.size.height,alignment:.topLeading)
            }
        }.background(Ink.panel)
    }

    func title(_ name:String,_ icon:String) -> some View {
        HStack(spacing:ui(8)) {
            Image(systemName:icon).symbolVariant(.none).frame(width:ui(17))
            Text(name).font(.system(size:ui(15),weight:.semibold)).lineLimit(1)
        }
    }

    func exclusive(_ s:Solo) -> some View {
        VStack(alignment:.leading,spacing:ui(0)) {
            Text("Exclusive access").font(.system(size:ui(14),weight:.semibold)).frame(height:ui(24)).padding(.top,ui(23))
            HStack(spacing:ui(13)) {
                Image(systemName:"lock").font(.system(size:ui(19))).foregroundStyle(themed("RST3"))
                    .frame(width:ui(41),height:ui(41)).background(themed("RSP3").opacity(0.13),in:RoundedRectangle(cornerRadius:ui(11)))
                VStack(alignment:.leading,spacing:ui(6)) {
                    Text(m.endpoint.name).font(.system(size:ui(19),weight:.semibold))
                    Text("Solo job \(String(s.id))").foregroundStyle(Ink.muted)
                }
            }.frame(height:ui(48)).padding(.vertical,ui(23))
            HStack(alignment:.top,spacing:ui(11)) {
                Image(systemName:"lock").foregroundStyle(Ink.bad)
                VStack(alignment:.leading,spacing:ui(6)) {
                    Text(r.pool.queued > 0 ? "Other jobs are waiting" : "Exclusive access").foregroundStyle(Ink.bad).bold()
                    Text("Only this job starts tasks until its last task ends. Other programs can still use the CPU.").lineSpacing(3).fixedSize(horizontal:false,vertical:true)
                }
            }.padding(ui(15)).frame(maxWidth:.infinity,minHeight:ui(105),alignment:.leading).background(themed("RSBadbg"),in:RoundedRectangle(cornerRadius:ui(12)))
            rule.padding(.vertical,ui(15))
            Pair("Solo job",String(s.id)).frame(height:ui(30))
            Pair("Label",s.label).frame(height:ui(30))
            if let timer = m.session.history.soloTimer {
                Pair(timer.origin == .exclusive ? "Exclusive time" : "Solo run time",timer.clock(at:r.stamp)).frame(height:ui(30))
            } else { Pair("Exclusive time","Unknown").frame(height:ui(30)) }
            Pair("Free",balance(shownAvailable(m.session.history,r))).frame(height:ui(30))
            rule.padding(.top,ui(15)).padding(.bottom,ui(23))
            Text("What happens next?").font(.system(size:ui(14),weight:.semibold)).padding(.bottom,ui(12))
            Text("Other jobs resume when it ends. Jobs that waited get a turn before the next solo run. Other limits still apply.")
                .lineSpacing(4).foregroundStyle(Ink.muted).fixedSize(horizontal:false,vertical:true)
            Spacer(minLength:26)
        }
    }

    @ViewBuilder var host: some View {
        HStack(spacing:ui(8)) {
            title(m.endpoint.name,m.endpoint.remote ? "server.rack" : "desktopcomputer")
            Spacer(minLength:8)
            // Never more than the Idle figure below: the budget may allow more,
            // but other programs hold the rest. The tooltip gives both terms.
            let spare = shownAvailable(m.session.history,r)
            let cpus = r.system.host?.cpus ?? r.pool.budget
            Text(r.pool.budget == cpus ? available(spare) : "\(balance(spare)) of \(r.pool.budget) free")
                .font(.system(size:ui(15),weight:.semibold)).monospacedDigit().lineLimit(1)
                .foregroundStyle(spare >= 1 ? Ink.good : spare >= 0 ? Ink.warn : Ink.bad)
                .accessibilityLabel("\(balance(spare)) CPUs free")
                .help(availableHelp)
        }
        .frame(height:ui(24)).padding(.top,ui(24))
        VStack(alignment:.leading,spacing:ui(0)) {
            if let h = r.system.host, h.cpus > 0 {
                let steady = m.session.history.steady
                let usage = (steady { $0.system.host?.busy } ?? h.busy)/Double(h.cpus)
                HStack(alignment:.firstTextBaseline,spacing:ui(6)) {
                    Text(h.cpus,format:.number.grouping(.never))
                        .accessibilityLabel("\(h.cpus) logical CPUs")
                    Text(h.cpus == 1 ? "CPU" : "CPUs")
                        .font(.system(size:ui(15),weight:.semibold)).accessibilityHidden(true)
                    Spacer(minLength:4)
                    Text(usage,format:.percent.precision(.fractionLength(0)))
                        .accessibilityLabel("CPU busy \(usage,format:.percent.precision(.fractionLength(0)))")
                    Text("busy").font(.system(size:ui(15),weight:.semibold)).accessibilityHidden(true)
                }
                .font(.system(size:ui(42),weight:.bold)).foregroundStyle(Ink.main)
                .lineLimit(1).minimumScaleFactor(0.75).frame(height:ui(56))
                .help("Total logical CPUs and the percentage in use on this host")
                // The three parts always add up to the host's CPUs. A task too new
                // to measure keeps Ripsaw's last full reading, marked with "~".
                let recent = m.session.history.values.last { $0.used != nil && r.date.timeIntervalSince($0.date) < 15 }
                let measured = r.groups.compactMap(\.cpus)
                let pool = (r.used != nil ? steady { $0.used } : nil) ?? r.used ?? recent?.used ?? (measured.isEmpty ? nil : measured.reduce(0,+))
                let exact = r.used != nil && r.system.alignedCPU == true
                let cpus = Double(h.cpus)
                let idle = (min(cpus,max(0,steady { $0.system.host?.idle } ?? h.idle)) * 10).rounded() / 10
                let ripsaw = pool.map { (min(cpus - idle,max(0,$0)) * 10).rounded() / 10 }
                let other = max(0,cpus - idle - (ripsaw ?? 0))
                // Retarget only the fills on each live tick. The figures stay exact,
                // and a new host or stream starts at its own measured load.
                let continuous = !m.session.stale && !m.session.history.breaks.contains(r.id)
                let motion: Animation? = continuous && !reduceMotion ? .smooth(duration:0.30) : nil
                GeometryReader { geo in
                    ZStack(alignment:.leading) {
                        themed("RSEdge")
                        themed("RSP1").frame(width:geo.size.width*min(1,max(0,usage)))
                            .animation(motion,value:usage)
                        if let used = ripsaw {
                            themed("RSP0").frame(width:geo.size.width*min(1,max(0,used/Double(h.cpus))))
                                .overlay(alignment:.trailing) { Ink.panel.frame(width:ui(2)) }
                                .animation(motion,value:used)
                        }
                    }.clipShape(Capsule())
                }
                .id([m.endpoint.alias,r.stream])
                .frame(height:ui(11)).padding(.top,ui(10))
                // Size the columns from capacity, so live readings never redistribute the gaps.
                let capacity = decimal(Double(h.cpus))
                HStack(spacing:ui(0)) {
                    // The plain number: with Other and Idle it sums to the CPUs.
                    key(0,"Jobs",ripsaw.map { decimal($0) } ?? "—",
                        valueTemplate:capacity)
                        .help(exact ? "CPU used by the tasks of jobs Ripsaw runs" : ripsaw == nil ? "Jobs' tasks are not measured yet" : "An estimate: CPU used by jobs' tasks at the last full reading. A new task is not measured yet.")
                    Spacer()
                    key(1,"Other",ripsaw == nil ? decimal(cpus - idle) : decimal(other),valueTemplate:capacity)
                        .help(ripsaw == nil ? "CPU in use on this host" : "CPU used by programs outside Ripsaw")
                    Spacer()
                    key(nil,"Idle",decimal(idle),valueTemplate:capacity)
                        .help("Unused CPU. Jobs + Other + Idle = \(h.cpus) CPUs")
                }.frame(height:ui(18)).padding(.top,ui(10))
            } else { Text("Host CPU unavailable").foregroundStyle(Ink.muted) }
        }.frame(height:ui(136)).offset(y:-5)
        rule
    }

    /// The Idle figure in the CPU bar, smoothed the same way.
    private var hostIdle: Double? {
        guard let h = r.system.host else { return nil }
        return min(Double(h.cpus),max(0,m.session.history.steady { $0.system.host?.idle } ?? h.idle))
    }

    // Available is the smaller of two terms; name both, and which one holds.
    private var availableHelp: String {
        let p = r.pool
        let budget = "The budget balance is \(decimal(p.balance)): the \(p.budget)-CPU budget minus Ripsaw's charge of \(decimal(p.charge))."
        let tail = " A task starts at 1.0 or more. Below that, waiting tasks wait; running tasks are never slowed."
        guard let idle = hostIdle ?? p.host_idle else { return "Free is the budget balance. " + budget + tail }
        let which = idle < p.balance - 0.05 ? "Idle CPU holds it: other programs use the rest." : "The budget holds it."
        return "Free is never more than idle CPU (\(decimal(idle))) or the budget balance. " + which + " " + budget + tail
    }

    func key(_ i: Int?,_ label: String,_ value: String,
             labelTemplate: String? = nil, valueTemplate: String? = nil) -> some View {
        HStack(spacing:ui(5)) {
            Dot(i.map { themed("RSP\($0)") } ?? themed("RSEdge"))
            ZStack(alignment:.leading) {
                if let labelTemplate { Text(labelTemplate).hidden() }
                Text(label).fixedSize()
            }.foregroundStyle(Ink.muted)
            if let valueTemplate {
                Text(valueTemplate).hidden()
                    .overlay(alignment:.trailing) { Text(value).minimumScaleFactor(0.75) }
                    .fontWeight(.semibold).monospacedDigit()
            } else {
                Text(value).fontWeight(.semibold)
            }
        }.lineLimit(1).font(.system(size:ui(12)))
    }

    // State in plain words, then its effect. The mode goes in the tooltip.
    private var diskState: (text: String, color: Color) {
        switch r.system.disk_state {
        case "normal"?, "idle"?: return ("Normal",Ink.good)
        case "pressure"?:
            return r.system.disk_mode == "auto" ? ("Busy · new disk work waits",Ink.warn) : ("Busy",Ink.warn)
        case "warming"?: return ("Measuring…",Ink.muted)
        default: return ("Not measured",Ink.muted)
        }
    }

    private var memoryState: (text: String, color: Color) {
        if r.system.memory_guard == true {
            // A kill is the plainest sign the pool ran out; say so.
            return (r.system.memory_cause == "out-of-memory kill" ? "Out of memory · new work waits" : "Tight · new work waits",Ink.bad)
        }
        switch r.system.memory_state {
        case "normal": return ("Normal",Ink.good)
        case "warning", "critical": return ("Tight",Ink.warn)
        default: return ("Not measured",Ink.muted)
        }
    }

    private var diskMode: String { diskModeName(r.system.disk_mode) }

    private var loadValues: [Double]? { r.system.disk_load.flatMap { $0.count == 3 ? $0 : nil } }
    private var stallValues: [Double]? { r.system.disk_stall.flatMap { $0.count == 3 ? $0 : nil } }

    private var diskOperations: String? {
        guard let w = r.system.write_iops else { return nil }
        var text = "\(Int(w.rounded()).formatted()) writes/s"
        if let f = r.system.flush_iops { text += " · \(Int(f.rounded()).formatted()) flushes/s" }
        return text
    }

    private var diskExtraHeight: CGFloat {
        (loadValues == nil ? 0 : 44) + (stallValues == nil ? 0 : 30) + (diskOperations == nil ? 0 : 22)
    }

    // Like `uptime`: the latest 10 seconds large, then 1 and 5 minutes.
    @ViewBuilder private var diskLoad: some View {
        if let load = loadValues {
            VStack(spacing:ui(3)) {
                averageRow(nil,["now","1 min","5 min"].map { Text($0).font(.system(size:ui(10))).foregroundStyle(Ink.muted) })
                averageRow("Load",load.indices.map { i in
                    averageText(load[i].formatted(.number.precision(.fractionLength(1))),large:i == 0,color:Ink.main)
                }).help("Average disk requests in flight, like CPU load: over the last 10 seconds, 1 minute and 5 minutes.")
                if let stall = stallValues {
                    // The disk guard reacts at 10%, so warn from there.
                    averageRow("Stalled",stall.indices.map { i in
                        averageText("\(Int(stall[i].rounded()))%",large:i == 0,color:stall[i] >= 10 ? Ink.warn : Ink.main)
                    }).help("Share of time every active task waited on the disk (Linux pressure stall): over the last 10 seconds, 1 minute and 5 minutes.")
                    averageRow(nil,stall.map { v in
                        Capsule().fill(Ink.line).frame(width:ui(52),height:ui(4))
                            .overlay(alignment:.leading) {
                                Capsule().fill(v >= 10 ? Ink.warn : Ink.good).frame(width:ui(52)*min(1,v/100))
                            }
                    })
                }
            }.padding(.top,ui(6))
        }
    }

    private func averageText(_ text: String,large: Bool,color: Color) -> Text {
        Text(text).font(.system(size:large ? 20 : 13,weight:large ? .semibold : .regular)).monospacedDigit().foregroundStyle(color)
    }

    private func averageRow<V: View>(_ name: String?,_ cells: [V]) -> some View {
        HStack(alignment:.firstTextBaseline,spacing:ui(0)) {
            Text(name ?? "").font(.system(size:ui(12))).foregroundStyle(Ink.muted).frame(width:ui(58),alignment:.leading)
            ForEach(cells.indices,id:\.self) { i in cells[i].frame(maxWidth:.infinity,alignment:.trailing) }
        }
    }

    @ViewBuilder func io(_ network: Bool) -> some View {
        let a = network ? r.system.rx_bytes_per_sec : r.system.read_bytes_per_sec
        let b = network ? r.system.tx_bytes_per_sec : r.system.write_bytes_per_sec
        VStack(alignment:.leading,spacing:ui(0)) {
            HStack {
                title(network ? "Network" : "Disk I/O",network ? "waveform.path.ecg" : "internaldrive")
                Spacer()
                if network {
                    Button(m.network ? "Hide" : "Show") { m.network.toggle() }.foregroundStyle(Ink.link).font(.system(size:ui(12),weight:.semibold))
                } else {
                    let disk = diskState
                    Text(disk.text).fontWeight(.semibold).foregroundStyle(disk.color).lineLimit(1).minimumScaleFactor(0.8)
                        .help("Disk mode: " + diskMode + (r.system.disk_state.map { " · reading: " + $0 } ?? ""))
                }
            }.frame(height:ui(24)).padding(.top,ui(17))
            if network && !m.network {
                Text("Network activity is hidden. It has no effect on scheduling.").foregroundStyle(Ink.muted).padding(.top,ui(19))
            } else if a != nil || b != nil || m.session.supportsRates || !m.endpoint.remote {
                if !network { diskLoad }
                // A white card with a hairline edge, like the CPU chart's ground,
                // so the chart reads as something to hover over.
                Plot(history:m.session.history,mode:network ? .network : .disk,host:m.endpoint.name,timeScale:m.timeScale).frame(height:ui(57))
                    .overlay {
                        if a == nil && b == nil {
                            Text(m.session.stale ? "Last known activity" : "Waiting for measurements…")
                                .font(.caption).foregroundStyle(Ink.muted).padding(ui(4)).background(Ink.panel)
                        }
                    }
                    .padding(.horizontal,ui(6)).padding(.vertical,ui(5))
                    .background(Ink.paper,in:RoundedRectangle(cornerRadius:ui(6)))
                    .overlay(RoundedRectangle(cornerRadius:ui(6)).strokeBorder(Ink.line,lineWidth:1))
                    .padding(.top,ui(9))
                HStack {
                    let h = m.session.history
                    key(network ? 2 : 0,network ? "In":"Read",bytes(a == nil ? nil : h.steady { network ? $0.system.rx_bytes_per_sec : $0.system.read_bytes_per_sec }))
                    Spacer()
                    key(network ? 3 : 1,network ? "Out":"Write",bytes(b == nil ? nil : h.steady { network ? $0.system.tx_bytes_per_sec : $0.system.write_bytes_per_sec }))
                }.frame(height:ui(22)).padding(.top,ui(8))
                if !network, let ops = diskOperations {
                    Text(ops).font(.system(size:ui(11))).foregroundStyle(Ink.muted).monospacedDigit().padding(.top,ui(2)).padding(.bottom,ui(10))
                        .help("Completed disk writes and cache flushes per second. Many small synced writes can keep a disk busy at low MB/s.")
                }
            } else if !network {
                VStack(spacing:ui(10)) {
                    Pair("Disk",diskState.text)
                    Pair("Tasks waiting for disk",r.system.disk_waiting.map { $0.formatted() } ?? "—")
                }.padding(.top,ui(16))
            } else {
                Text("This host doesn’t report network rates.").foregroundStyle(Ink.muted).padding(.top,ui(19))
            }
            Spacer(minLength:0)
        // A minimum, not a fixed height: the load figures keep their size at
        // every view size, so a fixed height clipped the last line.
        }.frame(minHeight:ui(165 + (network ? 0 : diskExtraHeight)),alignment:.top)
            .help(m.endpoint.remote && !m.session.supportsRates
                  ? "This version of the remote observer reports disk pressure and waits only."
                  : "Rates cover the whole machine, including programs outside Ripsaw.")
        rule
    }
}


// The native segmented picker can temporarily expand during selection.
// Keep both labels and hit targets fixed, including while the mouse is down.
private struct CPUChartSwitch: View {
    @Binding var selection: CPUStyle
    @FocusState private var focus: CPUStyle?

    var body: some View {
        HStack(spacing:ui(0)) {
            segment("Stacked", .stacked)
            segment("Heatmap", .heatmap)
        }
        .background(Color.primary.opacity(0.08),in:RoundedRectangle(cornerRadius:ui(6)))
        .accessibilityElement(children:.contain)
        .accessibilityLabel("CPU chart")
        .onKeyPress(keys:[.leftArrow,.rightArrow]) { key in
            selection = key.key == .leftArrow ? .stacked : .heatmap
            focus = selection
            return .handled
        }
    }

    private func segment(_ label:LocalizedStringKey,_ mode:CPUStyle) -> some View {
        let selected = selection == mode
        return Button { selection = mode } label: {
            Text(label)
                .font(.system(size:ui(13),weight:.medium))
                .foregroundStyle(selected ? Color.white : Ink.main)
                .frame(width:ui(81),height:ui(24))
                .background(selected ? themed("RSButtonEnd") : .clear,in:RoundedRectangle(cornerRadius:ui(6)))
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .focused($focus,equals:mode)
        .accessibilityAddTraits(selected ? .isSelected : [])
    }
}

private struct TimeScaleControl: View {
    let setting: TimeScaleSetting
    @State private var showing = false

    var body: some View {
        Button { showing.toggle() } label: {
            Label("Time scale",systemImage:"slider.horizontal.3")
                .font(.system(size:ui(12),weight:.medium))
                .padding(.horizontal,ui(12)).frame(height:ui(27))
                .background(Ink.panel,in:Capsule()).overlay(Capsule().strokeBorder(Ink.line))
        }
        .buttonStyle(.plain)
        .help("Adjust how quickly the past 15 minutes compress toward the left")
        .popover(isPresented:$showing,arrowEdge:.bottom) {
            let percent = setting.percent
            VStack(alignment:.leading,spacing:ui(12)) {
                HStack {
                    Text("Latest minute").fontWeight(.semibold)
                    Spacer()
                    Text("\(Int(percent.rounded()))% of chart").monospacedDigit().foregroundStyle(.secondary)
                }
                VStack(spacing:ui(4)) {
                    TimeScaleSlider(setting:setting)
                    HStack { Text("More history"); Spacer(); Text("More recent detail") }
                        .font(.caption).foregroundStyle(.secondary)
                }
                Divider()
                HStack {
                    Text("Always shows 15 minutes").foregroundStyle(.secondary)
                    Spacer()
                    Button("Reset") { setting.commit(ChartTimeScale.defaultPercent) }
                        .disabled(percent == ChartTimeScale.defaultPercent)
                }
            }.font(.system(size:ui(13))).lineLimit(nil).frame(width:ui(265)).padding(ui(16)).modifier(KeyboardFocusRings())
                // System colors on the popover's own material: the popover window takes the
                // system appearance, which can differ from the app's ink.
                .foregroundStyle(.primary).presentationBackground(.regularMaterial)
        }
    }
}

private struct TimeScaleSlider: View {
    let setting: TimeScaleSetting
    @State private var offset: Double?

    var body: some View {
        GeometryReader { proxy in
            let track = TimeScaleTrack(width:proxy.size.width)
            let center = track.center(setting.percent)
            // The native glass thumb can spring away from its fill on quick
            // reversals. Render both from the same position in one pass.
            ZStack(alignment:.leading) {
                Capsule().fill(Ink.muted.opacity(0.2)).frame(height:ui(6))
                Capsule().fill(themed("RSButtonEnd")).frame(width:center,height:ui(6))
                Capsule().fill(.white)
                    .overlay(Capsule().strokeBorder(.black.opacity(0.12)))
                    .shadow(color:.black.opacity(0.20),radius:2,y:1)
                    .frame(width:2*TimeScaleTrack.radius,height:ui(16))
                    .offset(x:center-TimeScaleTrack.radius)
            }
            .frame(height:ui(24))
            .contentShape(Rectangle())
            .gesture(DragGesture(minimumDistance:0)
                .onChanged { event in
                    let grab = offset ?? track.grabOffset(at:event.startLocation.x,percent:setting.percent)
                    if offset == nil { offset = grab }
                    setting.percent = ChartTimeScale.snapped(track.percent(at:event.location.x,offset:grab))
                }
                .onEnded { event in
                    setting.commit(track.percent(at:event.location.x,offset:offset ?? 0))
                    offset = nil
                })
        }
        .frame(height:ui(24))
        .transaction { $0.animation = nil }
        .focusable()
        .onKeyPress(keys:[.leftArrow,.rightArrow]) { key in
            setting.commit(setting.percent.rounded() + (key.key == .leftArrow ? -1 : 1))
            return .handled
        }
        .accessibilityRepresentation {
            Slider(value:Binding(get:{ setting.percent },set:{ setting.commit($0) }),in:ChartTimeScale.range,step:ChartTimeScale.step)
                .accessibilityLabel("Width of latest minute")
                .accessibilityValue("\(Int(setting.percent.rounded())) percent")
        }
        .onDisappear {
            if offset != nil { setting.commit(setting.percent); offset = nil }
        }
    }
}
