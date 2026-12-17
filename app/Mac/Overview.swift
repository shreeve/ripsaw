import SwiftUI

struct Overview: View {
    @Bindable var m: Monitor
    let r: Reading
    @FocusState private var searching: Bool
    @State private var showSearch = false
    @AppStorage("cpuChartStyle") private var cpuStyle = CPUStyle.stacked
    private var locked: Bool { r.pool.solo?.exclusive == true }
    var body: some View {
        VStack(spacing:0) {
            chart
            Ink.line.frame(height:1)
            table
        }.frame(maxWidth:.infinity,maxHeight:.infinity)
    }

    private func closeSearch() {
        m.filter = ""
        searching = false
        showSearch = false
    }

    private var finishedSummary: String {
        let s = m.session
        return "Observed job results · " + String(s.finished-s.failed-s.cancelled) + " succeeded, " + String(s.failed) + " failed, " + String(s.cancelled) + " cancelled"
    }

    var chart: some View {
        let heat = cpuStyle == .heatmap
        return VStack(spacing:0) {
            HStack {
                Text("CPU use").font(.system(size:21,weight:.bold))
                    .help("The line shows total host usage. The dashed line marks the pool budget of \(r.pool.budget) CPUs.")
                Spacer()
                TimeScaleControl(setting:m.timeScale)
            }
            .overlay {
                CPUChartSwitch(selection:$cpuStyle)
                    .padding(.leading,Plot.leftAxisWidth)
                    .padding(.trailing,Plot.rightAxisWidth)
                    .help("Stacked shows workloads. Heatmap shades each logical CPU by activity. The line shows total host usage.")
            }
            .lineLimit(1).frame(height:26).padding(.bottom,8)
            Plot(history:m.session.history,mode:.cpu,timeScale:m.timeScale,style:cpuStyle,
                 processors:heat ? m.processorHistory : [],unavailable:heat && m.processorFailure)
                .frame(minHeight:102,maxHeight:192).layoutPriority(1)
            status
        }.padding(.horizontal,26).padding(.top,22).padding(.bottom,14).frame(height:297)
    }

    var eventTitle: String {
        if let s = r.pool.solo { return s.title + " · " + s.label }
        if let e = m.session.history.released { return e.resumed ? "Shared work resumed" : "\(e.label) released the pool" }
        if r.system.memory_guard == true { return "Memory guard is holding new starts" }
        if let n = r.system.disk_waiting, n > 0 { return "Disk pacing · \(n) waiting" }
        return r.pool.jobs == 0 ? "Pool idle" : "Shared work"
    }

