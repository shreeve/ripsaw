import SwiftUI
import MetalKit

struct PlotTrack {
    let color: Color
    let isBand: Bool
    var heatmapLine = false
    var segments: [PlotSegment] = []
    var peak: Float = 0
    var tail: [CGPoint] = []

    // Follow the rendered segment crossing Now, including the clock buffer.
    func tip(scale: ChartTimeScale, delay: Double, size: CGSize) -> CGPoint? {
        // Without a width every x is equal and the crossing below is NaN, which
        // CALayer rejects by ending the app. A new view starts out that way.
        guard let last = tail.last, size.width > 0 else { return nil }
        func project(_ p:CGPoint) -> CGPoint {
            CGPoint(x:size.width * scale.x(age:p.x-delay),y:size.height * (1-p.y))
        }
        if last.x >= delay { return project(last) }
        for (p,q) in zip(tail,tail.dropFirst()) where p.x >= delay && q.x < delay {
            let a = project(p), b = project(q)
            return CGPoint(x:size.width,y:a.y+(b.y-a.y)*(size.width-a.x)/(b.x-a.x))
        }
        return nil
    }
}

// Build source geometry at telemetry cadence. Only the drawing surface
// needs to know the current backing scale, time offset and warp.
final class PlotMesh {
    let tracks: [PlotTrack]
    let cpu: Bool
    init(_ tracks:[PlotTrack], cpu:Bool) {
        self.cpu = cpu
        self.tracks = tracks.filter { !$0.segments.isEmpty }
    }

    // Draw the whole white stroke first so adjoining segments never cover
    // each other's blue centers. Both renderers use point-based widths.
    var strokeWidth: Float { cpu ? 1.95 : 1.6 }
    var outlineWidth: Float { strokeWidth + 2.4 }

    /// Room above and below the plot, in points, for a stroke centered on its edge.
    static let bleed: CGFloat = 3

    var rangeOpacity: Float { cpu ? 0.63 : 0.19 }

    func opacity(_ track:PlotTrack) -> (Float,Float) {
        return track.isBand ? Theme.current.bands : cpu ? (0.14,0.30) : (0.13,0.13)
    }
}

private final class PlotPipeline {
    static let shared = PlotPipeline()
    let device: MTLDevice
    let queue: MTLCommandQueue
    let pipeline: MTLRenderPipelineState
    let samples: Int
    /// An Apple GPU resolves the samples on the chip, so they need no memory.
    let memoryless: Bool

    private init?() {
        guard let gpu = MTLCreateSystemDefaultDevice(), let queue = gpu.makeCommandQueue() else { return nil }
        device = gpu
        self.queue = queue
        samples = gpu.supportsTextureSampleCount(4) ? 4 : 1
        memoryless = samples > 1 && gpu.supportsFamily(.apple7)
        do {
            let library = try gpu.makeLibrary(source:Self.source,options:nil)
            let desc = MTLRenderPipelineDescriptor()
            desc.vertexFunction = library.makeFunction(name:"projectTime")
            desc.fragmentFunction = library.makeFunction(name:"shadeTrack")
            desc.rasterSampleCount = samples
            let out = desc.colorAttachments[0]!
            out.pixelFormat = .bgra8Unorm
            out.isBlendingEnabled = true
            out.sourceRGBBlendFactor = .one
            out.sourceAlphaBlendFactor = .one
            out.destinationRGBBlendFactor = .oneMinusSourceAlpha
            out.destinationAlphaBlendFactor = .oneMinusSourceAlpha
            pipeline = try gpu.makeRenderPipelineState(descriptor:desc)
        } catch {
            NSLog("Ripsaw chart using Canvas: %@",String(describing:error))
            return nil
        }
    }

