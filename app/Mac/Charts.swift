import SwiftUI

/// Label colors. None is red (failures), the Jobs/Other/Read/Write green
/// and blue, or gray (other programs, Idle and the overflow band).
func workloadColor(_ band: Int?) -> Color {
    guard let band, (0..<6).contains(band) else { return Ink.muted }
    return themed("RSL\(band)")
}
/// The same label color, darkened or lightened enough to draw a glyph or text on the page.
func workloadInk(_ band: Int?) -> Color {
    guard let band, (0..<6).contains(band) else { return Ink.muted }
    return themed("RSLI\(band)")
}

// A drag changes the time projection only. Keep it out of the sample and
// mesh builders, and persist once after tracking ends.
@MainActor @Observable
final class TimeScaleSetting {
    var percent: Double
    init() {
        let defaults = UserDefaults.standard
        defaults.register(defaults:[ChartTimeScale.preference:ChartTimeScale.defaultPercent])
        let range = ChartTimeScale.range
        percent = ChartTimeScale.snapped(min(range.upperBound,max(range.lowerBound,defaults.double(forKey:ChartTimeScale.preference))))
    }

    func commit(_ value:Double) {
        percent = ChartTimeScale.snapped(value)
        UserDefaults.standard.set(percent,forKey:ChartTimeScale.preference)
    }
}

enum CPUStyle: String { case stacked, heatmap }

enum Trace { case cpu, disk, network, memory }

/// Whether the app is in front, and whether any of its windows can be seen.
/// macOS counts a window as unseen when it is closed, minimized or fully
/// covered, on another Space, or while the display sleeps.
@MainActor @Observable
final class Presence {
    static let shared = Presence()
    private(set) var active = true
    private(set) var visible = true
    @ObservationIgnored private var watching = false

    func watch() {
        guard !watching else { return }
        watching = true
        let center = NotificationCenter.default
        for name in [NSApplication.didBecomeActiveNotification,NSApplication.didResignActiveNotification,
                     NSApplication.didHideNotification,NSApplication.didUnhideNotification,
                     NSWindow.didChangeOcclusionStateNotification,NSWindow.didBecomeKeyNotification,
                     NSWindow.didMiniaturizeNotification,NSWindow.didDeminiaturizeNotification,
                     NSWindow.willCloseNotification] {
            // Read the state on the next turn: willClose arrives before the change.
            center.addObserver(forName:name,object:nil,queue:.main) { _ in
                DispatchQueue.main.async { MainActor.assumeIsolated { Presence.shared.update() } }
            }
        }
        update()
    }

    /// Also called with each reading while hidden, so a notification that
    /// never came can't leave a window in view frozen.
    func update() {
        let front = NSApp.isActive
        // The menu bar icon has a window too, always on screen. Tell it by its
        // height, so the icon's panel still counts.
        let seen = NSApp.windows.contains { $0.frame.height > 60 && $0.isVisible && $0.occlusionState.contains(.visible) }
        if active != front { active = front }
        if visible != seen { visible = seen }
    }
}

/// The clock advances the traces and resamples activity under fixed cells.
/// The trace mesh and live counters still update at the observer cadence.
///
/// Each tick lays out the whole window to move the traces a point. When
/// nothing else in the plot moves (`tracesOnly`), the content gets a Drift
/// instead and its Metal view slides the traces and the dot by itself.
struct ScrollingChart<Content: View>: View {
    let clock: ChartClock
    let tracesOnly: Bool
    @ViewBuilder var content: (Double,Drift?) -> Content
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.scenePhase) private var phase
    private var presence: Presence { .shared }

    var body: some View {
        let paused = reduceMotion || !clock.running || phase == .background || !presence.visible
        // Every tick redraws the whole window. 10 Hz in front steps the live
        // end about a point and a half and divides 60 and 120 Hz, so frames
        // land evenly. Behind another app each reading, four a second, already
        // redraws the chart at the current time, so ticks on top would only
        // double the work; one a second keeps it moving if readings stop.
        let drift = tracesOnly && !paused && presence.active ? Drift(clock:clock) : nil
        let interval = presence.active && drift == nil ? 1.0/10 : 1
        TimelineView(Ticks(interval:interval,paused:paused)) { _ in
            let now = ProcessInfo.processInfo.systemUptime
            content(paused ? clock.settled : clock.end(at:now),drift)
        }
    }
}