    private var status: some View {
        HStack(spacing:9) {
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
                Text(solo.label + "  #" + String(solo.id)).bold()
                if let why = solo.why { Text(why).layoutPriority(-1) }
                Spacer()
                if locked, let timer = m.session.history.soloTimer {
                    Text(timer.banner(at:r.stamp)).bold().monospacedDigit().fixedSize()
                } else if let n = solo.draining { Text("\(n) live to drain") }
                else if let n = solo.ordinary_turns { Text("\(n) ordinary turns") }
            } else {
                Image(systemName:m.session.history.released?.resumed == true ? "checkmark" : "waveform.path.ecg")
                Text(eventTitle).bold()
                if let e = m.session.history.released, e.resumed {
                    Text("\(e.label) released the pool \(max(0,(r.stamp-e.stamp)/1000))s ago")
                        .foregroundStyle(Ink.muted).layoutPriority(-1)
                }
                Spacer()
                Text(r.pool.starts_per_sec.map { String(format:"%.1f starts/s",$0) } ?? "— starts/s").bold()
                Divider().frame(height:14)
                Text("\(m.session.finished.formatted()) finished").bold().help(finishedSummary)
                if m.session.failed > 0 { Text("\(m.session.failed) failed").foregroundStyle(Ink.bad).bold() }
            }
        }
        .padding(.horizontal,14).frame(height:34)
        .foregroundStyle(m.session.stale ? Ink.warn : locked ? Color.white : r.pool.solo == nil ? Ink.good : Ink.warn)
        .background {
            if m.session.stale { Color("RSWarnbg") }
            else if locked { Ink.red }
            else { (r.pool.solo == nil ? Color("RSP0") : Ink.warn).opacity(0.11) }
        }.clipShape(RoundedRectangle(cornerRadius:9))
        .font(.system(size:12)).lineLimit(1)
    }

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
            VStack(spacing:0) {
                HStack(spacing:16) {
                    Text(taskCount(r.pool.jobs,"job"))
                        .font(.system(size:19,weight:.bold))
                    Text(taskCount(r.pool.live,"live task") + "  ·  \(r.pool.queued.formatted()) queued")
                        .foregroundStyle(Ink.muted)
                    Spacer()
                    if showSearch || !m.filter.isEmpty {
                        HStack(spacing:6) {
                            Image(systemName:"magnifyingglass").foregroundStyle(Ink.muted)
                            TextField("Filter labels",text:$m.filter).textFieldStyle(.plain).focused($searching)
                                .onAppear { searching = true }
                                .onExitCommand { closeSearch() }
                            Button { closeSearch() } label: { Image(systemName:"xmark.circle.fill") }
                                .foregroundStyle(Ink.muted).accessibilityLabel("Clear filter")
                        }.padding(.horizontal,10).frame(width:165,height:28)
                            .background(Ink.panel,in:Capsule())
                            .overlay(Capsule().strokeBorder(searching ? Ink.link : Ink.line))
                    } else {
                        Button { showSearch = true } label: {
                            Image(systemName:"magnifyingglass").frame(width:24,height:28).contentShape(Rectangle())
                        }.foregroundStyle(Ink.muted).help("Filter labels  ⌘F").accessibilityLabel("Filter labels")
                    }
                    Button("Details") { m.browse() }.foregroundStyle(Ink.link).font(.system(size:12,weight:.semibold))
                }.lineLimit(1).padding(.horizontal,13).frame(height:61)
                .onReceive(NotificationCenter.default.publisher(for:.findJob)) { _ in
                    if m.sheet == nil { showSearch = true; searching = true }
                }
                .onChange(of:m.endpoint.alias) { closeSearch() }
                Ink.line.frame(height:1).padding(.horizontal,13)
                if rows.isEmpty {
                    Spacer()
                    Text(!m.filter.isEmpty ? "No matching labels" : "Ready for the next job").foregroundStyle(Ink.muted)
                    Spacer()
                } else {
                    ScrollView {
                        VStack(spacing:0) {
                            ForEach(rows) { g in
                                let ended = m.session.finishing.first { $0.group.id == g.id && $0.group.progress?.job_id == g.progress?.job_id }
                                Button { m.browse(g.other == true ? nil : g.label, recent:ended != nil) } label: {
                                    WorkloadRow(group:ended?.group ?? g, history:m.session.history,
                                                finished:ended != nil, compact:m.viewSize < 2, narrow:area.size.width < 865)
                                        .padding(.horizontal,13).frame(height:m.row+41)
                                        .contentShape(Rectangle())
                                }
                                .modifier(FinishedFade(time:ended?.time))
                                .help(g.holds.keys.sorted().map { "\($0) · \(g.holds[$0] ?? 0)" }.joined(separator:"\n"))
                                Ink.line.frame(height:1).padding(.horizontal,13)
                            }
                        }.padding(.top,3)
                    }
                }
            }.padding(.horizontal,13).padding(.bottom,10).frame(maxHeight:.infinity)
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
    private var color: Color { workloadColor(group.band) }
    private var hold: String {
        let reason = group.reason
        if reason == "unreported" { return "Waiting" }
        if reason == "cpu" { return "CPU limit" }
        if reason.hasPrefix("solo job ") { return "Blocked by Solo" }
        return reason
    }

    private var subtitle: String {
        if finished { return "Finished" }
        if group.progress == nil { return taskCount(group.jobs,"job") }
        if group.live > 0 && group.queued > 0 { return "\(group.live.formatted()) running · \(group.queued.formatted()) waiting" }
        return group.live > 0 ? "\(group.live.formatted()) running" : "\(group.queued.formatted()) waiting"
    }

    var body: some View {
        HStack(spacing:narrow ? 12 : 20) {
            HStack(spacing:10) {
                Image(systemName:finished ? "checkmark" : "terminal")
                    .font(.system(size:14,weight:.semibold)).foregroundStyle(color)
                    .frame(width:32,height:32).background(color.opacity(0.12),in:RoundedRectangle(cornerRadius:9))
                VStack(alignment:.leading,spacing:5) {
                    Text(group.label).font(.system(size:compact ? 13 : 15,weight:.semibold)).truncationMode(.middle)
                    Text(subtitle)
                        .foregroundStyle(finished ? Ink.good : Ink.muted)
                }
            }.frame(width:narrow ? 156 : 185,alignment:.leading)
            VStack(alignment:.leading,spacing:9) {
                HStack(spacing:5) {
                    Text(group.taskSummary).fontWeight(.semibold).layoutPriority(1)
                    if !finished, let timing = history.timing(for:group) {
                        Text("• " + timing).foregroundStyle(Ink.muted)
                    }
                    if group.progress == nil && !hold.isEmpty && hold != "Waiting" {
                        Text("• " + hold).foregroundStyle(Ink.warn)
                    }
                    Spacer(minLength:0)
                    if let p = group.progress, p.completed > 0 {
                        Text("\(p.percent)%").fontWeight(.semibold)
                    }
                }.font(.system(size:narrow ? 12 : 13)).minimumScaleFactor(0.8)
                if let p = group.progress { progressBar(p) }
            }
            if !finished {
                VStack(alignment:.trailing,spacing:5) {
                    Text(decimal(group.cpus) + " CPUs").fontWeight(.semibold)
                    if let p = group.progress {
                        if p.failed > 0 { Text("\(p.failed) failed").foregroundStyle(Ink.bad) }
                        else if p.withdrawn > 0 { Text("\(p.withdrawn) withdrawn").foregroundStyle(Ink.warn) }
                        else if group.live == 0 && !hold.isEmpty { Text(hold).foregroundStyle(Ink.warn) }
                    }
                }.frame(width:110,alignment:.trailing)
            } else {
                Label("Complete",systemImage:"checkmark.circle.fill").foregroundStyle(Ink.good).frame(width:110,alignment:.trailing)
            }
            Image(systemName:"chevron.right").foregroundStyle(Ink.muted).font(.caption)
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
                .background(Color("RSEdge").opacity(0.5))
                .clipShape(Capsule())
        }
        .frame(height:8)
        .help("Completed tasks fill the bar. Failures appear in red. Running and waiting tasks leave it empty.")
        .accessibilityElement(children:.ignore)
        .accessibilityLabel("Task completion")
        .accessibilityValue("\(p.completed) of \(p.total) completed, \(p.failed) failed")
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
    }.frame(height:5)
}