    // Expand strokes in screen points after pixel filtering, so their
    // thickness stays constant across the entire time axis.
    private static let source = """
    #include <metal_stdlib>
    using namespace metal;
    struct Segment { float4 a, b; };
    struct Params { float4 view, tint, style; };
    struct Vertex {
        float4 position [[position]];
        float4 color;
        float2 local;
        float2 stroke [[flat]];
    };
    vertex Vertex projectTime(uint id [[vertex_id]], uint index [[instance_id]],
                              device const Segment *segments [[buffer(0)]],
                              constant Params &p [[buffer(1)]]) {
        Segment s = segments[index];
        float2 size = p.view.xy;
        float x0 = s.a.x * p.view.z;
        float x1 = s.b.x * p.view.z;
        bool right = id >= 2;
        bool high = (id & 1) != 0;
        float2 pos;
        Vertex v;
        v.local = 0;
        v.stroke = 0;
        float alpha = 1;
        float radius = p.style.x;
        if (radius > 0) {
            float2 a = float2(x0,s.a.y)*size;
            float2 dir = float2(x1,s.b.y)*size-a;
            float len = length(dir);
            float2 unit = len > 0.00001f ? dir/len : float2(1,0);
            float r = radius + 0.5f;
            v.local = float2(right ? len+r : -r,high ? r : -r);
            v.stroke = float2(len,radius);
            pos = (a + v.local.x*unit + v.local.y*float2(-unit.y,unit.x))/size;
        } else {
            float4 point = right ? s.b : s.a;
            pos = float2(right ? x1 : x0,high ? point.y : point.z);
            alpha = mix(p.style.y,p.style.z,clamp(pos.y/max(p.style.w,0.001f),0.0f,1.0f));
        }
        v.color = float4(p.tint.rgb,alpha);
        // The surface is taller than the plot by view.w points at each end.
        pos.y = (pos.y*size.y+p.view.w)/(size.y+2*p.view.w);
        v.position = float4(2*pos-1,0,1);
        return v;
    }
    fragment float4 shadeTrack(Vertex v [[stage_in]]) {
        float alpha = v.color.a;
        if (v.stroke.y > 0) {
            float x = v.local.x-clamp(v.local.x,0.0f,v.stroke.x);
            float d = length(float2(x,v.local.y));
            float edge = max(0.001f,0.5f*fwidth(d));
            alpha *= 1-smoothstep(v.stroke.y-edge,v.stroke.y+edge,d);
        }
        return float4(v.color.rgb*alpha,alpha);
    }
    """
}

/// Lets a chart's own views follow the clock between SwiftUI updates.
struct Drift {
    let clock: ChartClock
    /// How far the live edge trails the newest reading, in seconds.
    func delay(end: Int) -> Double { (Double(end) - clock.end(at:ProcessInfo.processInfo.systemUptime))/1000 }
}

/// A view that moves on the shared tick while it has a Drift.
@MainActor
private protocol Drifting: NSView {
    func drift()
}

/// One timer for every drifting view, so they move in the same frame: 10 Hz
/// in front, 5 Hz behind another app. It runs only while a view drifts.
@MainActor
private final class Ticker {
    static let shared = Ticker()
    private let views = NSHashTable<NSView>.weakObjects()
    private var timer: Timer?
    private var skipped = false

    func set(_ view: NSView & Drifting, moving: Bool) {
        if moving { views.add(view) } else { views.remove(view) }
        if moving && timer == nil {
            let step = 1.0/10
            let next = ((Date().timeIntervalSinceReferenceDate/step).rounded(.down)+1)*step
            let timer = Timer(fire:Date(timeIntervalSinceReferenceDate:next),interval:step,repeats:true) { _ in
                MainActor.assumeIsolated { Ticker.shared.tick() }
            }
            // Common modes: the chart keeps moving while a menu is open.
            RunLoop.main.add(timer,forMode:.common)
            self.timer = timer
        }
    }

    private func tick() {
        // A view taken out of its window stops here; SwiftUI sets it again if it returns.
        for view in views.allObjects where view.window == nil { views.remove(view) }
        guard views.count > 0 else { timer?.invalidate(); timer = nil; return }
        skipped = !Presence.shared.active && !skipped
        if skipped { return }
        for case let view as Drifting in views.allObjects { view.drift() }
    }
}

/// The dot at the newest point of the top trace.
struct TipDot: NSViewRepresentable {
    let track: PlotTrack
    let scale: ChartTimeScale
    let delay: Double
    let end: Int
    let drift: Drift?
    let ring: Color
    let diameter: CGFloat

    final class Dot: NSView, Drifting {
        private let fill = CALayer(), ring = CALayer()
        private var dot: TipDot?
        override var isFlipped: Bool { true }
        override func hitTest(_ point:NSPoint) -> NSView? { nil }
        override init(frame:NSRect) {
            super.init(frame:frame)
            wantsLayer = true
            layer?.masksToBounds = false
            // The ring is centered on the circle's edge, as a stroke is.
            layer?.addSublayer(fill)
            layer?.addSublayer(ring)
        }
        required init?(coder:NSCoder) { nil }
        override func layout() { super.layout(); drift() }

        func show(_ dot:TipDot,in environment:EnvironmentValues) {
            self.dot = dot
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            let width = 1.6, outer = dot.diameter + width
            fill.bounds = CGRect(x:0,y:0,width:dot.diameter,height:dot.diameter)
            fill.cornerRadius = dot.diameter/2
            fill.backgroundColor = dot.track.color.resolve(in:environment).cgColor
            ring.bounds = CGRect(x:0,y:0,width:outer,height:outer)
            ring.cornerRadius = outer/2
            ring.borderWidth = width
            ring.borderColor = dot.ring.resolve(in:environment).cgColor
            CATransaction.commit()
            place(dot.delay)
        }
        func drift() {
            guard let dot else { return }
            place(dot.drift?.delay(end:dot.end) ?? dot.delay)
        }
        private func place(_ delay:Double) {
            guard let dot else { return }
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            let point = dot.track.tip(scale:dot.scale,delay:delay,size:bounds.size)
            fill.isHidden = point == nil
            ring.isHidden = point == nil
            if let point { fill.position = point; ring.position = point }
            CATransaction.commit()
        }
    }
    func makeNSView(context:Context) -> Dot { Dot(frame:.zero) }
    func updateNSView(_ view:Dot,context:Context) {
        view.show(self,in:context.environment)
        Ticker.shared.set(view,moving:drift != nil)
    }
}

