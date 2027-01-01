import SwiftUI
import AppKit

struct Overview: View {
    @Bindable var m: Monitor
    let r: Reading
    @FocusState private var searching: Bool
    @State private var showSearch = false
    /// The job row under the pointer, whose ⓘ shows.
    @State private var hovered: String?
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
            return ("Since Ripsaw started: " + taskCount(done + failed,"task") + " done", failed,
                    "Tasks on this host since its Ripsaw started: \((done + failed).formatted()) done, of which \(failed.formatted()) failed for good. Counted by Ripsaw, not by this app.")
        }
        // An older pool keeps no totals: say whose count this is and from when.
        let s = m.session
        let since = s.since.map { "Since this app connected (" + $0.formatted(date:.omitted,time:.shortened) + ")" } ?? "Since this app connected"
        return (since + ": " + taskCount(s.tasksFinished + s.tasksFailed,"task") + " done", s.tasksFailed,
                "Tasks in runs this app saw end since it connected: \((s.tasksFinished + s.tasksFailed).formatted()) done, of which \(s.tasksFailed.formatted()) failed, in \(taskCount(s.finished,"run"))")
    }

    // Name the gray band: overflow jobs share one neutral color.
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
                        Text("Gray: " + (names.count == 1 ? names[0] : "\(names.count) jobs"))
                    }.font(.system(size:ui(12))).foregroundStyle(Ink.muted).padding(.leading,ui(10))
                    .help("The gray band sums jobs past the first six colors: " + names.joined(separator:", "))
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
                 processors:heat ? m.processorHistory : [],cores:m.session.cores,unavailable:heat && m.processorFailure)
                .frame(minHeight:ui(102),maxHeight:192).layoutPriority(1)
            status
        }.padding(.horizontal,ui(26)).padding(.top,ui(22)).padding(.bottom,ui(14)).frame(height:ui(297))
    }

    var eventTitle: String {
        if let s = r.pool.solo { return s.title + " · " + s.label }
        if let e = m.session.history.released { return e.resumed ? "Other runs resumed" : "\(e.label) finished its solo run" }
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
                Text(solo.label + " · Run " + String(solo.id)).bold()
                if let why = solo.why { Text(why).layoutPriority(-1) }
                Spacer()
                if locked, let timer = m.session.history.soloTimer {
                    Text(timer.banner(at:r.stamp)).bold().monospacedDigit().fixedSize()
                } else if let n = solo.draining { Text("waiting for " + taskCount(n,"running task") + " to end") }
                else if solo.state == "interlude" { Text("other work runs first" + (solo.interludeLeft.map { " · " + $0 } ?? "")) }
                else if let n = solo.ordinary_turns { Text("other runs take " + taskCount(n,"turn") + " first") }
            } else {
                Image(systemName:m.session.history.released?.resumed == true ? "checkmark" : "waveform.path.ecg")
                Text(eventTitle).bold()
                if let e = m.session.history.released, e.resumed {
                    Text("\(e.label) finished solo \(duration((r.stamp-e.stamp)/1000)) ago")
                        .foregroundStyle(Ink.muted).layoutPriority(-1)
                }
                Spacer()
                let t = tally
                HStack(spacing:ui(4)) {
                    Text(t.text)
                    if t.failed > 0 { Text("(\(t.failed.formatted()) failed)").foregroundStyle(Ink.bad) }
                }.bold().help(t.help)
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
        func width(_ s: String) -> CGFloat { TextWidth.of(s,ui(15),.semibold) }
        let widest = rows.map { width($0.label) }.max() ?? 0
        return max(narrow ? ui(156) : ui(185), min(widest,width(String(repeating:"n",count:24))) + ui(44))
    }

    private var workloadRows: [Group] {
        var groups = r.groups
        for item in m.session.finishing where !groups.contains(where:{ $0.id == item.group.id }) {
            groups.insert(item.group,at:min(item.index,groups.count))
        }
        return groups
    }

    /// A job row's toggle. Option-click opens or closes every listed job.
    private func toggle(_ g: Group,_ listed: [Group]) {
        let all = NSEvent.modifierFlags.contains(.option) ? listed.filter { $0.other != true }.map(\.id) : nil
        m.toggle(g.id,all:all)
    }

    private var infoWidth: CGFloat { ui(26) }

    /// The chevron at a row's right end. The row itself is the accessible
    /// control, so this repeat stays out of VoiceOver's way.
    private func chevron(_ open: Bool?,_ action: @escaping () -> Void) -> some View {
        Button(action:action) {
            Image(systemName:open == true ? "chevron.up" : "chevron.down").foregroundStyle(Ink.muted).font(.caption)
                .frame(width:ui(18),height:ui(28)).contentShape(Rectangle())
        }
        .opacity(open == nil ? 0 : 1).disabled(open == nil)
        // With Keyboard navigation on, a click would focus and ring it. The
        // row's own toggle takes focus and keyboard input instead.
        .focusable(false)
        .accessibilityHidden(true)
    }

    var table: some View {
        let visible = workloadRows
        let rows = visible.filter { m.filter.isEmpty || $0.label.localizedCaseInsensitiveContains(m.filter) }

        return GeometryReader { area in
            let narrow = area.size.width < ui(865)
            let labelWidth = labelColumn(rows,narrow:narrow)
            VStack(spacing:ui(0)) {
                HStack(spacing:ui(16)) {
                    Text(headerText(r.pool,labels:r.groups.filter { $0.other != true }.count,
                                    single:r.groups.allSatisfy { $0.progress?.total == $0.jobs }))
                        .font(.system(size:ui(17),weight:.bold))
                    Spacer()
                    if showSearch || !m.filter.isEmpty {
                        HStack(spacing:ui(6)) {
                            Image(systemName:"magnifyingglass").foregroundStyle(Ink.muted)
                            TextField("Filter jobs",text:$m.filter).textFieldStyle(.plain).focused($searching)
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
                        }.foregroundStyle(Ink.muted).help("Filter jobs  ⌘F").accessibilityLabel("Filter jobs")
                    }
                }.lineLimit(1).padding(.horizontal,ui(13)).frame(height:ui(61))
                .onReceive(NotificationCenter.default.publisher(for:.findJob)) { _ in
                    if m.sheet == nil { showSearch = true; searching = true }
                }
                .onChange(of:m.endpoint.alias) { closeSearch() }
                Ink.line.frame(height:ui(1)).padding(.horizontal,ui(13))
                if rows.isEmpty {
                    Spacer()
                    Text(!m.filter.isEmpty ? "No matching jobs" : "Ready for the next run").foregroundStyle(Ink.muted)
                    Spacer()
                } else {
                    ScrollViewReader { list in
                    ScrollView {
                        VStack(spacing:ui(0)) {
                            ForEach(rows) { g in
                                let ended = m.session.finishing.first { $0.group.id == g.id && $0.group.progress?.job_id == g.progress?.job_id }
                                jobRow(g,ended:ended,listed:rows,narrow:narrow,labelWidth:labelWidth)
                                if ended == nil && m.isOpen(g.id) { openJob(g,narrow:narrow,labelWidth:labelWidth) }
                                Ink.line.frame(height:ui(1)).padding(.horizontal,ui(13))
                            }
                        }.padding(.top,ui(3))
                    }
                    // An opened row scrolls into view once its detail has laid out.
                    .onChange(of:m.reveal) { _, id in
                        guard let id else { return }
                        DispatchQueue.main.asyncAfter(deadline:.now() + 0.3) {
                            withAnimation(.easeOut(duration:0.2)) { list.scrollTo("open:" + id) }
                            if m.reveal == id { m.reveal = nil }
                        }
                    }
                    }
                }
            }.padding(.horizontal,ui(13)).padding(.bottom,ui(10)).frame(maxHeight:.infinity)
        }
    }

    /// A job row: the row toggles its runs, ⓘ shows its details, the chevron repeats the toggle.
    @ViewBuilder private func jobRow(_ g: Group, ended: Session.FinishedRow?, listed: [Group], narrow: Bool, labelWidth: CGFloat) -> some View {
        let live = ended == nil
        let open = live && m.isOpen(g.id)
        let details = live && g.other != true
        let one = g.jobs == 1
        HStack(spacing:ui(4)) {
            Button { if live { toggle(g,listed) } } label: {
                WorkloadRow(group:ended?.group ?? g, history:m.session.history,
                            finished:!live, elapsed:ended?.elapsed, compact:m.viewSize == 0, narrow:narrow,
                            labelWidth:labelWidth, solo:r.pool.solo)
                    .frame(maxHeight:.infinity).contentShape(Rectangle())
            }
            .accessibilityHint(!live ? "" : open ? (one ? "Hides its run's details" : "Hides its runs")
                                                 : (one ? "Shows its run's details" : "Shows its runs"))
            .accessibilityAction(named:"Show Details") { if details { m.details = g.id } }
            if details {
                InfoButton(m:m,group:g,hovering:hovered == g.id).frame(width:infoWidth)
            } else {
                Color.clear.frame(width:infoWidth).accessibilityHidden(true)
            }
            chevron(live ? open : nil) { toggle(g,listed) }
        }
        .padding(.horizontal,ui(13)).frame(height:m.row+41)
        .onHover { inside in
            if inside { hovered = g.id } else if hovered == g.id { hovered = nil }
        }
        .contextMenu {
            if details {
                Button("Show Details") { m.details = g.id }
                Button(open ? (one ? "Hide Run Details" : "Hide Runs") : (one ? "Show Run Details" : "Show Runs")) { m.toggle(g.id) }
                Divider()
                Button("Open All Jobs") { for row in listed where row.other != true { m.setOpen(row.id,true) } }
                Button("Close All Jobs") { for row in listed { m.setOpen(row.id,false) } }
            }
        }
        .modifier(FinishedFade(time:ended?.time))
        .help(g.holds.keys.sorted().map { "\(waitWords($0)) · \((g.holds[$0] ?? 0).formatted())" }.joined(separator:"\n"))
    }

    /// Below an open job: its one run's details, or its run rows.
    @ViewBuilder private func openJob(_ g: Group, narrow: Bool, labelWidth: CGFloat) -> some View {
        if g.jobs <= 1 || g.other == true {
            JobDetails(m:m,group:g).padding(.leading,ui(55)).padding(.trailing,ui(26)).padding(.bottom,ui(14)).id("open:" + g.id)
        } else {
            let local = m.endpoint.remote ? [] : (m.session.detail?.members(of:g) ?? [])
            let list = RunList(feed:g.members,local:local,omitted:g.progress?.omitted_jobs ?? 0,
                               limit:m.runLimits[g.id] ?? RunList.page)
            VStack(spacing:ui(0)) {
                Ink.line.opacity(0.5).frame(height:ui(1)).padding(.leading,ui(55)).padding(.trailing,ui(13))
                ForEach(list.shown) { run in
                    let open = m.isRunOpen(run.id)
                    HStack(spacing:ui(4)) {
                        Button { m.toggleRun(run.id) } label: {
                            WorkloadRow(group:run, history:m.session.history, finished:false,
                                        compact:m.viewSize == 0, narrow:narrow,
                                        labelWidth:labelWidth, solo:r.pool.solo)
                                .frame(maxHeight:.infinity).contentShape(Rectangle())
                        }
                        .accessibilityHint(open ? "Hides the run's details" : "Shows the run's details")
                        Color.clear.frame(width:infoWidth).accessibilityHidden(true)
                        chevron(open) { m.toggleRun(run.id) }
                    }.padding(.leading,ui(55)).padding(.trailing,ui(13)).frame(height:m.row+33)
                    if open {
                        JobDetails(m:m,group:run,job:g).padding(.leading,ui(84)).padding(.trailing,ui(26)).padding(.bottom,ui(12)).id("open:" + run.id)
                    }
                    // The job's own line follows the last run.
                    if run.id != list.shown.last?.id || list.more > 0 || list.unlisted > 0 {
                        Ink.line.opacity(0.5).frame(height:ui(1)).padding(.leading,ui(55)).padding(.trailing,ui(13))
                    }
                }
                if list.shown.isEmpty {
                    Text(m.session.supportsDetail || !m.endpoint.remote ? "Listing its runs…" : "This host's Ripsaw doesn't list a job's runs")
                        .foregroundStyle(Ink.muted).font(.system(size:ui(12)))
                        .frame(maxWidth:.infinity,alignment:.leading).padding(.leading,ui(55)).frame(height:ui(26))
                }
                if list.more > 0 || list.unlisted > 0 {
                    HStack(spacing:ui(12)) {
                        if list.more > 0 {
                            Button("Show \(list.next.formatted()) more") {
                                m.runLimits[g.id] = list.shown.count + list.next
                            }.foregroundStyle(Ink.link).fontWeight(.semibold)
                            .accessibilityHint("Lists more of this job's runs")
                        }
                        if list.unlisted > 0 {
                            Text("and " + taskCount(list.unlisted,"more run")).foregroundStyle(Ink.muted)
                                .help("The feed lists up to 40 runs per job. Local status lists all of them on this Mac only.")
                        }
                    }.font(.system(size:ui(12)))
                    .frame(maxWidth:.infinity,alignment:.leading).padding(.leading,ui(55)).frame(height:ui(28))
                }
            }
        }
    }

}

