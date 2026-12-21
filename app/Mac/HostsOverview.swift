import SwiftUI

/// The header button beside the host picker. ⌘A (View → Overview) toggles
/// the popover: one hand reaches it with ⌘1–⌘9. In a text field ⌘A stays
/// Select All.
struct HostsOverviewButton: View {
    @Bindable var m: Monitor
    var narrow = false
    @State private var open = false
    @State private var monitor: Any?
    @State private var window: NSWindow?
    @Environment(\.colorScheme) private var scheme
    @Environment(\.colorSchemeContrast) private var contrast

    var body: some View {
        Button { open.toggle() } label: { label }
            .help("Overview of all hosts  ⌘A")
            .accessibilityLabel("Overview of all hosts")
            .popover(isPresented:$open,arrowEdge:.bottom) {
                HostsOverview(m:m) { open = false }
            }
            .onReceive(NotificationCenter.default.publisher(for:.toggleOverview)) { _ in open.toggle() }
            .onAppear {
                openAtLaunch()
                // Ahead of the menu, so Edit → Select All keeps ⌘A only while typing.
                monitor = monitor ?? NSEvent.addLocalMonitorForEvents(matching:.keyDown) { event in
                    let key = NSApp.keyWindow
                    guard event.modifierFlags.intersection(.deviceIndependentFlagsMask) == .command,
                          event.charactersIgnoringModifiers == "a", !editing(key?.firstResponder),
                          open || (key != nil && key === window), m.sheet == nil else { return event }
                    open.toggle()
                    return nil
                }
            }
            .onDisappear {
                if let monitor { NSEvent.removeMonitor(monitor) }
                monitor = nil
            }
            .background(WindowReader { window = $0 })
            .onChange(of:open) { if !open { openAtLaunch() } }
    }

    private var label: some View {
        HStack(spacing:ui(7)) {
            // Icon only: the tooltip names it, and the name crowded the header.
            Image(systemName:"square.grid.2x2").font(.system(size:ui(14),weight:.medium))
        }
        .foregroundStyle(open ? Ink.main : Ink.muted)
        .frame(width:ui(38),height:ui(38))
        .background {
            Capsule().fill(scheme == .dark ? Color.white.opacity(open ? 0.14 : 0.075) : Color(red:0.876,green:0.9,blue:0.93).opacity(open ? 1 : 0.85))
                .overlay { Capsule().strokeBorder(contrast == .increased ? Ink.muted : themed("RSEdge").opacity(0.9)) }
        }
        .contentShape(Capsule())
    }

    // Design checks keep the popover up: a transient popover closes when
    // the app launched for a screenshot is not frontmost.
    private func openAtLaunch() {
        #if DEBUG
        guard m.overviewAtLaunch, m.previewing else { return }
        DispatchQueue.main.asyncAfter(deadline:.now()+0.6) {
            NSApp.activate(ignoringOtherApps:true)
            open = true
        }
        #endif
    }
}

/// A text view, or a SwiftUI field that takes keys itself, is being edited.
private func editing(_ responder: NSResponder?) -> Bool {
    responder is NSText || (responder as? NSTextField)?.isEditable == true
}

/// Reports the window a view sits in.
private struct WindowReader: NSViewRepresentable {
    let found: (NSWindow?) -> Void
    func makeNSView(context:Context) -> NSView { Probe(found:found) }
    func updateNSView(_ view:NSView,context:Context) {}
    private final class Probe: NSView {
        let found: (NSWindow?) -> Void
        init(found: @escaping (NSWindow?) -> Void) { self.found = found; super.init(frame:.zero) }
        required init?(coder: NSCoder) { nil }
        override func viewDidMoveToWindow() { found(window) }
    }
}

/// One card per host from the target list, in picker order. Never sorted by load.
struct HostsOverview: View {
    @Bindable var m: Monitor
    var close: () -> Void
    @FocusState private var focus: String?

    var body: some View {
        TimelineView(.periodic(from:.now,by:1)) { context in
            content(m.hostCards(now:context.date))
        }
        .preferredColorScheme(m.appearance == "Dark" ? .dark : m.appearance == "Light" ? .light : nil)
        .presentationBackground(.regularMaterial)
        .modifier(KeyboardFocusRings())
    }