/// Ticks on one clock-aligned grid, so every chart redraws in the same
/// display frame. Each chart on its own phase redraws the whole window.
struct Ticks: TimelineSchedule {
    let interval: TimeInterval
    let paused: Bool
    func entries(from start:Date, mode:TimelineScheduleMode) -> AnyIterator<Date> {
        // Out of view, as for an animation schedule, a slow tick is enough.
        let step = mode == .lowFrequency ? 1 : interval
        let t = start.timeIntervalSinceReferenceDate
        var next: Date? = paused ? start : Date(timeIntervalSinceReferenceDate:(t/step).rounded(.down)*step)
        return AnyIterator {
            defer { next = paused ? nil : next?.addingTimeInterval(step) }
            return next
        }
    }
}

struct Plot: View {
    static var leftAxisWidth: CGFloat { ui(38) }
    static var rightAxisWidth: CGFloat { ui(22) }

    let history: History
    let mode: Trace
    /// Names the host in a gap's label.
    var host = ""
    let timeScale: TimeScaleSetting
    var style = CPUStyle.stacked
    var processors: [CPUInterval] = []
    var cores: [CoreClass] = []
    var unavailable = false
    @Environment(\.colorScheme) private var colors
    @State private var hoverY: CGFloat?
    @State private var hover: CGFloat?
    @State private var selectedID: String?
    @FocusState private var focused: Bool
    private var cpu: Bool { mode == .cpu }
    var body: some View {
        let points = history.values
        let selected = selectedID.flatMap { id in points.last(where:{ $0.id == id }) }
        let ceiling = ceilingFor(points)
        let ticks = cpu ? history.cpuTicks : []
        let grid = cpu ? history.cpuGridTicks.map { 1 - Double($0) / ceiling } : [0.5,1.0]
        let end = points.last?.stamp ?? 0
        HStack(spacing:ui(12)) {
            if cpu {
                cpuAxis(ticks,ceiling:ceiling,alignment:.trailing).frame(width:Self.leftAxisWidth)
                    .overlay { coreAxis(ceiling:ceiling) }
                    .overlay(alignment:.bottomTrailing) { Text("CPUs").padding(.bottom,ui(9)) }
            }
            VStack(spacing:ui(0)) {
                GeometryReader { proxy in
                    let size = proxy.size
                    let scale = ChartTimeScale(percent:timeScale.percent)
                    let gridAges = style == .heatmap ? CPUInterval.gridAges(width:size.width,scale:scale) : []
                    let tracks = cpu ? cpuTracks(CPUTrend(history:history,width:size.width,scale:scale),ceiling:ceiling)
                        : rateTracks(points,ceiling:ceiling,end:end)
                    let mesh = PlotMesh(tracks,cpu:cpu)
                    let bands = cpu ? zip(points,points.dropFirst()).filter { pair in
                        (pair.0.pool.solo?.exclusive == true || pair.0.phase == "draining") && !history.breaks.contains(pair.1.seq)
                    } : []
                    // Solo spans, gaps, the solo badge, heatmap cells and a marker
                    // on a reading are drawn by SwiftUI and move with the traces.
                    let still = ProjectedTraces.canDrift && (!cpu || style != .heatmap) && bands.isEmpty && history.dataGaps.isEmpty
                        && (!cpu || history.released == nil) && selected == nil && hover == nil
                    ScrollingChart(clock:history.clock,tracesOnly:still) { cursor, drift in
                        frame(cursor:cursor,drift:drift,size:size,scale:scale,gridAges:gridAges,tracks:tracks,mesh:mesh,bands:bands,
                              points:points,selected:selected,ceiling:ceiling,grid:grid,end:end)
                    }
                }
                .padding(.top,cpu ? 10 : 3)
                .padding(.bottom,cpu ? 0 : 2)
                if cpu {
                    GeometryReader { proxy in
                        let width = proxy.size.width
                        let scale = ChartTimeScale(percent:timeScale.percent)
                        ForEach(scale.ticks(width:width),id:\.self) { s in
                            let label = s == 0 ? "Now" : s < 60 ? "\(s)s" : "\(s/60)m"
                            let x = width * scale.x(age:Double(s))
                            Text(label).fixedSize().position(x:min(width-13,max(16,x)),y:15.5)
                        }
                    }.frame(height:ui(31))
                }
            }
            // The live end is on the right, so the scale repeats there.
            if cpu { cpuAxis(ticks,ceiling:ceiling,alignment:.leading).frame(width:Self.rightAxisWidth) }
        }.font(.system(size:ui(11))).foregroundStyle(Ink.muted)
            .focusable(cpu)
            .focused($focused)
            .onChange(of:focused) { if !focused { selectedID = nil } }
            .onKeyPress(keys:[.leftArrow,.rightArrow,.escape]) { key in
                guard cpu, !points.isEmpty else { return .ignored }
                if key.key == .escape {
                    guard selectedID != nil else { return .ignored }
                    selectedID = nil
                } else {
                    let index = selectedID.flatMap { id in points.lastIndex(where:{ $0.id == id }) } ?? points.count
                    let next = index + (key.key == .leftArrow ? -1 : 1)
                    selectedID = points[max(0,min(next,points.count-1))].id
                }
                hover = nil
                return .handled
            }
            .accessibilityElement(children:.ignore)
            .accessibilityLabel((selected ?? points.last).map { (readoutLines($0) + [coreSummary].compactMap { $0 }).joined(separator:", ") } ?? "No readings")
    }

