import SwiftUI

func workloadColor(_ band: Int?) -> Color {
    switch band {
    case 0: return Color("RSP0")
    case 1: return Color("RSP2")
    case 2: return Color("RSP3")
    case 3: return Color("RSP1")
    case 4: return .pink
    case 5: return .indigo
    default: return Ink.muted
    }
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
        percent = min(range.upperBound,max(range.lowerBound,defaults.double(forKey:ChartTimeScale.preference)))
    }

    func commit(_ value:Double) {
        let range = ChartTimeScale.range
        percent = min(range.upperBound,max(range.lowerBound,value))
        UserDefaults.standard.set(percent,forKey:ChartTimeScale.preference)
    }
}

enum CPUStyle: String { case stacked, heatmap }

enum Trace { case cpu, disk, network }

/// The clock advances the traces and resamples activity under fixed cells.
/// The trace mesh and live counters still update at the observer cadence.
struct ScrollingChart<Content: View>: View {
    let clock: ChartClock
    @ViewBuilder var content: (Double) -> Content
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.scenePhase) private var phase

    var body: some View {
        let paused = reduceMotion || !clock.running || phase == .background
        TimelineView(.animation(paused:paused)) { _ in
            let now = ProcessInfo.processInfo.systemUptime
            content(paused ? Double(clock.latest) : clock.end(at:now))
        }
    }
}

struct Plot: View {
    static let leftAxisWidth: CGFloat = 38
    static let rightAxisWidth: CGFloat = 22