    private func content(_ cards: [HostCard]) -> some View {
        VStack(alignment:.leading,spacing:ui(12)) {
            title(FleetTotal(cards))
            grid(cards)
            if FleetLayout.hidden(cards.count) > 0 { overflow(cards.count) }
            footer(cards.count)
        }
        .padding(FleetLayout.padding)
        .frame(width:FleetLayout.width(cards.count))
        .foregroundStyle(Ink.main).monospacedDigit()
        .onMoveCommand { move($0,in:cards) }
    }

    private func title(_ total: FleetTotal) -> some View {
        HStack(alignment:.firstTextBaseline) {
            Text("All hosts").font(.system(size:ui(15),weight:.semibold))
            Spacer()
            totalText(total).font(.system(size:ui(12)))
        }
    }

    private func totalText(_ total: FleetTotal) -> Text {
        let cpus = Text(taskCount(total.cpus,"CPU")).foregroundColor(Ink.muted)
        guard let free = total.free else { return cpus }
        let tone: Color = free >= 1 ? Ink.good : free >= 0 ? Ink.warn : Ink.bad
        return cpus + Text(" · ").foregroundColor(Ink.muted) + Text(available(free)).fontWeight(.semibold).foregroundColor(tone)
    }

    private func grid(_ cards: [HostCard]) -> some View {
        VStack(alignment:.leading,spacing:FleetLayout.gap) {
            ForEach(FleetLayout.rows(cards.count),id:\.self) { row in
                HStack(alignment:.top,spacing:FleetLayout.gap) {
                    ForEach(row,id:\.self) { i in card(cards[i],target:m.targets[i]) }
                }.fixedSize(horizontal:false,vertical:true)
            }
        }
    }

    private func card(_ c: HostCard, target: SystemTarget) -> some View {
        HostCardView(card:c,network:m.network,
                     select:{ select(target) },
                     reconnect:{ m.reconnect(target) },
                     resume:{ m.setPaused(false,for:target) })
            .focusable()
            .focused($focus,equals:c.id)
            .onKeyPress(.return) { select(target); return .handled }
    }

    private func overflow(_ count: Int) -> some View {
        Label("Showing \(FleetLayout.shown) of \(count) hosts. This many hosts needs a window: use the Target menu for the rest.",
              systemImage:"rectangle.stack")
            .font(.system(size:ui(11))).foregroundStyle(Ink.muted)
    }

    private func footer(_ count: Int) -> some View {
        HStack(spacing:ui(12)) {
            Text("Charts show the last 15 minutes")
            Spacer(minLength:8)
            Text(count > 1 ? "Click a host to view it · ⌘1–⌘\(min(9,count))" : "Click to view it · ⌘1")
        }.font(.system(size:ui(11))).foregroundStyle(Ink.muted).lineLimit(1)
    }


    private func select(_ target: SystemTarget) {
        m.switchTo(target)
        close()
    }

    private func move(_ direction: MoveCommandDirection, in cards: [HostCard]) {
        let ids = Array(cards.prefix(FleetLayout.shown).map(\.id))
        guard !ids.isEmpty else { return }
        let columns = FleetLayout.columns(cards.count)
        let now = focus.flatMap { ids.firstIndex(of:$0) } ?? -1
        var next = now
        switch direction {
        case .left: next = now - 1
        case .right: next = now + 1
        case .up: next = now - columns
        case .down: next = now < 0 ? 0 : now + columns
        @unknown default: return
        }
        focus = ids[max(0,min(ids.count-1,next))]
    }
}