    // Align both scales with the plot's grid, excluding the time labels.
    private func cpuAxis(_ ticks:[Int], ceiling:Double, alignment:Alignment) -> some View {
        GeometryReader { proxy in
            let size = proxy.size
            ForEach(ticks,id:\.self) { tick in
                Text(tick.formatted())
                    .fixedSize()
                    .frame(width:size.width,alignment:alignment)
                    .position(x:size.width/2,y:size.height * (1 - Double(tick)/ceiling))
            }
        }
        .padding(.top,ui(10))
        .padding(.bottom,ui(31))
    }

    /// An icon for each kind of core, and a thin line whose parts span as many
    /// CPUs as the kind has, the heatmap's rows. The fastest kind's part is the
    /// strongest. Both views have it, so it stays put when you switch.
    private func coreAxis(ceiling:Double) -> some View {
        GeometryReader { proxy in
            let row = proxy.size.height/ceiling, kinds = coreRows.kinds, width = ui(18)
            // The line breaks between kinds and ends where the grid does. The
            // grid itself is even: this line is what tells the kinds apart.
            let gap = max(ui(1.5),min(3,row*0.35))
            ForEach(Array(kinds.enumerated()),id:\.offset) { i,kind in
                let height = Double(kind.rows.count)*row
                let below = i == 0 ? 0 : gap/2, above = i == kinds.count-1 ? 0 : gap/2
                HStack(spacing:0) {
                    ZStack {
                        if let icon = coreIcon(kind.name,fastest:i == 0) {
                            Image(systemName:icon.name).font(.system(size:ui(icon.size),weight:.medium))
                        }
                    }.frame(width:ui(14))
                    Spacer(minLength:0)
                    Capsule().fill(Ink.main.opacity([0.8,0.5,0.35][min(i,2)]))
                        .frame(width:ui(1.5),height:max(ui(3),height-below-above))
                        .padding(.bottom,below).padding(.top,above)
                }
                .frame(width:width,height:height)
                .contentShape(Rectangle())
                .help(taskCount(kind.rows.count,(kind.name ?? "other") + " CPU") + (i == 0 ? " (fastest)" : ""))
                .position(x:width/2,y:proxy.size.height-Double(kind.rows.lowerBound+kind.rows.upperBound)/2*row)
            }
        }
        .padding(.top,ui(10))
        .padding(.bottom,ui(31))
    }