struct Machine: View {
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Bindable var m: Monitor
    let r: Reading
    var showOwner = false
    private var rule: some View { Ink.line.frame(height:1) }
    var body: some View {
        GeometryReader { proxy in
            ScrollView {
                VStack(alignment:.leading,spacing:0) {
                    if showOwner, let s = r.pool.solo, s.exclusive {
                        exclusive(s)
                    } else {
                        host
                        io(false)
                        io(true)
                        HStack {
                            title("Memory pressure","memorychip")
                            Spacer()
                            let guardOn = r.system.memory_guard == true
                            let color = guardOn ? Ink.bad : (r.system.memory_state == "normal" ? Ink.good : Ink.muted)
                            Dot(color)
                            Text(guardOn ? "Guard active" : r.system.memory_state.capitalized).fontWeight(.semibold).foregroundStyle(color)
                        }.frame(height:58)
                        Spacer(minLength:14)
                    }
                }.padding(.horizontal,23).padding(.bottom,21).frame(minHeight:proxy.size.height,alignment:.topLeading)
            }
        }.background(Ink.panel)
    }

    func title(_ name:String,_ icon:String) -> some View {
        HStack(spacing:8) {
            Image(systemName:icon).symbolVariant(.none).frame(width:17)
            Text(name).font(.system(size:15,weight:.semibold)).lineLimit(1)
        }
    }