/// One host. The whole card is the button; only Reconnect and Resume sit inside.
struct HostCardView: View {
    let card: HostCard
    var network: Bool
    var select: () -> Void
    var reconnect: () -> Void
    var resume: () -> Void
    @State private var hovering = false
    @Environment(\.colorScheme) private var scheme
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        accessible(framed)
    }

    private var framed: some View {
        VStack(alignment:.leading,spacing:ui(0)) {
            header.frame(height:ui(20)).padding(.bottom,ui(10))
            phaseBody
        }
        .padding(.horizontal,ui(14)).padding(.vertical,ui(12))
        .frame(width:FleetLayout.card,alignment:.topLeading)
        .frame(minHeight:ui(network ? 322 : 299),maxHeight:.infinity,alignment:.top)
        .background(Ink.paper,in:RoundedRectangle(cornerRadius:ui(12)))
        .overlay(edge)
        .shadow(color:.black.opacity(hovering ? 0.12 : 0.05),radius:hovering ? 8 : 2,y:hovering ? 4 : 1)
    }

    private func accessible<V: View>(_ content: V) -> some View {
        content
            .contentShape(RoundedRectangle(cornerRadius:ui(12)))
            .onTapGesture(perform:select)
            .onHover { hovering = $0 }
            .help(card.detail)
            .accessibilityElement(children:.ignore)
            .accessibilityLabel(card.accessibility)
            .accessibilityHint("Shows " + card.name)
            .accessibilityAddTraits(.isButton)
            .accessibilityAction(.default,select)
    }

    private var edge: some View {
        RoundedRectangle(cornerRadius:ui(12))
            .strokeBorder(card.viewing ? Ink.link : hovering ? Ink.muted.opacity(0.55) : Ink.line,lineWidth:card.viewing ? 2 : 1)
    }

    private var header: some View {
        HStack(spacing:ui(5)) {
            Image(systemName:card.local ? "desktopcomputer" : "server.rack")
                .font(.system(size:ui(13))).foregroundStyle(Ink.muted).frame(width:ui(17))
            Text(card.name).font(.system(size:ui(15),weight:.semibold)).lineLimit(1)
            // With a solo pill the accent edge alone marks the viewed host.
            if card.viewing && card.solo == nil {
                Image(systemName:"checkmark").font(.system(size:ui(12),weight:.bold)).foregroundStyle(Ink.link)
                    .accessibilityHidden(true)
            }
            soloPill
            Spacer(minLength:4)
            headerSide
        }
    }

    /// The main panel's corner figure: spare CPUs, green, amber or red.
    @ViewBuilder private var headerSide: some View {
        if case .stale(let seconds) = card.phase {
            Text("Last known · " + ago(seconds)).font(.system(size:ui(11),weight:.medium)).foregroundStyle(Ink.warn).lineLimit(1)
        } else if card.cpu != nil, let free = card.free {
            // Beside a solo pill the word drops before the number is cut.
            ViewThatFits(in:.horizontal) {
                Text(card.budgetLimited ? "\(balance(free)) of \(card.budget ?? 0) free" : available(free))
                Text(balance(free))
            }
            .font(.system(size:ui(13),weight:.semibold)).monospacedDigit()
            .foregroundStyle(tone(card.freeTone)).lineLimit(1)
            .contentTransition(.numericText()).animation(motion,value:free)
            .help(available(free))
        } else {
            Text(card.cpuText).font(.system(size:ui(12))).foregroundStyle(Ink.muted).lineLimit(1).fixedSize()
        }
    }

    @ViewBuilder private var soloPill: some View {
        switch card.solo {
        case .exclusive(let label)?:
            pill("lock.fill","Exclusive",white:true).background(Ink.red,in:Capsule()).help("Exclusive solo run: " + label)
        case .next(let label)?:
            pill("clock","Solo next",white:false).background(themed("RSWarnbg"),in:Capsule()).help("A solo run comes next: " + label)
        case nil:
            EmptyView()
        }
    }

    private func pill(_ icon: String,_ text: String, white: Bool) -> some View {
        HStack(spacing:ui(3)) { Image(systemName:icon); Text(text) }
            .font(.system(size:ui(10),weight:.semibold)).lineLimit(1).fixedSize()
            .foregroundStyle(white ? Color.white : Ink.main)
            .padding(.horizontal,ui(6)).frame(height:ui(18))
    }

    @ViewBuilder private var phaseBody: some View {
        switch card.phase {
        case .live, .stale: live
        case .connecting: connecting
        case let .offline(reason,seen): offline(reason:reason,seen:seen)
        case .idle: idle
        case .paused: paused
        }
    }

    // MARK: Live

    private var live: some View {
        VStack(alignment:.leading,spacing:ui(0)) {
            hero.frame(height:ui(38))
            CPUBar(cpu:card.cpu,motion:motion).frame(height:ui(8)).padding(.top,ui(6))
            split.frame(height:ui(15)).padding(.top,ui(7))
            CPUSpark(spark:card.cpuSpark,cpus:card.cpus,budget:card.budget,gray:false)
                .frame(height:ui(40)).padding(.top,ui(8))
            stats.frame(height:ui(34)).padding(.top,ui(12))
            holdLine.frame(height:ui(16)).padding(.top,ui(6))
            Spacer(minLength:10)
            lower
        }
    }

    private var motion: Animation? {
        guard !reduceMotion, card.phase == .live else { return nil }
        return .smooth(duration:0.30)
    }

    private var hero: some View {
        HStack(alignment:.firstTextBaseline,spacing:ui(4)) {
            Text(card.cpus.map { String($0) } ?? "—")
            Text(card.cpus == 1 ? "CPU" : "CPUs").font(.system(size:ui(13),weight:.semibold))
            Spacer(minLength:4)
            Text(card.cpu.map { "\(Int(($0.busy*100).rounded()))%" } ?? "—")
                .contentTransition(.numericText()).animation(motion,value:card.cpu?.busy)
            Text("busy").font(.system(size:ui(13),weight:.semibold))
        }
        .font(.system(size:ui(30),weight:.bold)).monospacedDigit().foregroundStyle(Ink.main)
        .lineLimit(1).minimumScaleFactor(0.75)
    }

    /// Jobs + Other + Idle = the host's CPUs, under the bar as in the main panel.
    private var split: some View {
        HStack(spacing:ui(0)) {
            part("RSP0","Jobs",jobsCPUText(card.cpu?.jobs,estimated:card.cpu?.estimated == true))
            Spacer(minLength:4)
            part("RSP1","Other",decimal(card.cpu?.other))
            Spacer(minLength:4)
            part("RSEdge","Idle",decimal(card.cpu?.idle))
        }.font(.system(size:ui(11))).lineLimit(1)
    }

    private func part(_ color: String,_ name: String,_ value: String) -> some View {
        HStack(spacing:ui(4)) {
            Circle().fill(themed(color)).frame(width:ui(7),height:ui(7))
            Text(name).foregroundStyle(Ink.muted)
            Text(value).fontWeight(.semibold).monospacedDigit()
        }
    }

    private func tone(_ t: HostChip.Tone) -> Color {
        switch t {
        case .calm: return Ink.good
        case .warn: return Ink.warn
        case .bad: return Ink.bad
        case .quiet: return Ink.muted
        }
    }

    private var stats: some View {
        HStack(alignment:.top,spacing:ui(0)) {
            stat(card.jobs,card.jobs == 1 ? "job" : "jobs")
            stat(card.running,"running")
            stat(card.waiting,"waiting")
        }
    }

    private func stat(_ n: Int,_ label: String) -> some View {
        VStack(alignment:.leading,spacing:ui(1)) {
            Text(compactCount(n)).font(.system(size:ui(17),weight:n == 0 ? .regular : .semibold))
                .foregroundStyle(n == 0 ? Ink.muted : Ink.main)
                .contentTransition(.numericText()).animation(motion,value:n)
            Text(label).font(.system(size:ui(11))).foregroundStyle(Ink.muted)
        }.frame(maxWidth:.infinity,alignment:.leading)
    }

    @ViewBuilder private var holdLine: some View {
        if let hold = card.hold {
            Label(hold.text,systemImage:"pause.circle")
                .font(.system(size:ui(11.5),weight:hold.severe ? .semibold : .regular))
                .foregroundStyle(hold.severe ? Ink.bad : Ink.muted).lineLimit(1).truncationMode(.tail)
        } else { Color.clear }
    }

    private var lower: some View {
        VStack(alignment:.leading,spacing:ui(0)) {
            Ink.line.frame(height:ui(1)).padding(.bottom,ui(8))
            rateRow("internaldrive","Disk",card.disk,card.diskSpark,floor:1e6)
            if network {
                rateRow("arrow.up.arrow.down","Network",card.network,card.networkSpark,floor:1e5).padding(.top,ui(2))
            }
            ChipFlow(spacing:ui(6)) {
                ForEach(card.chips,id:\.text) { ChipView(chip:$0) }
            }.padding(.top,ui(8))
        }
    }

    private func rateRow(_ icon: String,_ name: String,_ value: Double?,_ spark: Spark, floor: Double) -> some View {
        HStack(spacing:ui(6)) {
            Image(systemName:icon).font(.system(size:ui(11))).foregroundStyle(Ink.muted).frame(width:ui(17))
            Text(name).font(.system(size:ui(12))).fixedSize()
            Spacer(minLength:4)
            RateSpark(spark:spark,floor:floor).frame(width:ui(58),height:ui(14))
            rateText(value).frame(width:ui(58),alignment:.trailing)
        }.frame(height:ui(21))
    }

    private func rateText(_ v: Double?) -> some View {
        let idle = v.map { $0 < 1000 } ?? true
        return Text(v == nil ? "—" : idle ? "idle" : bytes(v))
            .font(.system(size:ui(12),weight:idle ? .regular : .semibold))
            .foregroundStyle(idle ? Ink.muted : Ink.main).lineLimit(1)
    }

    // MARK: Not live

    private var connecting: some View {
        VStack(alignment:.leading,spacing:ui(0)) {
            HStack(spacing:ui(8)) {
                ProgressView().controlSize(.small)
                Text("Connecting…").font(.system(size:ui(20),weight:.semibold)).foregroundStyle(Ink.muted)
            }.frame(height:ui(38))
            emptyFrame.padding(.top,ui(26))
            Spacer(minLength:0)
        }
    }

    private func offline(reason: String, seen: Int?) -> some View {
        VStack(alignment:.leading,spacing:ui(0)) {
            Label("Offline",systemImage:"wifi.exclamationmark")
                .font(.system(size:ui(20),weight:.semibold)).foregroundStyle(Ink.muted).frame(height:ui(38))
            Text(([seen.map { "Last seen " + ago($0) }] + [reason.isEmpty ? nil : reason]).compactMap { $0 }.joined(separator:" · "))
                .font(.system(size:ui(12))).foregroundStyle(Ink.muted).lineLimit(2).fixedSize(horizontal:false,vertical:true)
            CPUSpark(spark:card.cpuSpark,cpus:card.cpus,budget:card.budget,gray:true)
                .frame(height:ui(46)).padding(.top,ui(12))
            Spacer(minLength:14)
            Button("Reconnect",action:reconnect).buttonStyle(Pill())
        }
    }

    private var idle: some View {
        VStack(alignment:.leading,spacing:ui(0)) {
            Label("Idle",systemImage:"moon.zzz")
                .font(.system(size:ui(20),weight:.semibold)).foregroundStyle(Ink.muted).frame(height:ui(38))
            Text("No pool running; the next run starts one.").font(.system(size:ui(12))).foregroundStyle(Ink.muted)
                .lineLimit(2).fixedSize(horizontal:false,vertical:true)
            CPUSpark(spark:card.cpuSpark,cpus:card.cpus,budget:card.budget,gray:true)
                .frame(height:ui(46)).padding(.top,ui(12))
            Spacer(minLength:14)
        }
    }

    private var paused: some View {
        VStack(alignment:.leading,spacing:ui(0)) {
            Label("Telemetry paused",systemImage:"pause.circle")
                .font(.system(size:ui(20),weight:.semibold)).foregroundStyle(Ink.muted).frame(height:ui(38))
            Text("No history is kept while paused.").font(.system(size:ui(12))).foregroundStyle(Ink.muted)
            emptyFrame.padding(.top,ui(12))
            Spacer(minLength:14)
            Button("Resume",action:resume).buttonStyle(Pill())
        }
    }

    private var emptyFrame: some View {
        RoundedRectangle(cornerRadius:ui(6)).strokeBorder(Ink.line,style:StrokeStyle(lineWidth:1,dash:[4,3])).frame(height:ui(46))
    }
}