private struct MetalPlot: NSViewRepresentable {
    let engine: PlotPipeline
    let mesh: PlotMesh
    let scale: ChartTimeScale
    let delay: Double
    let end: Int
    let drift: Drift?
    private final class Surface: MTKView, MTKViewDelegate, Drifting {
        var render: ((Surface) -> Void)?
        func drift() { if !bounds.isEmpty { draw() } }
        private var sampled: MTLTexture?

        /// The view's pass. With `memoryless` the view keeps one sample, and
        /// the others live here, in a texture with no memory behind it.
        func pass(_ engine:PlotPipeline) -> MTLRenderPassDescriptor? {
            guard let pass = currentRenderPassDescriptor, engine.memoryless,
                  let target = pass.colorAttachments[0], let screen = target.texture else { return currentRenderPassDescriptor }
            if sampled?.width != screen.width || sampled?.height != screen.height {
                let desc = MTLTextureDescriptor.texture2DDescriptor(pixelFormat:screen.pixelFormat,width:screen.width,height:screen.height,mipmapped:false)
                desc.textureType = .type2DMultisample
                desc.sampleCount = engine.samples
                desc.usage = .renderTarget
                desc.storageMode = .memoryless
                sampled = engine.device.makeTexture(descriptor:desc)
            }
            guard let sampled else { return nil }
            target.texture = sampled
            target.resolveTexture = screen
            target.loadAction = .clear
            target.storeAction = .multisampleResolve
            return pass
        }
        private var tintKey: ([Color],ColorScheme,ColorSchemeContrast)?
        private var tintCache: [SIMD4<Float>] = []
        func draw(in view:MTKView) { render?(self) }

        /// Resolving a theme color goes through AppKit on every call. Keep the
        /// tints until the colors or the appearance change, not per frame.
        func tints(_ colors:[Color], in environment:EnvironmentValues) -> [SIMD4<Float>] {
            let key = (colors,environment.colorScheme,environment.colorSchemeContrast)
            if let tintKey, tintKey == key { return tintCache }
            tintCache = colors.map { color in
                let c = color.resolve(in:environment)
                return SIMD4<Float>(c.red,c.green,c.blue,1)
            }
            tintKey = key
            return tintCache
        }
        func mtkView(_ view:MTKView,drawableSizeWillChange size:CGSize) { needsDisplay = true }
        override var isOpaque: Bool { false }
        override func hitTest(_ point:NSPoint) -> NSView? { nil }
    }
    func makeNSView(context:Context) -> MTKView {
        let view = Surface(frame:.zero,device:engine.device)
        view.isPaused = true
        view.enableSetNeedsDisplay = true
        view.delegate = view
        view.colorPixelFormat = .bgra8Unorm
        view.sampleCount = engine.memoryless ? 1 : engine.samples
        view.layer?.isOpaque = false
        view.clearColor = MTLClearColorMake(0,0,0,0)
        return view
    }

    func updateNSView(_ view:MTKView,context:Context) {
        let environment = context.environment
        (view as? Surface)?.render = { render($0,environment:environment) }
        if !view.bounds.isEmpty { view.draw() }
        if let view = view as? Surface { Ticker.shared.set(view,moving:drift != nil) }
    }