    /// Stacked has no per-CPU readings, but it knows how many CPUs there are.
    private var coreRows: CoreRows { CoreRows(cores,count:processors.last?.loads.count ?? history.values.last?.system.host?.cpus ?? 0) }

    /// Sized to look alike: the battery is far wider than the bolt.
    private func coreIcon(_ name:String?,fastest:Bool) -> (name:String,size:CGFloat)? {
        switch name {
        case "Super": ("bolt.fill",11)
        case "Performance": (fastest ? "bolt.fill" : "bolt",11)
        case "Efficiency": ("leaf",10)
        case "Low-power": ("battery.25percent",9)
        default: nil
        }
    }

    /// The icons in words, such as "6 Super, 12 Performance CPUs".
    private var coreSummary: String? {
        let kinds = coreRows.kinds.compactMap { kind in kind.name.map { "\(kind.rows.count) \($0)" } }
        return !kinds.isEmpty ? kinds.joined(separator:", ") + " CPUs" : nil
    }

    private func readoutLines(_ r: Reading) -> [String] {
        var lines = ["\(r.date.formatted(date:.omitted,time:.standard))  ·  \(valueText(r))"]
        if cpu, let missing = r.groups.first(where:{ $0.cpus == nil }) {
            let others = r.groups.filter { $0.cpus == nil }.count - 1
            lines.append(missing.label + (others > 0 ? " and \(others) more" : "") + ": CPU not measured yet")
        }
        if cpu, let solo = r.pool.solo {
            var owner = "\(solo.title) · \(solo.label) · Run \(solo.id)"
            if let ms = history.observedSoloDuration(for:r) {
                owner += " · \(ms < 1000 ? "<1s" : duration(ms/1000)) observed"
            }
            lines.append(owner)
            if let reason = solo.why, !reason.isEmpty { lines.append(reason) }
        }
        return lines
    }

    private func cellDescription(_ tiles:[CPUInterval],rows:CoreRows,at x:CGFloat,y:CGFloat?,size:CGSize,
                                 ceiling:Double,cursor:Double,scale:ChartTimeScale) -> String? {
        guard style == .heatmap, let y, selectedID == nil, size.width > 0, size.height > 0 else { return nil }
        let stamp = cursor - scale.age(x:x/size.width)*1000
        let i = Int((1-y/size.height)*ceiling)
        guard let tile = tiles.first(where:{ Double($0.start) <= stamp && Double($0.end) > stamp }) else {
            return "No per-CPU readings for this interval"
        }
        guard rows.cpus.indices.contains(i) else { return nil }
        let load = tile.loads[rows.cpus[i]]
        let value = load.isFinite ? load.formatted(.percent.precision(.fractionLength(0))) + " busy" : "unavailable"
        return "\(rows.label(i)) · \(value) in this interval"
    }

    private func readout(_ r: Reading,cell:String?) -> some View {
        let lines = readoutLines(r) + [cell].compactMap { $0 }
        return VStack(alignment:.leading,spacing:ui(3)) {
            ForEach(lines.indices,id:\.self) { i in Text(lines[i]).bold(i == 1) }
        }.monospacedDigit().lineLimit(1)
    }

    private func cpuTracks(_ trend: CPUTrend, ceiling: Double) -> [PlotTrack] {
        var host = PlotTrack(color:style == .heatmap ? Ink.link : Ink.muted,isBand:false,heatmapLine:style == .heatmap)
        let count = style == .stacked ? 7 : 0
        var layers = (0..<count).map { PlotTrack(color:workloadColor($0),isBand:true) }
        func normalized(_ v:Double) -> Float { Float(min(1,max(0,v/ceiling))) }
        var lastHost: SIMD4<Float>?
        var lastBands = [SIMD4<Float>](repeating:.zero,count:count)
        for p in trend.points {
            if p.startsRun { host.tail.removeAll(keepingCapacity:true) }
            var base = 0.0
            for i in 0..<count {
                let top = base + p.bands[i]
                let v = SIMD4<Float>(p.age,normalized(top),normalized(base),0)
                let a = lastBands[i]
                if !p.startsRun && (a.y > a.z || v.y > v.z) {
                    layers[i].segments.append(PlotSegment(a:a,b:v))
                }
                layers[i].peak = max(layers[i].peak,v.y)
                lastBands[i] = v
                base = top
            }
            if let v = p.hostVertex(ceiling:ceiling) {
                if !p.startsRun, let a = lastHost {
                    host.segments.append(PlotSegment(a:a,b:v))
                }
                host.peak = max(host.peak,v.y)
                if p.age < 2.5 { host.tail.append(CGPoint(x:Double(p.age),y:Double(v.y))) }
                lastHost = v
            }
        }
        return layers.reversed() + [host]
    }