/// Jobs, Other and Idle now, the same split and 2 pt gap as the side panel.
private struct CPUBar: View {
    let cpu: CPUNow?
    var motion: Animation?

    var body: some View {
        GeometryReader { geo in
            ZStack(alignment:.leading) {
                themed("RSEdge")
                if let cpu { fills(cpu,width:geo.size.width) }
            }.clipShape(Capsule())
        }
    }

    @ViewBuilder private func fills(_ cpu: CPUNow, width: CGFloat) -> some View {
        let total = Double(cpu.cpus)
        let used = min(1,max(0,(total - cpu.idle)/total))
        themed("RSP1").frame(width:width*used).animation(motion,value:used)
        if let jobs = cpu.jobs, jobs > 0 {
            let share = min(1,max(0,jobs/total))
            themed("RSP0").frame(width:width*share)
                .overlay(alignment:.trailing) { Ink.paper.frame(width:ui(2)) }
                .animation(motion,value:share)
        }
    }
}

/// The last 15 minutes on a fixed 0…CPUs scale: Jobs on the floor, Other above,
/// a thin total line and a hollow dot at now. Gray when the host is offline.
private struct CPUSpark: View {
    let spark: Spark
    let cpus: Int?
    let budget: Int?
    let gray: Bool
    @Environment(\.colorScheme) private var scheme