    func exclusive(_ s:Solo) -> some View {
        VStack(alignment:.leading,spacing:0) {
            Text("Exclusive access").font(.system(size:14,weight:.semibold)).frame(height:24).padding(.top,23)
            HStack(spacing:13) {
                Image(systemName:"lock").font(.system(size:19)).foregroundStyle(Color("RST3"))
                    .frame(width:41,height:41).background(Color("RSP3").opacity(0.13),in:RoundedRectangle(cornerRadius:11))
                VStack(alignment:.leading,spacing:6) {
                    Text(m.endpoint.name).font(.system(size:19,weight:.semibold))
                    Text("Pool PID \(String(r.pool.pid))").foregroundStyle(Ink.muted)
                }
            }.frame(height:48).padding(.vertical,23)
            HStack(alignment:.top,spacing:11) {
                Image(systemName:"lock").foregroundStyle(Ink.bad)
                VStack(alignment:.leading,spacing:6) {
                    Text(r.pool.queued > 0 ? "Other jobs are waiting" : "Exclusive access").foregroundStyle(Ink.bad).bold()
                    Text("The owner has the pool until its last attempt ends. Other apps can still use the CPU.").lineSpacing(3).fixedSize(horizontal:false,vertical:true)
                }
            }.padding(15).frame(maxWidth:.infinity,minHeight:105,alignment:.leading).background(Color("RSBadbg"),in:RoundedRectangle(cornerRadius:12))
            rule.padding(.vertical,15)
            Pair("Owner","#\(s.id)").frame(height:30)
            Pair("Label",s.label).frame(height:30)
            if let timer = m.session.history.soloTimer {
                Pair(timer.origin == .exclusive ? "Exclusive time" : "Solo run time",timer.clock(at:r.stamp)).frame(height:30)
            } else { Pair("Exclusive time","Unknown").frame(height:30) }
            Pair("CPUs available",available(r.pool.balance)).frame(height:30)
            rule.padding(.top,15).padding(.bottom,23)
            Text("What happens next?").font(.system(size:14,weight:.semibold)).padding(.bottom,12)
            Text("Shared work resumes automatically. Eligible jobs get a turn before the next solo run. Other limits still apply.")
                .lineSpacing(4).foregroundStyle(Ink.muted).fixedSize(horizontal:false,vertical:true)
            Spacer(minLength:26)
        }
    }

    @ViewBuilder var host: some View {
        HStack(spacing:8) {
            title(m.endpoint.name,m.endpoint.remote ? "server.rack" : "desktopcomputer")
            Spacer(minLength:8)
            let spare = r.pool.balance
            let cpus = r.system.host?.cpus ?? r.pool.budget
            Text(r.pool.budget == cpus ? available(spare) : "\(balance(spare)) of \(r.pool.budget) available")
                .font(.system(size:15,weight:.semibold)).monospacedDigit().lineLimit(1)
                .foregroundStyle(spare >= 1 ? Ink.good : spare >= 0 ? Ink.warn : Ink.bad)
                .accessibilityLabel("\(balance(spare)) CPUs available")
                .help("Spare CPU: the \(r.pool.budget) CPU budget minus what running tasks use now. A new task starts when at least 1 is available. Below zero, queued work waits; running work is never slowed.")
        }
        .frame(height:24).padding(.top,24)
        VStack(alignment:.leading,spacing:0) {
            if let h = r.system.host, h.cpus > 0 {
                let usage = h.busy/Double(h.cpus)
                HStack(alignment:.firstTextBaseline,spacing:6) {
                    Text(h.cpus,format:.number.grouping(.never))
                        .accessibilityLabel("\(h.cpus) logical CPUs")
                    Text(h.cpus == 1 ? "CPU" : "CPUs")
                        .font(.system(size:15,weight:.semibold)).accessibilityHidden(true)
                    Spacer(minLength:4)
                    Text(usage,format:.percent.precision(.fractionLength(0)))
                        .accessibilityLabel("CPU busy \(usage,format:.percent.precision(.fractionLength(0)))")
                    Text("busy").font(.system(size:15,weight:.semibold)).accessibilityHidden(true)
                }
                .font(.system(size:42,weight:.bold)).foregroundStyle(Ink.main)
                .lineLimit(1).minimumScaleFactor(0.75).frame(height:56)
                .help("Total logical CPUs and the percentage in use on this host")
                // The three parts always add up to the host's CPUs. A task too new
                // to measure keeps Ripsaw's last full reading, marked with "~".
                let recent = m.session.history.values.last { $0.used != nil && r.date.timeIntervalSince($0.date) < 15 }
                let pool = r.used ?? recent?.used
                let exact = r.used != nil && r.system.alignedCPU == true
                let cpus = Double(h.cpus)
                let idle = (min(cpus,max(0,h.idle)) * 10).rounded() / 10
                let ripsaw = pool.map { (min(cpus - idle,max(0,$0)) * 10).rounded() / 10 }
                let other = max(0,cpus - idle - (ripsaw ?? 0))
                // Retarget only the fills on each live tick. The figures stay exact,
                // and a new host or stream starts at its own measured load.
                let continuous = !m.session.stale && !m.session.history.breaks.contains(r.id)
                let motion: Animation? = continuous && !reduceMotion ? .smooth(duration:0.30) : nil
                GeometryReader { geo in
                    ZStack(alignment:.leading) {
                        Color("RSEdge")
                        Color("RSP1").frame(width:geo.size.width*min(1,max(0,usage)))
                            .animation(motion,value:usage)
                        if let used = ripsaw {
                            Color("RSP0").frame(width:geo.size.width*min(1,max(0,used/Double(h.cpus))))
                                .overlay(alignment:.trailing) { Ink.panel.frame(width:2) }
                                .animation(motion,value:used)
                        }
                    }.clipShape(Capsule())
                }
                .id([m.endpoint.alias,r.stream])
                .frame(height:11).padding(.top,10)
                // Size the columns from capacity, so live readings never redistribute the gaps.
                let capacity = decimal(Double(h.cpus))
                HStack(spacing:0) {
                    key(0,"Ripsaw",ripsaw.map { (exact ? "" : "~") + decimal($0) } ?? "—",
                        labelTemplate:"Ripsaw",valueTemplate:"~" + capacity)
                        .help(exact ? "CPU used by Ripsaw's tasks" : ripsaw == nil ? "Ripsaw's tasks are not measured yet" : "CPU used by Ripsaw's tasks, from the last full reading: a new task is not measured yet")
                    Spacer()
                    key(1,"Other",ripsaw == nil ? decimal(cpus - idle) : decimal(other),labelTemplate:"Ripsaw",valueTemplate:"~" + capacity)
                        .help(ripsaw == nil ? "CPU in use on this host" : "CPU used by programs outside Ripsaw")
                    Spacer()
                    key(nil,"Idle",decimal(idle),labelTemplate:"Ripsaw",valueTemplate:"~" + capacity)
                        .help("Unused CPU. Ripsaw + Other + Idle = \(h.cpus) CPUs")
                }.frame(height:18).padding(.top,10)
            } else { Text("Host CPU unavailable").foregroundStyle(Ink.muted) }
        }.frame(height:136).offset(y:-5)
        rule
    }