    private func rateTracks(_ points:[Reading],ceiling:Double,end:Int) -> [PlotTrack] {
        func trace(_ color:Color,_ value:(Reading) -> Double?) -> PlotTrack {
            var track = PlotTrack(color:color,isBand:false)
            track.segments.reserveCapacity(points.count)
            var previous: SIMD4<Float>?
            for sample in points {
                guard let v = value(sample) else { previous = nil; continue }
                let point = SIMD4<Float>(Float(end-sample.stamp)/1000,Float(min(1,max(0,v/ceiling))),0,0)
                if let previous, !history.breaks.contains(sample.seq) {
                    track.segments.append(PlotSegment(a:previous,b:point))
                }
                track.peak = max(track.peak,point.y)
                previous = point
            }
            track.segments = track.segments.smoothedRates()
            return track
        }
        switch mode {
        case .cpu: return []
        case .disk: return [trace(themed("RSP0")) { $0.system.read_bytes_per_sec },trace(themed("RSP1")) { $0.system.write_bytes_per_sec }]
        case .network: return [trace(themed("RSP2")) { $0.system.rx_bytes_per_sec },trace(themed("RSP3")) { $0.system.tx_bytes_per_sec }]
        case .memory: return [trace(themed("RSP2")) { $0.system.memory_available }]
        }
    }

    func nearest(_ rows:[Reading],_ x:CGFloat,_ width:CGFloat,_ end:Double,_ scale:ChartTimeScale) -> Reading? {
        let stamp = end-1000*scale.age(x:x/max(1,width))
        var low = 0, high = rows.count
        while low < high {
            let mid = (low+high)/2
            if Double(rows[mid].stamp) < stamp { low = mid+1 } else { high = mid }
        }
        let neighbors = rows[max(0,low-1)..<min(rows.count,low+1)]
        func distance(_ r:Reading) -> Double { abs(Double(r.stamp)-stamp) }
        guard let r = neighbors.min(by:{ distance($0)<distance($1) }), distance(r) <= 1500 else { return nil }
        return r
    }
    func valueText(_ r: Reading) -> String {
        switch mode {
        case .cpu:
            // Starts count retries too, so they belong to this moment, not to any job.
            let jobs = CPUNow.jobs(r)
            let ripsaw = "Jobs " + jobsCPUText(jobs.cpus,estimated:jobs.estimated)
            let starts = r.pool.starts_per_sec.map { " · " + decimal($0) + " tasks started/s" } ?? ""
            return "\(ripsaw) · host \(decimal(r.system.host?.busy)) of " + taskCount(r.pool.budget,"CPU") + starts
        case .disk: return "\(bytes(r.system.read_bytes_per_sec)) R · \(bytes(r.system.write_bytes_per_sec)) W"
        case .network: return "\(bytes(r.system.rx_bytes_per_sec)) in · \(bytes(r.system.tx_bytes_per_sec)) out"
        case .memory:
            guard let free = r.system.memory_available, let total = r.system.memory_total else { return "Memory not measured" }
            return "\(sizeText(UInt64(free))) free of \(sizeText(UInt64(total)))"
        }
    }
    func ceilingFor(_ rows: [Reading]) -> Double {
        if cpu { return Double(history.cpuScale) }
        var v = 1.0
        if mode == .memory {
            // Free memory on a fixed scale: the host's physical memory.
            for s in rows { v = max(v,s.system.memory_total ?? 0) }
            return v
        }
        for s in rows {
            if mode == .network {
                v = max(v,s.system.rx_bytes_per_sec ?? 0,s.system.tx_bytes_per_sec ?? 0)
            } else {
                v = max(v,s.system.read_bytes_per_sec ?? 0,s.system.write_bytes_per_sec ?? 0)
            }
        }
        return pow(2,ceil(log2(v)))
    }
}