    var body: some View {
        Canvas { ctx,size in draw(ctx,size) }
            .opacity(gray ? 0.45 : 1)
            .overlay(alignment:.trailing) { if gray { noData } }
            .accessibilityHidden(true)
    }

    private var noData: some View {
        GeometryReader { geo in
            let start = CGFloat(spark.last?.x ?? 0)
            let width = max(0,geo.size.width*(1 - start))
            Hatch().stroke(Ink.line,lineWidth:1).frame(width:width).clipped()
                .overlay { if width > 50 { Text("no data").font(.system(size:ui(10))).foregroundStyle(Ink.muted) } }
                .frame(maxWidth:.infinity,alignment:.trailing)
        }
    }

    private func draw(_ ctx: GraphicsContext,_ size: CGSize) {
        let top = Double(max(1,cpus ?? Int(ceil(spark.peak))))
        // A 3 pt margin keeps the "now" dot whole at 100%.
        func y(_ v: Double) -> CGFloat { size.height - (size.height-3)*CGFloat(min(1,max(0,v/top))) }
        dashed(ctx,size,y:y(top))
        if let budget, let cpus, budget < cpus { dashed(ctx,size,y:y(Double(budget))) }
        let dark = scheme == .dark
        let jobsColor = gray ? Ink.muted : themed("RSP0"), otherColor = gray ? Ink.muted : themed("RSP1")
        let w = size.width - 3
        for run in spark.runs {
            let xs = run.map { CGFloat($0.x)*w }
            ctx.fill(area(xs,run.map { y($0.a) },run.map { _ in size.height }),with:.color(jobsColor.opacity(dark ? 0.4 : 0.55)))
            ctx.fill(area(xs,run.map { y($0.a+$0.b) },run.map { y($0.a) }),with:.color(otherColor.opacity(dark ? 0.4 : 0.3)))
            ctx.stroke(line(xs,run.map { y($0.a+$0.b) }),with:.color(Ink.main.opacity(dark ? 0.6 : 0.45)),lineWidth:1)
        }
        if let p = spark.last {
            let dot = CGRect(x:CGFloat(p.x)*w-2.5,y:y(p.a+p.b)-2.5,width:5,height:5)
            ctx.fill(Path(ellipseIn:dot),with:.color(Ink.paper))
            ctx.stroke(Path(ellipseIn:dot),with:.color(Ink.main),lineWidth:1.2)
        }
    }