    let history: History
    let mode: Trace
    let timeScale: TimeScaleSetting
    var style = CPUStyle.stacked
    var processors: [CPUInterval] = []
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
        let grid = cpu ? history.cpuGridTicks.map { 1 - Double($0) / ceiling } + [1] : [0.5,1.0]
        let end = points.last?.stamp ?? 0
        HStack(spacing:12) {
            if cpu { cpuAxis(ticks,ceiling:ceiling,alignment:.trailing).frame(width:Self.leftAxisWidth) }
            VStack(spacing:0) {
                GeometryReader { proxy in
                    let size = proxy.size
                    let scale = ChartTimeScale(percent:timeScale.percent)
                    let gridAges = style == .heatmap ? CPUInterval.gridAges(width:size.width,scale:scale) : []
                    let tracks = cpu ? cpuTracks(CPUTrend(history:history,width:size.width,scale:scale),ceiling:ceiling)
                        : rateTracks(points,ceiling:ceiling,end:end)
                    let mesh = PlotMesh(tracks,cpu:cpu)
                    let overflow = cpu ? points.filter { ($0.used ?? 0) > ceiling || ($0.system.host?.busy ?? 0) > ceiling } : []
                    let bands = cpu ? zip(points,points.dropFirst()).filter { pair in
                        (pair.0.pool.solo?.exclusive == true || pair.0.phase == "draining") && !history.breaks.contains(pair.1.id)
                    } : []
                    ScrollingChart(clock:history.clock) { cursor in
                        let gridEnd = Int(cursor.rounded())
                        let tiles = CPUInterval.columns(processors,latest:gridEnd,ages:gridAges)
                        let delay = (Double(end)-cursor)/1000
                        let marker = selected.map { size.width * scale.x(age:(cursor-Double($0.stamp))/1000) } ?? hover
                        ZStack {
                            Canvas { ctx,size in
                                let baseline = size.height
                                func x(_ r:Reading) -> CGFloat {
                                    size.width * scale.x(age:(cursor-Double(r.stamp))/1000)
                                }
                                let hairline: CGFloat = 0.6
                                for fraction in grid {
                                    // Keep the zero line inside the clipped plot.
                                    let py = min(baseline * fraction, baseline - hairline)
                                    ctx.fill(Path(CGRect(x:0,y:py,width:size.width,height:hairline)),with:.color(Ink.line))
                                }
                                if cpu {
                                    for (prev,next) in bands {
                                        if let s = prev.pool.solo {
                                            let c = s.exclusive ? Color("RSP2") : Color("RSP3")
                                            ctx.fill(Path(CGRect(x:x(prev),y:0,width:x(next)-x(prev),height:baseline)),with:.color(c.opacity(0.16)))
                                        }
                                    }
                                }
                            }
                            if style == .heatmap {
                                Heatmap(columns:tiles,ceiling:ceiling,cursor:Double(gridEnd),scale:scale,dark:colors == .dark)
                            }
                            ProjectedTraces(mesh:mesh,scale:scale,delay:delay).allowsHitTesting(false)
                            Canvas { ctx,size in
                                let baseline = size.height
                                func x(_ r:Reading) -> CGFloat {
                                    size.width * scale.x(age:(cursor-Double(r.stamp))/1000)
                                }
                                if cpu, let p = points.last?.pool {
                                    let dy = baseline * max(0,1-Double(p.budget)/ceiling)
                                    var budget = Path()
                                    budget.move(to:CGPoint(x:0,y:dy)); budget.addLine(to:CGPoint(x:size.width,y:dy))
                                    ctx.stroke(budget,with:.color(Ink.muted),style:StrokeStyle(lineWidth:1,dash:[4,5]))
                                }
                                for sample in overflow {
                                    let px = x(sample)
                                    var flag = Path()
                                    flag.move(to:CGPoint(x:px-4,y:6))
                                    flag.addLine(to:CGPoint(x:px,y:0))
                                    flag.addLine(to:CGPoint(x:px+4,y:6))
                                    flag.closeSubpath()
                                    ctx.fill(flag,with:.color(Ink.warn))
                                }
                                if mode == .cpu, let release = history.released, let duration = release.duration {
                                    let age = (cursor-Double(release.stamp))/1000
                                    let center = size.width * (scale.x(age:age)+scale.x(age:age+Double(duration)/1000))/2
                                    if center > 52 && center < size.width-52 {
                                        let badge = Path(roundedRect:CGRect(x:center-51,y:4,width:102,height:22.5),cornerRadius:12)
                                        ctx.fill(badge,with:.color(Ink.panel))
                                        ctx.stroke(badge,with:.color(Color("RSP2")),lineWidth:1)
                                        ctx.draw(Text("Solo · \(duration/1000)s").font(.system(size:11,weight:.bold)).foregroundStyle(Color("RST2")),at:CGPoint(x:center,y:15))
                                    }
                                }
                                if let marker { ctx.fill(Path(CGRect(x:marker,y:0,width:1,height:baseline)),with:.color(Ink.muted)) }
                            }
                            if style == .heatmap && (tiles.isEmpty || unavailable) {
                                Text(unavailable ? "Per-CPU readings unavailable" : "Measuring individual CPUs…")
                                    .foregroundStyle(Ink.muted).padding(5).background(Ink.panel,in:Capsule())
                            }
                        }.clipped().contentShape(Rectangle())
                        .onContinuousHover { phase in
                            if case let .active(p) = phase {
                                selectedID = nil
                                hover = p.x
                                hoverY = p.y
                            } else { hover = nil; hoverY = nil }
                        }
                        .overlay(alignment:.topLeading) {
                            // Only the marker can extend past the plot. Its center stays on the trace.
                            if cpu, let host = tracks.last, let point = host.tip(scale:scale,delay:delay,size:size) {
                                Circle().fill(host.color)
                                    .overlay(Circle().stroke(host.heatmapLine ? .white : Ink.paper,lineWidth:1.6))
                                    .frame(width:8,height:8)
                                    .position(x:point.x,y:point.y)
                                    .allowsHitTesting(false)
                            }
                        }
                        .overlay(alignment:.topLeading) {
                            if let hover = marker, hover >= 0, hover <= size.width,
                               let r = selected ?? nearest(points,hover,size.width,cursor,scale) {
                                readout(r,cell:cellDescription(tiles,at:hover,y:hoverY,size:size,
                                    ceiling:ceiling,cursor:Double(gridEnd),scale:scale))
                                    .padding(6)
                                    .background(.regularMaterial,in:RoundedRectangle(cornerRadius:6))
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
                    }.frame(height:31)
                }
            }
            if cpu { cpuAxis(ticks,ceiling:ceiling,alignment:.leading).frame(width:Self.rightAxisWidth) }
        }.font(.system(size:11)).foregroundStyle(Ink.muted)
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
            .accessibilityLabel((selected ?? points.last).map { readoutLines($0).joined(separator:", ") } ?? "No readings")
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
        .padding(.top,10)
        .padding(.bottom,31)
    }

    private func readoutLines(_ r: Reading) -> [String] {
        var lines = ["\(r.date.formatted(date:.omitted,time:.standard))  ·  \(valueText(r))"]
        if cpu, let missing = r.groups.first(where:{ $0.cpus == nil }) {
            let others = r.groups.filter { $0.cpus == nil }.count - 1
            lines.append("CPU unavailable for " + missing.label + (others > 0 ? " and \(others) more" : ""))
        }
        if cpu, let solo = r.pool.solo {
            var owner = "\(solo.title) · \(solo.label) #\(solo.id)"
            if let ms = history.observedSoloDuration(for:r) {
                owner += " · \(ms < 1000 ? "<1s" : elapsed(ms/1000)) observed"
            }
            lines.append(owner)
            if let reason = solo.why, !reason.isEmpty { lines.append(reason) }
        }
        return lines
    }

    private func cellDescription(_ tiles:[CPUInterval],at x:CGFloat,y:CGFloat?,size:CGSize,
                                 ceiling:Double,cursor:Double,scale:ChartTimeScale) -> String? {
        guard style == .heatmap, let y, selectedID == nil, size.width > 0, size.height > 0 else { return nil }
        let stamp = cursor - scale.age(x:x/size.width)*1000
        let i = Int((1-y/size.height)*ceiling)
        guard let tile = tiles.first(where:{ Double($0.start) <= stamp && Double($0.end) > stamp }) else {
            return "No per-CPU readings for this interval"
        }
        guard tile.loads.indices.contains(i) else { return nil }
        let load = tile.loads[i]
        let value = load.isFinite ? load.formatted(.percent.precision(.fractionLength(0))) + " busy" : "unavailable"
        return "CPU \(i+1) · \(value) in this interval"
    }

    private func readout(_ r: Reading,cell:String?) -> some View {
        let lines = readoutLines(r) + [cell].compactMap { $0 }
        return VStack(alignment:.leading,spacing:3) {
            ForEach(lines.indices,id:\.self) { i in Text(lines[i]).bold(i == 1) }
        }.monospacedDigit().lineLimit(1)
    }

    private func cpuTracks(_ trend: CPUTrend, ceiling: Double) -> [PlotTrack] {
        var host = PlotTrack(color:style == .heatmap ? Ink.link : Ink.muted,isBand:false,heatmapLine:style == .heatmap)
        var partial = PlotTrack(color:Ink.muted,isBand:false,partialHost:true)
        let count = style == .stacked ? 7 : 0
        var layers = (0..<count).map { PlotTrack(color:workloadColor($0),isBand:true) }
        func normalized(_ v:Double) -> Float { Float(min(1,max(0,v/ceiling))) }
        var lastHost: SIMD4<Float>?
        var lastBands = [SIMD4<Float>](repeating:.zero,count:count)
        var lastPartial = false
        var lastSubtotal: Float = 0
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
            if let busy = p.host {
                let v = SIMD4<Float>(p.age,normalized(busy),0,0)
                if !p.startsRun, let a = lastHost {
                    let segment = PlotSegment(a:a,b:v)
                    host.segments.append(segment)
                    if style == .stacked, lastPartial || p.partial {
                        if let shade = segment.partialHost(left:lastPartial ? lastSubtotal : nil,right:p.partial ? normalized(base) : nil) {
                            partial.segments.append(shade)
                        }
                    }
                }
                host.peak = max(host.peak,v.y)
                if p.age < 2.5 { host.tail.append(CGPoint(x:Double(p.age),y:Double(v.y))) }
                lastHost = v
            }
            lastSubtotal = normalized(base)
            lastPartial = p.partial
        }
        partial.peak = host.peak
        return [partial] + layers.reversed() + [host]
    }