/// One texel per processor for each visible interval.
/// The first of `rows` is at the bottom. Transparent texels mean no measurement.
private struct HeatColumn {
    let image: Image?

    init(_ sample:CPUInterval,rows:[Int],dark:Bool) {
        var bytes = [UInt8]()
        bytes.reserveCapacity(sample.loads.count*2)
        for cpu in rows.reversed() {
            let load = sample.loads[cpu]
            let v = load.isFinite ? min(1,max(0,load)) : 0
            bytes.append(UInt8((dark ? 48 + 184*v : 238 - 186*v).rounded()))
            bytes.append(load.isFinite ? 255 : 0)
        }
        let provider = CGDataProvider(data:Data(bytes) as CFData)
        if let provider, let cg = CGImage(width:1,height:sample.loads.count,bitsPerComponent:8,
            bitsPerPixel:16,bytesPerRow:2,space:CGColorSpaceCreateDeviceGray(),
            bitmapInfo:CGBitmapInfo(rawValue:CGImageAlphaInfo.last.rawValue),provider:provider,
            decode:nil,shouldInterpolate:false,intent:.defaultIntent) {
            image = Image(decorative:cg,scale:1).interpolation(.none)
        } else { image = nil }
    }
}

private struct Heatmap: View {
    let columns: [CPUInterval]
    let rows: CoreRows
    let ceiling: Double
    let cursor: Double
    let scale: ChartTimeScale
    let dark: Bool
    @Environment(\.displayScale) private var displayScale

    var body: some View {
        Canvas { ctx,size in
            let row = size.height / ceiling
            func x(_ stamp:Int) -> CGFloat {
                size.width * scale.x(age:(cursor - Double(stamp))/1000)
            }
            for c in columns {
                guard let image = HeatColumn(c,rows:rows.cpus,dark:dark).image else { continue }
                let start = x(c.start), end = x(c.end)
                let gap = min(1.15,(end-start)*0.14)
                let height = row*Double(c.loads.count)
                ctx.draw(image,in:CGRect(x:start+gap/2,y:size.height-height,width:end-start-gap,height:height))
            }
            if row*displayScale >= 2 {
                let thickness = min(1.25,row*0.22)
                var cuts = Path()
                for i in 1..<Int(ceiling) {
                    cuts.addRect(CGRect(x:0,y:size.height-Double(i)*row-thickness/2,width:size.width,height:thickness))
                }
                ctx.blendMode = .destinationOut
                ctx.fill(cuts,with:.color(.white))
            }
        }.allowsHitTesting(false)
    }
}

