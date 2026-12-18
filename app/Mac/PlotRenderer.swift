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
        guard let last = tail.last else { return nil }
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

    private init?() {
        guard let gpu = MTLCreateSystemDefaultDevice(), let queue = gpu.makeCommandQueue() else { return nil }
        device = gpu
        self.queue = queue
        samples = gpu.supportsTextureSampleCount(4) ? 4 : 1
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

private struct MetalPlot: NSViewRepresentable {
    let engine: PlotPipeline
    let mesh: PlotMesh
    let scale: ChartTimeScale
    let delay: Double
    private final class Surface: MTKView, MTKViewDelegate {
        var render: ((Surface) -> Void)?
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
        view.sampleCount = engine.samples
        view.layer?.isOpaque = false
        view.clearColor = MTLClearColorMake(0,0,0,0)
        return view
    }

    func updateNSView(_ view:MTKView,context:Context) {
        let environment = context.environment
        (view as? Surface)?.render = { render($0,environment:environment) }
        if !view.bounds.isEmpty { view.draw() }
    }

    private func render(_ view:Surface,environment:EnvironmentValues) {
        let size = view.bounds.size
        guard size.width > 0, size.height > 0,
              let pass = view.currentRenderPassDescriptor, let drawable = view.currentDrawable,
              let command = engine.queue.makeCommandBuffer(),
              let encoder = command.makeRenderCommandEncoder(descriptor:pass) else { return }
        encoder.setRenderPipelineState(engine.pipeline)
        let width = drawable.texture.width
        let viewport = SIMD4<Float>(Float(size.width),Float(size.height),1/Float(width),0)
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
    @Environment(\.displayScale) private var displayScale
    var body: some View {
        if let renderer = PlotPipeline.shared {
            MetalPlot(engine:renderer,mesh:mesh,scale:scale,delay:delay)
        } else {
            // Keep the same time mapping on machines without a Metal device.
            Canvas { ctx,size in
                let width = max(1,Int((size.width*displayScale).rounded()))
                func point(_ v:SIMD4<Float>,_ height:Float) -> CGPoint {
                    CGPoint(x:size.width*Double(v.x)/Double(width),y:size.height*(1-Double(height)))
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