    private func dashed(_ ctx: GraphicsContext,_ size: CGSize, y: CGFloat) {
        var p = Path()
        p.move(to:CGPoint(x:0,y:y+0.5)); p.addLine(to:CGPoint(x:size.width,y:y+0.5))
        ctx.stroke(p,with:.color(Ink.line),style:StrokeStyle(lineWidth:1,dash:[3,3]))
    }
}

/// A 58 × 14 trace in neutral slate: on a card, teal and blue mean only Jobs and Other.
private struct RateSpark: View {
    let spark: Spark
    let floor: Double

    var body: some View {
        Canvas { ctx,size in
            let top = max(floor,spark.peak)
            func y(_ v: Double) -> CGFloat { size.height*(1 - CGFloat(min(1,max(0,v/top)))) }
            var base = Path()
            base.move(to:CGPoint(x:0,y:size.height-0.5)); base.addLine(to:CGPoint(x:size.width,y:size.height-0.5))
            ctx.stroke(base,with:.color(Ink.line),lineWidth:1)
            for run in spark.runs {
                let xs = run.map { CGFloat($0.x)*size.width }
                ctx.fill(area(xs,run.map { y($0.a) },run.map { _ in size.height }),with:.color(Ink.muted.opacity(0.14)))
                ctx.stroke(line(xs,run.map { y($0.a) }),with:.color(Ink.muted.opacity(0.75)),lineWidth:1)
            }
        }.accessibilityHidden(true)
    }
}