/// ⓘ at a job row's right end: shown on hover, while its popover is up, and
/// always when VoiceOver is on (the row also carries a "Show Details" action).
private struct InfoButton: View {
    @Bindable var m: Monitor
    let group: Group
    let hovering: Bool
    @Environment(\.accessibilityVoiceOverEnabled) private var voiceOver

    var body: some View {
        let showing = m.details == group.id
        Button { m.details = showing ? nil : group.id } label: {
            Image(systemName:showing ? "info.circle.fill" : "info.circle").font(.system(size:ui(15)))
                .foregroundStyle(showing ? Ink.link : Ink.muted)
                .frame(width:ui(26),height:ui(28)).contentShape(Rectangle())
        }
        .opacity(hovering || showing || voiceOver ? 1 : 0)
        .help("Details for \(group.label)")
        .accessibilityLabel("Details for \(group.label)")
        .popover(isPresented:Binding(get:{ m.details == group.id },
                                     set:{ if !$0 && m.details == group.id { m.details = nil } }),arrowEdge:.trailing) {
            JobPopover(m:m,id:group.id,fallback:group).modifier(KeyboardFocusRings())
        }
    }
}

private struct FinishedFade: ViewModifier {
    let time: TimeInterval?
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    func body(content: Content) -> some View {
        if let time, !reduceMotion {
            // On the charts' ticks: each frame redraws the whole window, and a
            // busy host always has a row fading.
            TimelineView(Ticks(interval:1.0/10,paused:!Presence.shared.visible)) { _ in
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
    /// A finished row's time, as it ended.
    var elapsed: String?
    let compact: Bool
    let narrow: Bool
    /// The name column, icon included. Run rows start under the job name:
    /// 42 points in, past the 32-point icon and its 10-point gap.
    let labelWidth: CGFloat
    /// The pool's solo run; its row carries a lock.
    let solo: Solo?
    private var color: Color { workloadColor(group.band) }

    private var member: Bool { group.member == true }

    // A job row names its run only when it has one.
    private var soloJob: Solo? {
        guard let s = solo, !finished, s.id == group.progress?.job_id, member || group.jobs == 1 else { return nil }
        return s
    }

    private func soloMark(_ s: Solo) -> some View {
        Image(systemName:s.exclusive ? "lock.fill" : "clock")
            .foregroundStyle(s.exclusive ? Ink.bad : Ink.warn)
            .help(s.exclusive ? "Runs alone: other runs start again when it ends" : s.state == "interlude" ? "Runs alone after the interlude" : "Runs alone next")
            .accessibilityLabel(s.title)
    }

    // The run, or how many runs the job has where the counts don't say it.
    private var subtitle: String {
        if member { return "" }
        if group.jobs != 1 || group.progress?.job_id == nil { return group.runCount ?? "" }
        return runTitle
    }

    /// "Run 2621326", followed by its run --name when it has one.
    private var runTitle: String {
        let run = "Run " + String(group.progress?.job_id ?? 0)
        guard let name = group.progress?.name, !name.isEmpty else { return run }
        return run + " · " + name
    }

    var body: some View {
        HStack(spacing:narrow ? ui(12) : ui(20)) {
            HStack(spacing:ui(10)) {
                if !member {
                    Image(systemName:finished && group.tasks.failed == 0 ? "checkmark" : "terminal")
                        .font(.system(size:ui(14),weight:.semibold)).foregroundStyle(workloadInk(group.band))
                        .frame(width:ui(32),height:ui(32)).background(color.opacity(0.12),in:RoundedRectangle(cornerRadius:ui(9)))
                }
                VStack(alignment:.leading,spacing:ui(5)) {
                    // The solo mark follows the name, so every run name starts in one column.
                    HStack(spacing:ui(6)) {
                        Text(member ? runTitle : group.label)
                            .truncationMode(.tail).help(member ? group.progress?.name ?? "" : group.label)
                        if member, let s = soloJob { soloMark(s) }
                    }.font(.system(size:compact ? 13 : member ? 14 : 15,weight:.semibold))
                    if !subtitle.isEmpty {
                        HStack(spacing:ui(5)) {
                            Text(subtitle).foregroundStyle(Ink.muted)
                            if !member, let s = soloJob { soloMark(s) }
                        }
                    }
                }
            }.frame(width:labelWidth - (member ? ui(42) : 0),alignment:.leading).clipped()
            RowProgress(tasks:group.tasks,
                        timing:finished ? elapsed.map { RowTiming(facts:[$0]) } : history.timing(for:group),
                        compact:compact,narrow:narrow).equatable()
            if !finished {
                VStack(alignment:.trailing,spacing:ui(5)) {
                    // The feed has no per-run CPU; the job row above carries it.
                    let cpus = history.steadyCPUs(group)
                    if !member {
                        let estimated = history.cpusEstimated(group)
                        Text((estimated ? "~" : "") + decimal(cpus) + " CPUs").fontWeight(.semibold)
                            .help(estimated ? "The last full reading. A task that just started isn't measured yet." : "")
                    }
                    if let each = group.each(cpus) { Text(each).foregroundStyle(Ink.muted) }
                }.frame(width:ui(110),alignment:.trailing)
            } else {
                // Every task ran, but no green check beside failures.
                SwiftUI.Group {
                    if group.tasks.failed > 0 { Text("Finished").foregroundStyle(Ink.muted) }
                    else { Label("Finished",systemImage:"checkmark.circle.fill").foregroundStyle(Ink.good) }
                }.frame(width:ui(110),alignment:.trailing)
            }
        }.lineLimit(1)
    }
}

/// How far along: the counts with the percentage at the bar's end, the
/// bar, then the times. Without a total there is no bar and no percentage.
///
/// Equatable, because a row's progress changes far less often than its CPUs.
private struct RowProgress: View, Equatable {
    let tasks: TaskCounts
    let timing: RowTiming?
    let compact: Bool
    let narrow: Bool
    /// `ui()` reads a static, so a new size must make this differ.
    var scale = UI.scale

    nonisolated static func == (a: Self, b: Self) -> Bool {
        a.tasks == b.tasks && a.timing == b.timing && a.compact == b.compact && a.narrow == b.narrow && a.scale == b.scale
    }

    var body: some View {
        VStack(alignment:.leading,spacing:tasks.total == nil ? ui(5) : compact ? ui(4) : ui(6)) {
            HStack(spacing:ui(8)) {
                // Whatever does not fit goes whole, so every row keeps one text size.
                let size = narrow ? ui(12) : ui(13)
                let choices: [Set<TaskCounts.Part>] = [[],[.waiting],[.waiting,.toCome],[.waiting,.toCome,.running]]
                FittingLine(widths:choices.map { dropped in
                    TextWidth.of(tasks.lead + (tasks.failures.map { " " + $0 } ?? ""),size,.semibold)
                        + TextWidth.of(tasks.rest(without:dropped).map { " · " + $0.text }.joined(),size)
                }) { counts(tasks,without:choices[$0]) }
                if let percent = tasks.percent {
                    Text("\(percent)%").fontWeight(.semibold).fixedSize().frame(minWidth:ui(38),alignment:.trailing)
                }
            }.font(.system(size:narrow ? ui(12) : ui(13)))
            if tasks.total != nil { progressBar(tasks) }
            if let timing {
                HStack(spacing:ui(8)) {
                    let texts = timing.facts.indices.reversed().map { timing.facts.prefix($0 + 1).joined(separator:" · ") }
                    FittingLine(widths:texts.map { TextWidth.of($0,narrow ? ui(11) : ui(12)) }) { i in
                        Text(texts.isEmpty ? "" : texts[i])
                    }.foregroundStyle(timing.held ? Ink.warn : Ink.muted)
                    if let left = timing.left { Text(left).foregroundStyle(Ink.muted).fixedSize() }
                }.font(.system(size:narrow ? ui(11) : ui(12)))
            }
        }.monospacedDigit().frame(maxWidth:.infinity,alignment:.leading)
    }

    private func counts(_ tasks: TaskCounts, without dropped: Set<TaskCounts.Part> = []) -> some View {
        HStack(spacing:ui(0)) {
            Text(tasks.lead).fontWeight(.semibold).fixedSize()
            if let failures = tasks.failures {
                Text(" " + failures).fontWeight(.semibold).foregroundStyle(Ink.bad).fixedSize()
            }
            ForEach(tasks.rest(without:dropped),id:\.part) { item in
                Text(" · " + item.text).foregroundStyle(item.part == .cancelled ? Ink.warn : Ink.muted)
            }
        }
    }

    private func part(_ color: Color,_ width: CGFloat, gap: CGFloat) -> some View {
        color.frame(width:width).overlay(alignment:.trailing) { Ink.paper.frame(width:min(gap,width)) }
    }

    private func progressBar(_ tasks: TaskCounts) -> some View {
        GeometryReader { geo in
            let bar = tasks.lengths(geo.size.width,least:ui(5))
            // A thin break between the colors, wider before running, so that
            // what is done visibly ends there.
            let last = tasks.running > 0 ? ui(2) : tasks.complete ? 0 : ui(1)
            HStack(spacing:ui(0)) {
                part(Progress.done,bar.done,gap:tasks.failed > 0 ? ui(1) : last)
                part(Progress.failed,bar.failed,gap:last)
                part(Progress.running,bar.running,gap:tasks.done + tasks.running == tasks.total ? 0 : ui(1))
            }
            .frame(maxWidth:.infinity,alignment:.leading)
            .background(themed("RSEdge").opacity(0.5))
            .clipShape(Capsule())
        }
        .frame(height:compact ? ui(6) : ui(8))
        .help("The full width is every task: green done, red failed, yellow running, gray not started. The percentage counts green and red.")
        .accessibilityElement(children:.ignore)
        .accessibilityLabel("Tasks done")
        .accessibilityValue(tasks.lead + (tasks.failures.map { " " + $0 } ?? ""))
    }
}

/// One line of text in the first of several wordings that fits, or the last.
/// ViewThatFits builds and lays out every wording of every row, which took
/// half the time of a redraw. This compares measured widths and builds one.
private struct FittingLine<Content: View>: View {
    let widths: [CGFloat]
    @ViewBuilder let content: (Int) -> Content
    var body: some View {
        // The blank gives the line its height; the reader fills the width left.
        Text(" ").frame(maxWidth:.infinity).accessibilityHidden(true).overlay {
            GeometryReader { geo in
                content(widths.firstIndex { $0 <= geo.size.width } ?? max(0,widths.count-1))
                    .frame(width:geo.size.width,alignment:.leading)
            }
        }
    }
}

/// Widths of text in the system font with equal-width digits, as the window
/// draws it. Counts and times change only their digits, so most are known.
@MainActor private enum TextWidth {
    private struct Key: Hashable { let text: String; let size: CGFloat; let weight: NSFont.Weight }
    private static var known: [Key:CGFloat] = [:]

    static func of(_ text: String,_ size: CGFloat,_ weight: NSFont.Weight = .regular) -> CGFloat {
        guard !text.isEmpty else { return 0 }
        let key = Key(text:String(text.map { $0.isASCII && $0.isNumber ? "0" : $0 }),size:size,weight:weight)
        if let width = known[key] { return width }
        if known.count > 2000 { known.removeAll() }
        let font = NSFont.monospacedDigitSystemFont(ofSize:size,weight:weight)
        // Text rounds each piece up to a pixel. A point covers them all.
        let width = ceil((key.text as NSString).size(withAttributes:[.font:font]).width) + 1
        known[key] = width
        return width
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
                        memorySection
                        io(false)
                        io(true)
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
                    Text("Solo run \(String(s.id))").foregroundStyle(Ink.muted)
                }
            }.frame(height:ui(48)).padding(.vertical,ui(23))
            HStack(alignment:.top,spacing:ui(11)) {
                Image(systemName:"lock").foregroundStyle(Ink.bad)
                VStack(alignment:.leading,spacing:ui(6)) {
                    Text(r.pool.queued > 0 ? "Other runs are waiting" : "Exclusive access").foregroundStyle(Ink.bad).bold()
                    Text("Only this run starts tasks until its last task ends. Other programs can still use the CPU.").lineSpacing(3).fixedSize(horizontal:false,vertical:true)
                }
            }.padding(ui(15)).frame(maxWidth:.infinity,minHeight:ui(105),alignment:.leading).background(themed("RSBadbg"),in:RoundedRectangle(cornerRadius:ui(12)))
            rule.padding(.vertical,ui(15))
            Pair("Solo run",String(s.id)).frame(height:ui(30))
            Pair("Job",s.label).frame(height:ui(30))
            if let timer = m.session.history.soloTimer {
                Pair(timer.origin == .exclusive ? "Exclusive time" : "Solo run time",timer.clock(at:r.stamp)).frame(height:ui(30))
            } else { Pair("Exclusive time","Unknown").frame(height:ui(30)) }
            Pair("Free",balance(shownAvailable(m.session.history,r))).frame(height:ui(30))
            rule.padding(.top,ui(15)).padding(.bottom,ui(23))
            Text("What happens next?").font(.system(size:ui(14),weight:.semibold)).padding(.bottom,ui(12))
            Text("Other runs resume when it ends. Runs that waited get a turn, and other work an interlude, before the next solo run. Other limits still apply.")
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
                // to measure makes Jobs a lower bound, marked with "~": every job
                // still counts what its measured tasks use (CPUNow.make).
                let now = CPUNow.make(m.session.history,r)
                let estimated = now?.estimated ?? false
                let exact = !estimated && r.system.alignedCPU == true
                let cpus = Double(h.cpus)
                let idle = now?.idle ?? (min(cpus,max(0,steady { $0.system.host?.idle } ?? h.idle)) * 10).rounded() / 10
                let ripsaw = now?.jobs
                let other = now?.other ?? max(0,cpus - idle)
                // Retarget only the fills on each live tick. The figures stay exact,
                // and a new host or stream starts at its own measured load.
                let continuous = !m.session.stale && !m.session.history.breaks.contains(r.seq)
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
                    key(0,"Jobs",ripsaw.map { (estimated ? "~" : "") + decimal($0) } ?? "—",
                        valueTemplate:"~" + capacity)
                        .help(exact ? "CPU used by the tasks of jobs Ripsaw runs" : ripsaw == nil ? "Jobs' tasks are not measured yet" : estimated ? "At least this: CPU used by jobs' measured tasks. Tasks too new to measure are not counted yet." : "CPU used by the tasks of jobs Ripsaw runs, from Ripsaw's own sample")
                    Spacer()
                    key(1,"Other",ripsaw == nil ? decimal(cpus - idle) : decimal(other),valueTemplate:capacity)
                        .help(ripsaw == nil ? "CPU in use on this host" : "CPU used by programs outside Ripsaw")
                    Spacer()
                    key(nil,"Idle",decimal(idle),valueTemplate:capacity)
                        .help("Unused CPU. Jobs + Other + Idle = \(h.cpus) CPUs")
                }.frame(height:ui(18)).padding(.top,ui(10))
                if let load = r.system.cpu_load { loadAverage(load,cpus:h.cpus) }
            } else { Text("Host CPU unavailable").foregroundStyle(Ink.muted) }
        }.frame(height:ui(r.system.host != nil && r.system.cpu_load != nil ? 188 : 136)).offset(y:-5)
        rule
    }

    /// The order of `uptime` and `htop`: 1 minute large, then 5 and 15.
    private func loadAverage(_ load:[Double],cpus:Int) -> some View {
        VStack(spacing:ui(3)) {
            averageRow(nil,["1 min","5 min","15 min"].map { Text($0).font(.system(size:ui(10))).foregroundStyle(Ink.muted) })
            averageRow("Load",load.indices.map { i in
                averageText(load[i].formatted(.number.precision(.fractionLength(1)).grouping(.never)),large:i == 0,color:Ink.main)
            })
        }
        .frame(height:ui(44)).padding(.top,ui(8))
        .help("System load, as in uptime and htop: threads running or waiting for a CPU, averaged over the last 1, 5, and 15 minutes. About \(cpus) keeps every CPU busy. Far more means a long line." + (r.system.disk_stall != nil ? " Linux also counts threads waiting for a disk." : ""))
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
                    .overlay(alignment:.trailing) { Text(value).fixedSize() }
                    .fontWeight(.semibold).monospacedDigit()
            } else {
                Text(value).fontWeight(.semibold).monospacedDigit().fixedSize()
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
            + CGFloat(r.system.disk_low?.count ?? 0) * 18
    }

    /// Filesystems below the host's warning level, in the warning color.
    /// Ripsaw only warns: nothing is held for it.
    @ViewBuilder private var diskLow: some View {
        ForEach(r.system.disk_low ?? [],id:\.mount) { low in
            Text(low.text)
                .font(.system(size:ui(11))).foregroundStyle(Ink.warn).monospacedDigit().lineLimit(1).truncationMode(.middle)
                .padding(.top,ui(4))
                .help("Less free space than the warning level" + (low.threshold_bytes.map { " (\(sizeText($0)): the host's disk reserve, or 5 GB with the default)" } ?? "") + ". Free some before commands start failing. Ripsaw holds nothing for it.")
        }
    }

    // Like `uptime`: the latest 10 seconds large, then 1 and 5 minutes.
    @ViewBuilder private var diskLoad: some View {
        if let load = loadValues {
            VStack(spacing:ui(3)) {
                averageRow(nil,["now","1 min","5 min"].map { Text($0).font(.system(size:ui(10))).foregroundStyle(Ink.muted) })
                averageRow("Queue",load.indices.map { i in
                    averageText(load[i].formatted(.number.precision(.fractionLength(1))),large:i == 0,color:Ink.main)
                }).help("Average disk requests in progress or waiting: over the last 10 seconds, 1 minute and 5 minutes.")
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

    private var memoryHeader: some View {
        HStack {
            title("Memory","memorychip")
            Spacer()
            let memory = memoryState
            Dot(memory.color)
            Text(memory.text).fontWeight(.semibold).foregroundStyle(memory.color)
        }
        .help(memoryHeaderHelp)
    }

    private var memoryHeaderHelp: String {
        let cause: String = r.system.memory_cause.map { " (\($0))" } ?? ""
        let held: String = r.system.memory_guard == true ? ". Ripsaw holds new tasks until it eases." : "."
        return "Memory pressure reading: \(r.system.memory_state)\(cause)\(held)"
    }

    /// Jobs, other programs and free memory, adding up to physical memory,
    /// and free memory over the chart's window. A pool before v0.5.2 sends
    /// no host memory: then only the pressure state shows, as before.
    @ViewBuilder var memorySection: some View {
        let now = MemoryNow.make(m.session.history,r)
        if now == nil && !m.session.supportsMemory {
            memoryHeader.frame(height:ui(58))
            rule
        } else {
            VStack(alignment:.leading,spacing:ui(0)) {
                memoryHeader.frame(height:ui(24)).padding(.top,ui(17))
                if let now { memoryBar(now) }
                if let turn = r.system.memory_turn { memoryTurnLine(turn) }
                Plot(history:m.session.history,mode:.memory,host:m.endpoint.name,timeScale:m.timeScale).frame(height:ui(57))
                    .overlay {
                        if now == nil {
                            Text(m.session.stale ? "Last known memory" : "Waiting for measurements…")
                                .font(.caption).foregroundStyle(Ink.muted).padding(ui(4)).background(Ink.panel)
                        }
                    }
                    .padding(.horizontal,ui(6)).padding(.vertical,ui(5))
                    .background(Ink.paper,in:RoundedRectangle(cornerRadius:ui(6)))
                    .overlay(RoundedRectangle(cornerRadius:ui(6)).strokeBorder(Ink.line,lineWidth:1))
                    .padding(.top,ui(9))
                    .help("Free memory over time: what new work can use, on a scale of the host's physical memory.")
                Spacer(minLength:0)
            }.frame(minHeight:ui(165),alignment:.top).padding(.bottom,ui(10))
            rule
        }
    }

    /// The memory bar, its legend and the set-aside line.
    @ViewBuilder func memoryBar(_ now: MemoryNow) -> some View {
        let others = (now.jobsKnown ? "Other programs and the system use " : "In use, jobs included: ") + sizeText(UInt64(now.other))
        GeometryReader { geo in
            let w = geo.size.width
            HStack(spacing:ui(0)) {
                themed("RSP0").frame(width:w*now.jobs/now.total)
                Ink.panel.frame(width:now.jobs > 0 ? ui(2) : 0)
                themed("RSP1").frame(width:max(0,w*now.other/now.total - (now.jobs > 0 ? ui(2) : 0)))
                themed("RSEdge")
            }.clipShape(Capsule())
        }
        .frame(height:ui(11)).padding(.top,ui(10))
        .help(others)
        .accessibilityElement().accessibilityLabel("Memory: jobs \(sizeText(UInt64(now.jobs))), other programs \(sizeText(UInt64(now.other))), free \(sizeText(UInt64(now.free)))")
        HStack(spacing:ui(0)) {
            key(0,"Jobs",sizeText(UInt64(now.jobs)))
                .help("Memory used by the tasks of jobs Ripsaw runs")
            Spacer()
            key(nil,"Free",sizeText(UInt64(now.free)))
                .help("Memory new work can use. \(others). Total \(sizeText(UInt64(now.total)))")
        }.frame(height:ui(18)).padding(.top,ui(10))
        if now.short > 0 {
            Text("\(sizeText(UInt64(now.reserved))) set aside (more than free)")
                .font(.system(size:ui(11))).foregroundStyle(Ink.warn).monospacedDigit().padding(.top,ui(4))
                .help("Running tasks may still grow by more than the host has free. New work with a memory need waits.")
        } else if now.reserved > 0 {
            Text("\(sizeText(UInt64(now.reserved))) of free set aside for running tasks to grow into")
                .font(.system(size:ui(11))).foregroundStyle(Ink.muted).monospacedDigit().padding(.top,ui(4))
                .help("Tasks with a memory need may still grow into this. New work with a need waits for the rest.")
        }
    }

    /// The run at the front of the memory turn, while one waits.
    @ViewBuilder func memoryTurnLine(_ turn: MemoryTurn) -> some View {
        Text(turn.text)
            .font(.system(size:ui(11))).foregroundStyle(Ink.warn).monospacedDigit().lineLimit(1).truncationMode(.middle)
            .padding(.top,ui(4))
            .help(memoryTurnHelp(turn))
    }

    private func memoryTurnHelp(_ turn: MemoryTurn) -> String {
        let name: String = turn.name.map { " (\($0))" } ?? ""
        let fits: String = turn.fits_bytes.map { " \(sizeText($0)) fits now." } ?? ""
        return "Run \(turn.run)\(name) is first in line for memory; runs with a memory need wait behind it.\(fits)"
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
            // Whatever the pool reports of rates: an older remote observer
            // without them still sends the warning.
            if !network { diskLow }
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
        // Network is the last section, so nothing follows to divide it from.
        if !network { rule }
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