    func key(_ i: Int?,_ label: String,_ value: String,
             labelTemplate: String? = nil, valueTemplate: String? = nil) -> some View {
        HStack(spacing:5) {
            Dot(i.map { Color("RSP\($0)") } ?? Color("RSEdge"))
            ZStack(alignment:.leading) {
                if let labelTemplate { Text(labelTemplate).hidden() }
                Text(label)
            }.foregroundStyle(Ink.muted)
            if let valueTemplate {
                Text(valueTemplate).hidden()
                    .overlay(alignment:.trailing) { Text(value).minimumScaleFactor(0.75) }
                    .fontWeight(.semibold).monospacedDigit()
            } else {
                Text(value).fontWeight(.semibold)
            }
        }.lineLimit(1).font(.system(size:12))
    }

    @ViewBuilder func io(_ network: Bool) -> some View {
        let a = network ? r.system.rx_bytes_per_sec : r.system.read_bytes_per_sec
        let b = network ? r.system.tx_bytes_per_sec : r.system.write_bytes_per_sec
        VStack(alignment:.leading,spacing:0) {
            HStack {
                title(network ? "Network" : "Disk I/O",network ? "waveform.path.ecg" : "internaldrive")
                Spacer()
                if network {
                    Button(m.network ? "Hide" : "Show") { m.network.toggle() }.foregroundStyle(Ink.link).font(.system(size:12,weight:.semibold))
                } else { Text(r.system.disk_mode?.capitalized ?? "Unavailable").foregroundStyle(Ink.muted) }
            }.frame(height:24).padding(.top,17)
            if network && !m.network {
                Text("Network activity is hidden. It has no effect on scheduling.").foregroundStyle(Ink.muted).padding(.top,19)
            } else if a != nil || b != nil || m.session.supportsRates || !m.endpoint.remote {
                Plot(history:m.session.history,mode:network ? .network : .disk,timeScale:m.timeScale).frame(height:57)
                    .overlay {
                        if a == nil && b == nil {
                            Text(m.session.stale ? "Last known activity" : "Waiting for measurements…")
                                .font(.caption).foregroundStyle(Ink.muted).padding(4).background(Ink.panel)
                        }
                    }.padding(.top,9)
                HStack {
                    key(network ? 2 : 0,network ? "In":"Read",bytes(a))
                    Spacer()
                    key(network ? 3 : 1,network ? "Out":"Write",bytes(b))
                }.frame(height:22).padding(.top,8)
            } else if !network {
                VStack(spacing:10) {
                    Pair("Disk pressure",r.system.disk_state?.capitalized ?? "—")
                    Pair("Waiting for disk",r.system.disk_waiting.map(String.init) ?? "—")
                }.padding(.top,16)
            } else {
                Text("This host doesn’t report network rates.").foregroundStyle(Ink.muted).padding(.top,19)
            }
            Spacer(minLength:0)
        }.frame(height:155)
            .help(m.endpoint.remote && !m.session.supportsRates
                  ? "This version of the remote observer reports disk pressure and waits only."
                  : "Rates cover the whole machine, including programs outside the pool.")
        rule
    }
}