    private func rateTracks(_ points:[Reading],ceiling:Double,end:Int) -> [PlotTrack] {
        func trace(_ color:Color,_ value:(Reading) -> Double?) -> PlotTrack {
            var track = PlotTrack(color:color,isBand:false)
            track.segments.reserveCapacity(points.count)
            var previous: SIMD4<Float>?
            for sample in points {
                guard let v = value(sample) else { previous = nil; continue }
                let point = SIMD4<Float>(Float(end-sample.stamp)/1000,Float(min(1,max(0,v/ceiling))),0,0)
                if let previous, !history.breaks.contains(sample.id) {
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
        case .disk: return [trace(Color("RSP0")) { $0.system.read_bytes_per_sec },trace(Color("RSP1")) { $0.system.write_bytes_per_sec }]
        case .network: return [trace(Color("RSP2")) { $0.system.rx_bytes_per_sec },trace(Color("RSP3")) { $0.system.tx_bytes_per_sec }]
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
            let total = r.used.map { "\(decimal($0)) pool" } ?? "Partial pool data"
            return "\(total) · \(decimal(r.system.host?.busy)) host"
        case .disk: return "\(bytes(r.system.read_bytes_per_sec)) R · \(bytes(r.system.write_bytes_per_sec)) W"
        case .network: return "\(bytes(r.system.rx_bytes_per_sec)) in · \(bytes(r.system.tx_bytes_per_sec)) out"
        }
    }
    func ceilingFor(_ rows: [Reading]) -> Double {
        if cpu { return Double(history.cpuScale) }
        var v = 1.0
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
/// CPU 1 is at the bottom. Transparent texels mean no measurement.
private struct HeatColumn {
    let image: Image?

    init(_ sample:CPUInterval,dark:Bool) {
        var bytes = [UInt8]()
        bytes.reserveCapacity(sample.loads.count*2)
        for load in sample.loads.reversed() {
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
                guard let image = HeatColumn(c,dark:dark).image else { continue }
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