extension Plot {
    /// The grid, dropped-feed gaps and solo bands under the traces. Kept out of
    /// `body` so older compilers can type-check the view in reasonable time.
    fileprivate func drawUnderlay(_ ctx:GraphicsContext,size:CGSize,cursor:Double,scale:ChartTimeScale,
                                  grid:[Double],bands:[(Reading,Reading)]) {
        let baseline = size.height
        func x(_ r:Reading) -> CGFloat {
            size.width * scale.x(age:(cursor-Double(r.stamp))/1000)
        }
        // This runs every frame, and each fill resolves its theme color through
        // AppKit, so draw each color as one path.
        let hairline: CGFloat = 0.6
        var lines = Path()
        for fraction in grid {
            // Keep the zero line inside the clipped plot.
            let py = min(baseline * fraction, baseline - hairline)
            lines.addRect(CGRect(x:0,y:py,width:size.width,height:hairline))
        }
        ctx.fill(lines,with:.color(Ink.line))
        // A dropped feed shows as a shaded span with its times, not a blank hole.
        for gap in history.dataGaps {
            let a = size.width * scale.x(age:(cursor-Double(gap.start))/1000)
            let b = size.width * scale.x(age:(cursor-Double(gap.end))/1000)
            let left = min(a,b), width = abs(b-a)
            guard width >= 1, left < size.width, left + width > 0 else { continue }
            ctx.fill(Path(CGRect(x:left,y:0,width:width,height:baseline)),with:.color(Ink.muted.opacity(0.14)))
            let words = gapLabel(host:host,start:gap.start,end:gap.end)
            let text = ctx.resolve(Text(width >= 190 || !cpu ? words : "no data").font(.system(size:ui(10),weight:.medium)).foregroundStyle(Ink.muted))
            let fits = text.measure(in:CGSize(width:CGFloat.infinity,height:ui(20))).width <= width - 6
            if fits { ctx.draw(text,at:CGPoint(x:left+width/2,y:cpu ? 12 : baseline/2),anchor:.center) }
        }
        if cpu {
            // Bands span the whole history, one per reading; skip those off the plot.
            var exclusive = Path(), shared = Path()
            for (prev,next) in bands {
                guard let s = prev.pool.solo else { continue }
                let left = x(prev), right = x(next)
                guard right > 0, left < size.width else { continue }
                let rect = CGRect(x:left,y:0,width:right-left,height:baseline)
                if s.exclusive { exclusive.addRect(rect) } else { shared.addRect(rect) }
            }
            if !exclusive.isEmpty { ctx.fill(exclusive,with:.color(themed("RSP2").opacity(0.16))) }
            if !shared.isEmpty { ctx.fill(shared,with:.color(themed("RSP3").opacity(0.16))) }
        }
    }

    /// The budget line, the solo badge and the hover marker over the traces.
    fileprivate func drawOverlay(_ ctx:GraphicsContext,size:CGSize,cursor:Double,scale:ChartTimeScale,
                                 points:[Reading],ceiling:Double,marker:CGFloat?) {
        let baseline = size.height
        func x(_ r:Reading) -> CGFloat {
            size.width * scale.x(age:(cursor-Double(r.stamp))/1000)
        }
        // At full budget the line only repeats the top of the chart.
        if cpu, let last = points.last, last.pool.budget < last.system.host?.cpus ?? last.pool.budget {
            let p = last.pool
            let dy = baseline * max(0,1-Double(p.budget)/ceiling)
            var budget = Path()
            budget.move(to:CGPoint(x:0,y:dy)); budget.addLine(to:CGPoint(x:size.width,y:dy))
            ctx.stroke(budget,with:.color(Ink.muted),style:StrokeStyle(lineWidth:1,dash:[4,5]))
            // Name the dashed line where it is drawn.
            ctx.draw(Text("budget \(p.budget.formatted())").font(.system(size:ui(10),weight:.medium)).foregroundStyle(Ink.muted),
                     at:CGPoint(x:size.width-4,y:dy < 14 ? dy+8 : dy-8),anchor:.trailing)
        }
        if mode == .cpu, let release = history.released, let span = release.duration {
            let age = (cursor-Double(release.stamp))/1000
            let center = size.width * (scale.x(age:age)+scale.x(age:age+Double(span)/1000))/2
            if center > 52 && center < size.width-52 {
                let badge = Path(roundedRect:CGRect(x:center-ui(51),y:ui(4),width:ui(102),height:ui(22.5)),cornerRadius:ui(12))
                ctx.fill(badge,with:.color(Ink.panel))
                ctx.stroke(badge,with:.color(themed("RSP2")),lineWidth:1)
                ctx.draw(Text("Solo · " + duration(span/1000)).font(.system(size:ui(11),weight:.bold)).foregroundStyle(themed("RST2")),at:CGPoint(x:center,y:ui(15)))
            }
        }
        if let marker { ctx.fill(Path(CGRect(x:marker,y:0,width:1,height:baseline)),with:.color(Ink.muted)) }
    }