private func line(_ xs: [CGFloat],_ ys: [CGFloat]) -> Path {
    var p = Path()
    for i in xs.indices { i == 0 ? p.move(to:CGPoint(x:xs[i],y:ys[i])) : p.addLine(to:CGPoint(x:xs[i],y:ys[i])) }
    return p
}

/// The band between an upper and a lower trace. A single point draws a 2 pt sliver.
private func area(_ xs: [CGFloat],_ upper: [CGFloat],_ lower: [CGFloat]) -> Path {
    var p = Path()
    guard let first = xs.first else { return p }
    let wide = xs.count == 1 ? [first-1,first+1] : xs
    let up = xs.count == 1 ? [upper[0],upper[0]] : upper, low = xs.count == 1 ? [lower[0],lower[0]] : lower
    p.move(to:CGPoint(x:wide[0],y:low[0]))
    for i in wide.indices { p.addLine(to:CGPoint(x:wide[i],y:up[i])) }
    for i in wide.indices.reversed() { p.addLine(to:CGPoint(x:wide[i],y:low[i])) }
    p.closeSubpath()
    return p
}

/// Diagonal lines for the "no data" band after a host stopped answering.
private struct Hatch: Shape {
    func path(in rect: CGRect) -> Path {
        var p = Path()
        var x = rect.minX - rect.height
        while x < rect.maxX {
            p.move(to:CGPoint(x:x,y:rect.maxY)); p.addLine(to:CGPoint(x:x+rect.height,y:rect.minY))
            x += 6
        }
        return p
    }
}

/// Calm: gray with a green dot. Amber: warm fill, ink text. Red: red text.
private struct ChipView: View {
    let chip: HostChip

    var body: some View {
        HStack(spacing:ui(5)) {
            if let dot { Circle().fill(dot).frame(width:ui(6),height:ui(6)) }
            Text(chip.text).lineLimit(1)
        }
        .font(.system(size:ui(11),weight:chip.tone == .bad ? .semibold : .medium))
        .foregroundStyle(text)
        .padding(.horizontal,ui(8)).frame(height:ui(21))
        .background(fill,in:Capsule())
    }

    private var dot: Color? {
        switch chip.tone {
        case .calm: return Ink.good
        case .warn: return Color.orange
        case .bad: return Ink.bad
        case .quiet: return nil
        }
    }
    private var text: Color {
        switch chip.tone {
        case .calm, .quiet: return Ink.muted
        case .warn: return Ink.main
        case .bad: return Ink.bad
        }
    }
    private var fill: Color {
        switch chip.tone {
        case .calm, .quiet: return Ink.shade
        case .warn: return themed("RSWarnbg")
        case .bad: return themed("RSBadbg")
        }
    }
}

/// Chips left to right, wrapping to a new line when a third doesn't fit.
private struct ChipFlow: Layout {
    var spacing: CGFloat = 6

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let rows = arrange(proposal.width ?? .infinity,subviews)
        let height = rows.last.map { $0.y + $0.height } ?? 0
        return CGSize(width:proposal.width ?? rows.map(\.width).max() ?? 0,height:height)
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        for row in arrange(bounds.width,subviews) {
            var x = bounds.minX
            for i in row.items {
                let size = subviews[i].sizeThatFits(.unspecified)
                subviews[i].place(at:CGPoint(x:x,y:bounds.minY+row.y),proposal:ProposedViewSize(size))
                x += size.width + spacing
            }
        }
    }

    private struct Row { var items: [Int] = []; var width: CGFloat = 0; var y: CGFloat = 0; var height: CGFloat = 0 }

    private func arrange(_ limit: CGFloat,_ subviews: Subviews) -> [Row] {
        var rows = [Row()]
        for i in subviews.indices {
            let size = subviews[i].sizeThatFits(.unspecified)
            if !rows[rows.count-1].items.isEmpty && rows[rows.count-1].width + spacing + size.width > limit {
                let last = rows[rows.count-1]
                rows.append(Row(y:last.y + last.height + spacing))
            }
            let gap = rows[rows.count-1].items.isEmpty ? 0 : spacing
            rows[rows.count-1].items.append(i)
            rows[rows.count-1].width += gap + size.width
            rows[rows.count-1].height = max(rows[rows.count-1].height,size.height)
        }
        return rows
    }
}