private func taskCount(_ count:Int,_ unit:String) -> String {
    count.formatted() + " " + unit + (count == 1 ? "" : "s")
}

// The native segmented picker can temporarily expand during selection.
// Keep both labels and hit targets fixed, including while the mouse is down.
private struct CPUChartSwitch: View {
    @Binding var selection: CPUStyle
    @FocusState private var focus: CPUStyle?

    var body: some View {
        HStack(spacing:0) {
            segment("Stacked", .stacked)
            segment("Heatmap", .heatmap)
        }
        .background(Color.primary.opacity(0.08),in:RoundedRectangle(cornerRadius:6))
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
                .font(.system(size:13,weight:.medium))
                .foregroundStyle(selected ? Color.white : Ink.main)
                .frame(width:81,height:24)
                .background(selected ? Color.accentColor : .clear,in:RoundedRectangle(cornerRadius:6))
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
                .font(.system(size:12,weight:.medium))
                .padding(.horizontal,12).frame(height:27)
                .background(Ink.panel,in:Capsule()).overlay(Capsule().strokeBorder(Ink.line))
        }
        .buttonStyle(.plain)
        .help("Adjust how quickly the past 15 minutes compress toward the left")
        .popover(isPresented:$showing,arrowEdge:.bottom) {
            let percent = setting.percent
            VStack(alignment:.leading,spacing:12) {
                HStack {
                    Text("Latest minute").fontWeight(.semibold)
                    Spacer()
                    Text("\(percent.formatted(.number.precision(.fractionLength(1))))% of chart").monospacedDigit().foregroundStyle(Ink.muted)
                }
                VStack(spacing:4) {
                    TimeScaleSlider(setting:setting)
                    HStack { Text("More history"); Spacer(); Text("More live detail") }
                        .font(.caption).foregroundStyle(Ink.muted)
                }
                Divider()
                HStack {
                    Text("Always shows 15 minutes").foregroundStyle(Ink.muted)
                    Spacer()
                    Button("Reset") { setting.commit(ChartTimeScale.defaultPercent) }
                        .disabled(percent == ChartTimeScale.defaultPercent)
                }
            }.font(.system(size:13)).lineLimit(nil).frame(width:265).padding(16).modifier(KeyboardFocusRings())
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
                Capsule().fill(Ink.muted.opacity(0.2)).frame(height:6)
                Capsule().fill(Color.accentColor).frame(width:center,height:6)
                Capsule().fill(.white)
                    .overlay(Capsule().strokeBorder(.black.opacity(0.12)))
                    .shadow(color:.black.opacity(0.20),radius:2,y:1)
                    .frame(width:2*TimeScaleTrack.radius,height:16)
                    .offset(x:center-TimeScaleTrack.radius)
            }
            .frame(height:24)
            .contentShape(Rectangle())
            .gesture(DragGesture(minimumDistance:0)
                .onChanged { event in
                    let grab = offset ?? track.grabOffset(at:event.startLocation.x,percent:setting.percent)
                    if offset == nil { offset = grab }
                    setting.percent = track.percent(at:event.location.x,offset:grab)
                }
                .onEnded { event in
                    setting.commit(track.percent(at:event.location.x,offset:offset ?? 0))
                    offset = nil
                })
        }
        .frame(height:24)
        .transaction { $0.animation = nil }
        .focusable()
        .onKeyPress(keys:[.leftArrow,.rightArrow]) { key in
            setting.commit(setting.percent.rounded() + (key.key == .leftArrow ? -1 : 1))
            return .handled
        }
        .accessibilityRepresentation {
            Slider(value:Binding(get:{ setting.percent },set:{ setting.commit($0) }),in:ChartTimeScale.range,step:1)
                .accessibilityLabel("Width of latest minute")
                .accessibilityValue("\(Int(setting.percent.rounded())) percent")
        }
        .onDisappear {
            if offset != nil { setting.commit(setting.percent); offset = nil }
        }
    }
}