    /// The dot at the newest point of the top trace. It alone may extend past the plot.
    @ViewBuilder fileprivate func tipDot(tracks:[PlotTrack],scale:ChartTimeScale,delay:Double,end:Int,drift:Drift?) -> some View {
        if cpu, let host = tracks.last {
            TipDot(track:host,scale:scale,delay:delay,end:end,drift:drift,
                   ring:host.heatmapLine ? .white : Ink.paper,diameter:ui(8)).allowsHitTesting(false)
        }
    }

    /// The tooltip for the reading under the pointer or the selected one.
    @ViewBuilder fileprivate func hoverReadout(marker:CGFloat?,selected:Reading?,points:[Reading],tiles:[CPUInterval],rows:CoreRows,
                                              size:CGSize,ceiling:Double,cursor:Double,gridEnd:Int,
                                              scale:ChartTimeScale) -> some View {
        if let hover = marker, hover >= 0, hover <= size.width,
           let r = selected ?? nearest(points,hover,size.width,cursor,scale) {
            readout(r,cell:cellDescription(tiles,rows:rows,at:hover,y:hoverY,size:size,
                ceiling:ceiling,cursor:Double(gridEnd),scale:scale))
                .padding(ui(6))
                .background(.regularMaterial,in:RoundedRectangle(cornerRadius:ui(6)))
                .visualEffect { content, bounds in
                    let width = bounds.size.width
                    // Pick a side by pointer position. Changing values must
                    // never move the tooltip across a stationary pointer.
                    let x = hover <= size.width/2 ? hover + 10 : hover - 10 - width
                    return content.offset(x:max(0,min(x,size.width-width)),y:2)
                }
                .allowsHitTesting(false)
        }
    }

    /// One frame of the scrolling plot at `cursor`: grid, traces, heatmap and hover.
    fileprivate func frame(cursor:Double,drift:Drift?,size:CGSize,scale:ChartTimeScale,gridAges:[Int],tracks:[PlotTrack],
                           mesh:PlotMesh,bands:[(Reading,Reading)],points:[Reading],selected:Reading?,
                           ceiling:Double,grid:[Double],end:Int) -> some View {
        let gridEnd = Int(cursor.rounded())
        let tiles = CPUInterval.columns(processors,latest:gridEnd,ages:gridAges)
        let rows = coreRows
        let delay = (Double(end)-cursor)/1000
        let marker = selected.map { size.width * scale.x(age:(cursor-Double($0.stamp))/1000) } ?? hover
        return ZStack {
            Canvas { ctx,size in drawUnderlay(ctx,size:size,cursor:cursor,scale:scale,grid:grid,bands:bands) }
            if style == .heatmap {
                Heatmap(columns:tiles,rows:rows,ceiling:ceiling,cursor:Double(gridEnd),scale:scale,dark:colors == .dark)
            }
            ProjectedTraces(mesh:mesh,scale:scale,delay:delay,end:end,drift:drift).allowsHitTesting(false)
            Canvas { ctx,size in drawOverlay(ctx,size:size,cursor:cursor,scale:scale,points:points,ceiling:ceiling,marker:marker) }
            if style == .heatmap && (tiles.isEmpty || unavailable) {
                Text(unavailable ? "Per-CPU readings unavailable" : "Measuring individual CPUs…")
                    .foregroundStyle(Ink.muted).padding(ui(5)).background(Ink.panel,in:Capsule())
            }
        }
        // Clip past the top and bottom edges, so a line at full or zero keeps its whole width.
        .padding(.vertical,PlotMesh.bleed).clipped().padding(.vertical,-PlotMesh.bleed)
        .contentShape(Rectangle())
        .onContinuousHover { phase in
            if case let .active(p) = phase {
                selectedID = nil
                hover = p.x
                hoverY = p.y
            } else { hover = nil; hoverY = nil }
        }
        .overlay(alignment:.topLeading) { tipDot(tracks:tracks,scale:scale,delay:delay,end:end,drift:drift) }
        .overlay(alignment:.topLeading) {
            hoverReadout(marker:marker,selected:selected,points:points,tiles:tiles,rows:rows,size:size,
                         ceiling:ceiling,cursor:cursor,gridEnd:gridEnd,scale:scale)
        }
    }
}