    private func render(_ view:Surface,environment:EnvironmentValues) {
        let size = view.bounds.insetBy(dx:0,dy:PlotMesh.bleed).size
        guard size.width > 0, size.height > 0,
              let pass = view.pass(engine), let drawable = view.currentDrawable,
              let command = engine.queue.makeCommandBuffer(),
              let encoder = command.makeRenderCommandEncoder(descriptor:pass) else { return }
        encoder.setRenderPipelineState(engine.pipeline)
        let width = drawable.texture.width
        // SwiftUI computed `delay` when it built this view; a tick is later.
        let delay = drift?.delay(end:end) ?? self.delay
        let viewport = SIMD4<Float>(Float(size.width),Float(size.height),1/Float(width),Float(PlotMesh.bleed))
        // One upload per surface. The command buffer retains it until the GPU
        // finishes, so resizing or switching hosts never mutates a live frame.
        var vertices = [PlotSegment]()
        var spans = [(Range<Int>,Range<Int>)]()
        vertices.reserveCapacity(mesh.tracks.reduce(0) { $0 + min($1.segments.count,width*2) })
        for track in mesh.tracks {
            let raster = PlotRaster(track.segments,pixels:width,scale:scale,delay:delay)
            let start = vertices.count
            vertices.append(contentsOf:raster.lines)
            let split = vertices.count
            vertices.append(contentsOf:raster.ranges)
            spans.append((start..<split,split..<vertices.count))
        }
        if !vertices.isEmpty {
            let buffer = vertices.withUnsafeBytes { raw in
                engine.device.makeBuffer(bytes:raw.baseAddress!,length:raw.count,options:.storageModeShared)
            }
            guard let buffer else { encoder.endEncoding(); return }
            encoder.setVertexBuffer(buffer,offset:0,index:0)
            let tints = view.tints(mesh.tracks.map(\.color),in:environment)
            for ((track,span),tint) in zip(zip(mesh.tracks,spans),tints) {
                func draw(_ range:Range<Int>,_ radius:Float,_ opacity:(Float,Float),color:SIMD4<Float>? = nil) {
                    guard !range.isEmpty else { return }
                    encoder.setVertexBufferOffset(range.lowerBound * MemoryLayout<PlotSegment>.stride,index:0)
                    let style = SIMD4<Float>(radius,opacity.0,opacity.1,track.peak)
                    var params = (viewport,color ?? tint,style)
                    encoder.setVertexBytes(&params,length:MemoryLayout.size(ofValue:params),index:1)
                    encoder.drawPrimitives(type:.triangleStrip,vertexStart:0,vertexCount:4,instanceCount:range.count)
                }
                if !track.heatmapLine { draw(span.0,0,mesh.opacity(track)) }
                draw(span.1,0,(mesh.rangeOpacity,mesh.rangeOpacity))
                if track.heatmapLine {
                    draw(span.0,mesh.outlineWidth/2,(1,1),color:SIMD4(repeating:1))
                }
                draw(span.0,mesh.strokeWidth/2,(1,1))
            }
        }
        encoder.endEncoding()
        command.present(drawable)
        command.commit()
    }
}

struct ProjectedTraces: View {
    let mesh: PlotMesh
    let scale: ChartTimeScale
    let delay: Double
    let end: Int
    let drift: Drift?
    /// Without a Metal device the traces are a Canvas, which only SwiftUI moves.
    static var canDrift: Bool { PlotPipeline.shared != nil }
    @Environment(\.displayScale) private var displayScale
    var body: some View { traces.padding(.vertical,-PlotMesh.bleed) }
    @ViewBuilder private var traces: some View {
        if let renderer = PlotPipeline.shared {
            MetalPlot(engine:renderer,mesh:mesh,scale:scale,delay:delay,end:end,drift:drift)
        } else {
            // Keep the same time mapping on machines without a Metal device.
            Canvas { ctx,size in
                let width = max(1,Int((size.width*displayScale).rounded()))
                func point(_ v:SIMD4<Float>,_ height:Float) -> CGPoint {
                    CGPoint(x:size.width*Double(v.x)/Double(width),y:PlotMesh.bleed+(size.height-2*PlotMesh.bleed)*(1-Double(height)))
                }
                for track in mesh.tracks {
                    let raster = PlotRaster(track.segments,pixels:width,scale:scale,delay:delay)
                    func paint(_ segments:[PlotSegment],_ opacity:Float,stroke:Bool) {
                        var line = Path(), fill = Path()
                        for s in segments {
                            let a = point(s.a,s.a.y), b = point(s.b,s.b.y)
                            if stroke { line.move(to:a); line.addLine(to:b) }
                            fill.move(to:a); fill.addLine(to:b)
                            fill.addLine(to:point(s.b,s.b.z)); fill.addLine(to:point(s.a,s.a.z))
                            fill.closeSubpath()
                        }
                        if !track.heatmapLine || !stroke { ctx.fill(fill,with:.color(track.color.opacity(Double(opacity)))) }
                        if stroke {
                            if track.heatmapLine {
                                ctx.stroke(line,with:.color(.white),style:StrokeStyle(lineWidth:CGFloat(mesh.outlineWidth),lineCap:.round))
                            }
                            ctx.stroke(line,with:.color(track.color),style:StrokeStyle(lineWidth:CGFloat(mesh.strokeWidth),lineCap:.round))
                        }
                    }
                    let alpha = mesh.opacity(track)
                    if track.heatmapLine { paint(raster.ranges,mesh.rangeOpacity,stroke:false) }
                    paint(raster.lines,(alpha.0+alpha.1)/2,stroke:true)
                    if !track.heatmapLine { paint(raster.ranges,mesh.rangeOpacity,stroke:false) }
                }
            }
        }
    }
}
