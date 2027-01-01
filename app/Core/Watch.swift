import Foundation

struct Completion: Codable, Identifiable {
    let id: Int
    let label: String
    let total, done, failed: Int
    let result: String
    let code: Int
    var first_start_ms: Int?
    var submitted_ms: Int?
}

struct WatchFrame: Decodable {
    struct Counts: Decodable {
        let jobs, running, waiting: Int
        var groups: Int?
        var cpus: Double?
        /// While cpus is null: what the overflow's measured tasks use (v0.5.2).
        var cpus_measured: Double?
    }
    struct Row: Decodable {
        let label: String
        let jobs, running, waiting: Int
        let cpus: Double?
        let cpus_measured: Double?
        let holds: [String:Int]?
        let held: String?
        let progress: InputProgress?
        let tally: JobTally?
        let max_label: Int?
        // v0.5 feeds: the job's weight and memory need, and memory in use.
        let weight, requested_weight: Int?
        let weight_source: String?
        let memory_need_bytes, memory_p90_bytes, memory_bytes: UInt64?
        let memory_need_source: String?
        let memory_samples, memory_tasks: Int?

        var facts: FeedFacts? {
            guard let weight, weight > 0 else { return nil }
            return FeedFacts(weight:weight,requested_weight:requested_weight,weight_source:weight_source,
                             memory_need_bytes:memory_need_bytes,memory_need_source:memory_need_source,
                             memory_p90_bytes:memory_p90_bytes,memory_samples:memory_samples,
                             memory_bytes:memory_bytes,memory_tasks:memory_tasks)
        }

        func group() throws -> Group {
            var reasons = holds ?? [:]
            var remaining = waiting
            for n in reasons.values {
                guard n > 0, n <= remaining else { throw MonitorError.failure("Invalid hold count") }
                remaining -= n
            }
            if remaining > 0 { reasons[held ?? "unreported", default: 0] += remaining }
            var g = Group(label: label, jobs: jobs, live: running, queued: waiting, cpus: cpus, holds: reasons,
                          progress: progress?.valid(jobs:jobs,live:running,waiting:waiting) == true ? progress : nil)
            g.max_label = max_label.flatMap { $0 > 0 ? $0 : nil }
            g.facts = facts
            if g.progress != nil, tally?.valid == true { g.tally = tally }
            if cpus == nil { g.cpus_measured = cpus_measured }
            return g
        }
    }
    let v, seq, ts_ms: Int
    let type, pool_id: String
    let hostname, os, version, release: String?
    let pool_started_ms: Int?
    let interval_ms: Int?
    let capabilities: [String]?
    let core_classes: [CoreClass]?
    let pid, budget, max_live, sample_ms: Int?
    let balance: Double?
    let available, host_idle: Double?
    let cpu_limit: String?
    let done_total, failed_total: Int?
    let starts: UInt64?
    let accounting: String?
    let host: Host?
    let memory: Status.Memory?
    let memory_pressure: Bool?
    /// The host's memory (capability host_memory, v0.5.2). A missing field
    /// is unavailable, as everywhere in the feed: no total or available,
    /// no graph; no jobs, all memory in use is Other.
    struct HostMemory: Decodable {
        let total_bytes, available_bytes, jobs_bytes, reserved_bytes: UInt64?
    }
    let host_memory: HostMemory?
    let memory_turn: MemoryTurn?
    let disk_low: [DiskLow]?
    let label_limits, project_weights: [String:Int]?
    let max_weight: Int?
    struct Rates: Decodable {
        let disk_read_bps, disk_write_bps, net_rx_bps, net_tx_bps: UInt64?
        let disk_write_iops, disk_flush_iops: UInt64?
        let cpu_load, disk_load, disk_stall_pct: [Double]?
        let window_ms: Int?
    }
    let rates: Rates?
    /// Each logical CPU's cumulative ticks (capability cpu_ticks, v0.5.1).
    let cpu_ticks: CPUTicks?
    let disk: Status.Disk?
    let solo: Solo?
    let counts, omitted: Counts?
    let groups: [Row]?
    let job: Completion?

    func overview() throws -> Reading {
        guard let pid, let budget, let max_live, let sample_ms, let balance, starts != nil,
              let counts, let groups, groups.count <= 16, let omitted else {
            throw MonitorError.failure("Incomplete overview")
        }
        guard let omittedGroups = omitted.groups, omittedGroups >= 0, omittedGroups <= omitted.jobs,
              (omittedGroups > 0 || (omitted.jobs == 0 && omitted.running == 0 && omitted.waiting == 0)) else {
            throw MonitorError.failure("Invalid omitted totals")
        }
        var rows = try groups.map { try $0.group() }
        if omitted.jobs > 0 {
            var more = Group(label: "More jobs", jobs: omitted.jobs, live: omitted.running,
                             queued: omitted.waiting, cpus: omitted.running == 0 ? 0 : omitted.cpus,
                             holds: omitted.waiting > 0 ? ["unreported": omitted.waiting] : [:], other: true)
            if more.cpus == nil { more.cpus_measured = omitted.cpus_measured }
            rows.append(more)
        }
        var p = Pool(pid: pid, budget: budget, balance: balance, charge: Double(budget) - balance,
                     max_live: max_live, sample_ms: sample_ms, jobs: counts.jobs,
                     live: counts.running, queued: counts.waiting, starts: starts.map(String.init), solo: solo,
                     available: available, host_idle: host_idle, cpu_limit: cpu_limit, done_total: done_total, failed_total: failed_total,
                     labels: groups.count + omittedGroups)
        p.label_limits = label_limits
        p.project_weights = project_weights
        p.max_weight = max_weight
        let m = Metrics(host: host, memory_state: memory?.state ?? "unavailable", memory_guard: memory_pressure,
                        memory_cause: memory?.cause,
                        disk_mode: disk?.mode, disk_state: disk?.state, disk_waiting: disk?.waiting,
                        io_sample_ms: rates?.window_ms,
                        read_bytes_per_sec: rates?.disk_read_bps.map { Double($0) },
                        write_bytes_per_sec: rates?.disk_write_bps.map { Double($0) },
                        rx_bytes_per_sec: rates?.net_rx_bps.map { Double($0) },
                        tx_bytes_per_sec: rates?.net_tx_bps.map { Double($0) },
                        cpu_load: triple(rates?.cpu_load,max:.infinity),
                        disk_load: triple(rates?.disk_load,max:.infinity),
                        disk_stall: triple(rates?.disk_stall_pct,max:100),
                        write_iops: rates?.disk_write_iops.map { Double($0) },
                        flush_iops: rates?.disk_flush_iops.map { Double($0) })
        var system = m
        if let h = host_memory, let total = h.total_bytes, let available = h.available_bytes,
           total > 0, available <= total {
            system.memory_total = Double(total)
            system.memory_available = Double(available)
            system.memory_jobs = h.jobs_bytes.map { Double(min($0,total)) }
            system.memory_reserved = h.reserved_bytes.map { Double($0) }
        }
        system.memory_turn = memory_turn
        system.disk_low = disk_low.flatMap { $0.isEmpty ? nil : $0 }
        var sample = Reading(stream: pool_id, seq: seq, stamp: ts_ms, pool: p, groups: rows, system: system)
        sample.cpuTicks = cpu_ticks
        try sample.validate()
        return sample
    }
}

/// Three finite averages in range, or nothing.
private func triple(_ v: [Double]?, max: Double) -> [Double]? {
    guard let v, v.count == 3, v.allSatisfy({ $0.isFinite && $0 >= 0 && $0 <= max }) else { return nil }
    return v
}

enum Update {
    case hello(String, String, Int, rates: Bool = false, detail: Bool = false, release: String? = nil, started: Int? = nil, ticks: Bool = false, memory: Bool = false, cores: [CoreClass] = [])
    case reading(Reading)
    case solo(Solo?, Int)
    case finished(Completion)
    case completions([Completion])
    case gap
}

// One instance per connection. Never treat a missing field or truncated line as release.
struct Framer {
    private var bytes = Data()
    private var generation: String?
    private var previous = 0
    private var needsOverview = true

    // Copy whole lines, not single bytes: per-byte appends cost more than decoding.
    mutating func append(_ chunk: Data, receive: (Update) throws -> Void) throws {
        var rest = chunk[...]
        while let newline = rest.firstIndex(of: 10) {
            try buffer(rest[..<newline])
            try record(receive)
            rest = rest[(newline+1)...]
        }
        try buffer(rest)
    }

    private mutating func buffer(_ piece: Data) throws {
        guard bytes.count + piece.count <= 65_535 else { throw MonitorError.failure("Observer record exceeds 64 KB") }
        bytes.append(piece)
    }

    private mutating func record(_ receive: (Update) throws -> Void) throws {
        let frame = try JSONDecoder().decode(WatchFrame.self, from: bytes)
        guard frame.v == 1, frame.seq > 0, frame.ts_ms >= 0, !frame.pool_id.isEmpty else {
            throw MonitorError.failure("Unsupported observer protocol")
        }
        if frame.type == "overview" || frame.type == "solo" {
            let obj = try JSONSerialization.jsonObject(with: bytes) as? [String:Any]
            guard obj?["solo"] != nil else { throw MonitorError.failure("Missing solo field") }
            if let phase = frame.solo?.state, !Solo.phases.contains(phase) {
                throw MonitorError.failure("Unknown solo phase")
            }
        }
        bytes.removeAll(keepingCapacity: true)
        if generation == nil {
            guard frame.type == "hello", frame.seq == 1, let interval = frame.interval_ms,
                  interval > 0, interval <= 60_000 else { throw MonitorError.failure("Expected watch hello") }
            previous = 1
            generation = frame.pool_id
            try receive(.hello(frame.pool_id, frame.hostname ?? "", interval, rates: frame.capabilities?.contains("rates") == true,
                                 detail: frame.capabilities?.contains("job_detail") == true,
                                 release: frame.release, started: frame.pool_started_ms,
                                 ticks: frame.capabilities?.contains("cpu_ticks") == true,
                                 memory: frame.capabilities?.contains("host_memory") == true,
                                 cores: frame.core_classes ?? []))
            return
        }
        guard frame.pool_id == generation, frame.seq > previous, frame.seq - previous == 1 else {
            throw MonitorError.failure("Ripsaw restarted or the stream skipped a record")
        }
        guard !needsOverview || frame.type == "overview" else {
            throw MonitorError.failure("Expected an authoritative overview")
        }
        previous = frame.seq
        switch frame.type {
        case "overview":
            let value = try frame.overview()
            needsOverview = false
            try receive(.reading(value))
        case "gap":
            needsOverview = true
            try receive(.gap)
        case "solo" where !needsOverview:
            try receive(.solo(frame.solo, frame.ts_ms))
        case "job_finished" where !needsOverview:
            guard let job = frame.job else { throw MonitorError.failure("Missing run outcome") }
            try receive(.finished(job))
        case "hello": throw MonitorError.failure("Unexpected watch restart")
        default: throw MonitorError.failure("Unknown observer record")
        }
    }

    func finish() throws {
        guard bytes.isEmpty else { throw MonitorError.failure("Truncated observer record") }
    }
}

// The pointer, thumb and fill use one coordinate system. Keep the original
// grab point when dragging the thumb. A click elsewhere seeks immediately.
struct TimeScaleTrack {
    static let radius = 10.0
    private let travel: Double
    private let range = ChartTimeScale.range
    init(width:Double) { travel = max(1,width-2*Self.radius) }

    func center(_ percent:Double) -> Double {
        Self.radius + travel * (percent-range.lowerBound)/(range.upperBound-range.lowerBound)
    }

    func grabOffset(at x:Double, percent:Double) -> Double {
        let offset = x-center(percent)
        return abs(offset) <= Self.radius ? offset : 0
    }

    func percent(at x:Double, offset:Double) -> Double {
        let position = min(1,max(0,(x-offset-Self.radius)/travel))
        return range.lowerBound + position*(range.upperBound-range.lowerBound)
    }
}

/// Project real sample ages into one 15-minute chart. The live derivative
/// stays at one chart width per minute. Only the rate of deceleration changes.
struct ChartTimeScale {
    static let preference = "chartMinutePercent"
    static let defaultPercent = 50.0
    /// The slider moves in 5% steps; finer control adds nothing anyone can see.
    static let step = 5.0
    static func snapped(_ percent: Double) -> Double {
        min(range.upperBound,max(range.lowerBound,(percent/step).rounded()*step))
    }
    static let range = 20.0...80.0
    static let duration = 900.0
    private let curvature: Double
    private let detail: Double

    init(percent:Double = defaultPercent) {
        let value = min(Self.range.upperBound,max(Self.range.lowerBound,percent))
        // Extending the original formula past 48% eventually reverses time
        // at the left edge. Blend two monotone curves above that setting.
        let share = min(value,48) / 100
        detail = max(0,value-48) / (Self.range.upperBound-48)
        // For u = age / 900, distance from Now is u + 14u(1-u)/(1+ku).
        // Solve at u = 1/15 for the chosen first-minute share. k > 13
        // keeps the derivative positive even at the oldest visible sample.
        curvature = (196 / 15.0) / (share - 1 / 15.0) - 15
    }

    /// Normalized screen x. Extend the tangent past Now for buffered samples.
    func x(age:Double) -> Double {
        let u = age / Self.duration
        if u <= 0 { return 1 - 15*u }
        let base = (1-u) * (1-14*u/(1+curvature*u))
        guard detail > 0 else { return base }

        // At 80%, anchor 1m at x=0.2, 5m at 0.1 and 15m at 0.
        // Both pieces meet at 1m with slope -1/28 per minute. Blending
        // preserves the live speed and makes the slider linear in width.
        let t = age / 60
        let expanded: Double
        if t <= 1 {
            let t2 = t*t
            expanded = 1-t + t2*t2 * (1/28.0 + (0.2-1/28.0)*t)
        } else {
            expanded = (15-t) / (70 + 7.5*(t-1))
        }
        return base + detail * (expanded-base)
    }

    func age(x:Double) -> Double {
        // Invert for display resampling and inspection. Bisection avoids
        // cancellation near Now, with exact endpoints for the live marker.
        if x >= 1 { return 0 }
        if x <= 0 { return Self.duration }
        var low = 0.0, high = Self.duration
        for _ in 0..<32 {
            let mid = (low+high)/2
            if self.x(age:mid) > x { low = mid } else { high = mid }
        }
        return (low+high)/2
    }

    func ticks(width:Double) -> [Int] {
        var result = [900,0]
        // Admit major labels first. Keep ticks anchored to their actual age.
        for t in [300,60,600,15,120,30,180,5] {
            let position = x(age:Double(t))
            if result.allSatisfy({ abs(position-x(age:Double($0))) * width >= 49 }) {
                result.append(t)
            }
        }
        return result.sorted(by:>)
    }
}

/// OS counters use the same host clock as the watch. Never derive individual
/// processor activity by dividing host usage or assigning workloads to cores.
struct CPUTicks: Decodable, Sendable {
    // The overview and counter streams can drain in either order after a UI stall.
    static let cadenceMS = 250
    static let bufferCount = 128
    static let maxSkewMS = bufferCount * cadenceMS + 3500

    let stamp: Int
    let busy, idle: [UInt64]

    func interval(since old: CPUTicks) -> CPUInterval? {
        guard stamp > old.stamp, old.stamp > 0, stamp-old.stamp <= 1500,
              busy.count == idle.count, busy.count == old.busy.count,
              busy.count == old.idle.count, !busy.isEmpty else { return nil }
        let loads: [Float] = busy.indices.map { i in
            // An offline CPU reads 0 and 0 in the feed: no load either side.
            guard busy[i] >= old.busy[i], idle[i] >= old.idle[i], old.busy[i] | old.idle[i] != 0 else { return .nan }
            let work = Float(busy[i]-old.busy[i]), rest = Float(idle[i]-old.idle[i])
            return work+rest > 0 ? work/(work+rest) : .nan
        }
        return CPUInterval(start:old.stamp,end:stamp,loads:loads)
    }
}

/// The heatmap's intervals from the watch feed's cpu_ticks, for one
/// connection: each overview's ticks against the previous overview's.
struct FeedTicks {
    private var previous: CPUTicks?
    private var missing = 0
    /// Eight overviews in a row without ticks (two seconds at 250 ms): the
    /// pool cannot read them, so the viewer falls back to its own sampler.
    var absent: Bool { missing >= 8 }
    mutating func reset() { previous = nil; missing = 0 }
    mutating func add(_ ticks: CPUTicks?) -> CPUInterval? {
        guard let ticks else { previous = nil; missing += 1; return nil }
        missing = 0
        defer { previous = ticks }
        return previous.flatMap { ticks.interval(since:$0) }
    }
}

/// One kind of core on a host and its logical CPUs, numbered from 0. The
/// watch hello lists them fastest first (v0.5.13).
struct CoreClass: Decodable, Equatable, Sendable {
    let name: String
    let cpus: [Int]?
}

/// The heatmap's rows from the bottom up: the fastest kind of core first,
/// and each kind in OS order, so a CPU never changes rows.
struct CoreRows {
    let cpus: [Int]
    /// The first row of each kind after the fastest.
    let cuts: [Int]
    /// The rows of each kind, from the bottom, if there is more than one.
    var kinds: [(name: String?, rows: Range<Int>)] {
        guard !cuts.isEmpty else { return [] }
        return zip([0]+cuts,cuts+[cpus.count]).map { (names[cpus[$0]],$0..<$1) }
    }
    private let names: [String?]

    init(_ classes: [CoreClass], count: Int) {
        var cpus = [Int](), cuts = [Int](), names = [String?](repeating:nil,count:count)
        var valid = true
        for c in classes {
            guard let list = c.cpus, !list.isEmpty else { valid = false; break }
            if !cpus.isEmpty { cuts.append(cpus.count) }
            for cpu in list {
                guard names.indices.contains(cpu), names[cpu] == nil else { valid = false; break }
                names[cpu] = c.name
                cpus.append(cpu)
            }
        }
        if valid && !cuts.isEmpty {
            // One that was offline when the pool started has no kind.
            let rest = names.indices.filter { names[$0] == nil }
            if !rest.isEmpty { cuts.append(cpus.count) }
            self.cpus = cpus + rest
            self.cuts = cuts
            self.names = names
        } else {
            self.cpus = Array(0..<count)
            self.cuts = []
            self.names = Array(repeating:nil,count:count)
        }
    }

    /// The CPU in a row, as people count it: "CPU 13 · Super".
    func label(_ row: Int) -> String {
        "CPU \(cpus[row]+1)" + (names[cpus[row]].map { " · " + $0 } ?? "")
    }
}

struct CPUInterval {
    let start: Int
    var end: Int
    var loads: [Float] // 0...1 by CPU number. CoreRows orders them for display. A missing reading is NaN.

    // Pin dividers to the screen. Invert the warp once for this width
    // and zoom, then slide the measurement windows under the fixed grid.
    static func gridAges(width:Double, scale:ChartTimeScale) -> [Int] {
        guard width > 0 else { return [] }
        let count = max(1,Int((width/9).rounded()))
        return (0...count).map { Int((scale.age(x:Double($0)/Double(count))*1000).rounded()) }
    }

    static func columns(_ samples:[CPUInterval], latest:Int, ages:[Int]) -> [CPUInterval] {
        guard ages.count > 1, ages.last == 0, !samples.isEmpty else { return [] }
        let oldest = latest - ages[0]
        var edge = 1
        var columns = [CPUInterval]()
        columns.reserveCapacity(ages.count-1)
        var limit = 0, start = 0, end = 0
        var sums = [Float]()
        func finish() {
            guard end > start else { return }
            let duration = Float(end-start)
            columns.append(CPUInterval(start:start,end:end,loads:sums.map { $0/duration }))
            start = end
        }
        for sample in samples {
            if sample.start >= latest { break }
            var t = max(sample.start,oldest)
            let until = min(latest,sample.end)
            if t >= until { continue }
            if t != end || sums.count != sample.loads.count { finish() }
            while t < until {
                if start == end {
                    start = t
                    while latest - ages[edge] <= t { edge += 1 }
                    limit = latest - ages[edge]
                    sums = Array(repeating:0,count:sample.loads.count)
                }
                end = min(limit,until)
                let duration = Float(end-t)
                for i in sums.indices { sums[i] += duration * sample.loads[i] }
                if end == limit { finish() }
                t = end
            }
        }
        finish()
        return columns
    }
}

/// Display-only resampling. Work in projected points so a wider range of
/// time contributes to each stroke as the axis compresses toward the left.
struct CPUTrend {
    struct Point {
        let age: Float
        let host: Double?
        let bands: SIMD8<Double>
        let startsRun: Bool

        // Shade the space above measured work whenever the host is known.
        // The two meters can disagree, so never draw a negative band.
        func hostVertex(ceiling:Double) -> SIMD4<Float>? {
            guard let host else { return nil }
            let top = min(1,max(0,host/ceiling))
            return SIMD4(age,Float(top),Float(min(top,bands.sum()/ceiling)),0)
        }
    }

    private struct Sample {
        let x: Double
        let host: Double?
        var rates = SIMD8<Double>.zero
        var support = SIMD8<Double>(repeating:1)

        init(_ reading: Reading, x: Double) {
            self.x = x
            host = reading.system.host?.busy
            for group in reading.groups {
                let band = group.band ?? 6
                // A label with a task too new to measure has no total. Its
                // measured tasks still count: newer pools send them apart.
                if let rate = group.cpus ?? group.cpus_measured { rates[band] += max(0,rate) }
                else { support[band] = 0 }
            }
            // Several overflow workloads can share a band. Keep a measured
            // subtotal even if a sibling is missing from the same sample.
            if rates[6] > 0 { support[6] = 1 }
        }
    }

    private(set) var points = [Point]()

    init(history: History, width: Double, scale: ChartTimeScale) {
        let readings = history.values
        guard width > 0, let latest = readings.last?.stamp else { return }
        let samples = readings.map {
            Sample($0,x:width*scale.x(age:Double(latest-$0.stamp)/1000))
        }
        // Use a smooth, finite kernel before decimation. About 3 points
        // standard deviation, with a time floor at the fast-moving live end.
        let radius = max(9,width/70)
        // Integrate (1-u²)³ over each reading's footprint. This avoids
        // snapping at bucket edges as the chart moves between samples.
        func integral(_ distance: Double) -> Double {
            let u = max(-1,min(1,distance)), u2 = u*u
            return u * (1 - u2 * (1 - u2 * (0.6 - u2/7)))
        }
        var first = 0
        while first < samples.count {
            // A band with no measured sample in reach keeps its last height in
            // this run. Dropping it to zero drew a hole that a wider kernel
            // filled again as the chart scrolled. An absent label still is zero.
            var held = SIMD8<Double>.zero
            var end = first + 1
            while end < samples.count && !history.breaks.contains(readings[end].seq)
                    && (samples[end].host == nil) == (samples[first].host == nil) {
                end += 1
            }
            let startX = samples[first].x, endX = samples[end-1].x
            guard endX > startX else { first = end; continue }
            var left = first, x = startX
            while true {
                let age = scale.age(x:x/width)
                // Average over a radius in seconds that grows slowly with age
                // past the live edge,
                // until the screen radius is narrower. A moment's height then
                // changes little as it scrolls: a radius that grew faster, as
                // the axis stretches near Now, flattened fresh bumps with each
                // reading. In time, changing the warp or receiving a sample
                // cannot reshape the visible tip either.
                let screen = radius*0.01 / max(1e-9,width*(scale.x(age:age)-scale.x(age:age+0.01)))
                let seconds = 0.55 + 0.03*max(0,age-ChartClock.bufferMS/1000)
                let timed = seconds < screen
                func distance(_ i:Int) -> Double {
                    if !timed { return (samples[i].x-x)/radius }
                    return (age - Double(latest-readings[i].stamp)/1000)/seconds
                }
                func rightEdge(_ i:Int) -> Double {
                    i == end-1 ? distance(i) : (distance(i)+distance(i+1))/2
                }
                while left+1 < end && rightEdge(left) <= -1 { left += 1 }
                var weight = 0.0, busy = 0.0
                var total = SIMD8<Double>.zero, support = SIMD8<Double>.zero
                var prior = integral(left == first ? distance(first) : rightEdge(left-1))
                for i in left..<end {
                    let edge = rightEdge(i)
                    let next = integral(edge)
                    let w = max(0,next-prior)
                    prior = next
                    let sample = samples[i]
                    weight += w
                    busy += (sample.host ?? 0) * w
                    total += sample.rates * w
                    support += sample.support * w
                    if edge >= 1 { break }
                }
                if weight > 0 {
                    // Normalize each band over its measured portion only.
                    var rates = SIMD8<Double>.zero
                    for i in 0..<7 {
                        if support[i] > 0 { rates[i] = total[i] / support[i]; held[i] = rates[i] }
                        else { rates[i] = held[i] }
                    }
                    let host = samples[first].host == nil ? nil : busy/weight
                    points.append(Point(age:Float(age),host:host,bands:rates,
                                        startsRun:x == startX))
                }
                if x >= endX { break }
                if timed {
                    // Knots at fixed times, an eighth to a quarter of the radius apart, so
                    // each is the same moment in the next reading's curve; a
                    // power of two of 50 ms keeps coarser knots on finer ones.
                    // The line and its dot both interpolate this eased curve.
                    var q = 50
                    while age > 1.5 && Double(q*8) <= seconds*1000 { q *= 2 }
                    let stamp = latest - Int((age*1000).rounded())
                    let next = stamp - stamp % q + q
                    x = min(endX,width*scale.x(age:Double(latest-next)/1000))
                } else {
                    x = min(endX,x+1.5)
                }
            }
            first = end
        }
    }
}

/// Raw endpoints hold seconds before the newest sample and normalized
/// top/bottom heights. For smoothed rates, w retains the measured height
/// for the peak shading. Keep absolute timestamps out of Float.
struct PlotSegment {
    let a, b: SIMD4<Float>
}

/// Disk and network counters can repeat for several frames between updates.
/// Smooth only the display geometry, once per reading, before pixel filtering.
extension Array where Element == PlotSegment {
    func smoothedRates() -> [PlotSegment] {
        var result = [PlotSegment]()
        result.reserveCapacity(count)
        var first = startIndex
        while first < endIndex {
            // Missing counters and stream breaks end a run, even for a short gap.
            var end = first + 1
            while end < endIndex && self[end-1].b == self[end].a { end += 1 }
            var left = first
            func filtered(_ point: SIMD4<Float>) -> SIMD4<Float> {
                // A compact, symmetric kernel rounds steps without ringing.
                // Widen gradually as history compresses, capped at eight seconds
                // either side so brief bursts still register in older history.
                let radius = Swift.min(8, 1.5 + point.x / 40)
                while left < end && self[left].b.x >= point.x + radius { left += 1 }
                func kernel(_ age: Float) -> Float {
                    let u = (age - point.x) / radius
                    let w = Swift.max(0, 1 - u*u)
                    return w*w*w
                }
                // Within a run each segment starts where the last one ended,
                // so its weight there is already known.
                var sum: Float = 0, weight: Float = 0
                var ka = left < end ? kernel(self[left].a.x) : 0
                for i in left..<end {
                    let a = self[i].a, b = self[i].b
                    if a.x <= point.x - radius { break }
                    // Weight by elapsed time, so closely spaced samples do
                    // not dominate and a duplicate timestamp adds no mass.
                    let dt = a.x - b.x, kb = kernel(b.x)
                    let wa = dt * ka, wb = dt * kb
                    sum += wa*a.y + wb*b.y
                    weight += wa + wb
                    ka = kb
                }
                var p = point
                p.w = point.y
                if weight > 0 { p.y = sum / weight }
                return p
            }
            var a = filtered(self[first].a)
            for i in first..<end {
                let b = filtered(self[i].b)
                result.append(PlotSegment(a:a,b:b))
                a = b
            }
            first = end
        }
        return result
    }
}

/// Filter after the time warp, in physical pixels. Adjacent stacks integrate
/// the same shared edge. A discontinuity ends a run even within one pixel.
struct PlotRaster {
    private(set) var lines = [PlotSegment]()
    private(set) var ranges = [PlotSegment]()

    init(_ segments:[PlotSegment], pixels:Int, scale:ChartTimeScale, delay:Double) {
        guard pixels > 0 else { return }
        let width = Float(pixels)
        lines.reserveCapacity(min(segments.count, pixels * 2))
        func project(_ p:SIMD4<Float>) -> SIMD4<Float> {
            var v = p
            v.x = Float(scale.x(age:Double(p.x)-delay)) * width
            return v
        }

        var column = Column()
        var last: SIMD4<Float>?
        var previous: SIMD4<Float>?
        var projected = SIMD4<Float>.zero
        for segment in segments {
            let joined = previous == segment.a
            var a = joined ? projected : project(segment.a)
            let b = project(segment.b)
            previous = segment.b
            projected = b
            if !joined || b.x-a.x >= 1 {
                finish(&column, &last)
            }
            // A sample with room of its own keeps its exact subpixel position.
            if b.x-a.x >= 1 {
                lines.append(PlotSegment(a:a,b:b))
                if a.w > a.y || b.w > b.y {
                    ranges.append(PlotSegment(a:SIMD4(a.x,max(a.y,a.w),a.y,0),
                                              b:SIMD4(b.x,max(b.y,b.w),b.y,0)))
                }
            } else if b.x > a.x {
                let edge = a.x.rounded(.down) + 1
                if edge < b.x {
                    var split = a + (b-a) * ((edge-a.x)/(b.x-a.x))
                    split.x = edge
                    column.add(a,split)
                    emit(&column, &last)
                    a = split
                }
                column.add(a,b)
                if b.x == edge { emit(&column, &last) }
            }
        }
        finish(&column, &last)
    }

    private struct Column {
        var start = SIMD4<Float>.zero
        var end = SIMD4<Float>.zero
        var integral = SIMD4<Float>.zero
        var low: Float = 0
        var high: Float = 0
        var active = false

        mutating func add(_ a:SIMD4<Float>, _ b:SIMD4<Float>) {
            if !active {
                active = true
                start = a
                low = a.y
                high = max(a.y,a.w)
                integral = .zero
            }
            end = b
            low = min(low,b.y)
            high = max(high,b.y,b.w)
            integral += (a+b) * ((b.x-a.x)*0.5)
        }
    }

    private mutating func emit(_ column:inout Column, _ last:inout SIMD4<Float>?) {
        guard column.active else { return }
        let a = column.start, b = column.end
        var center = column.integral / (b.x-a.x)
        center.x = (a.x+b.x)*0.5
        lines.append(PlotSegment(a:last ?? a,b:center))
        // The mean alone would erase brief peaks. Keep the actual vertical
        // extent as a translucent strip, without thick outlines on each spike.
        if column.high > column.low {
            ranges.append(PlotSegment(a:SIMD4(a.x,column.high,column.low,0),
                                      b:SIMD4(b.x,column.high,column.low,0)))
        }
        last = center
        column.active = false
    }

    private mutating func finish(_ column:inout Column, _ last:inout SIMD4<Float>?) {
        emit(&column, &last)
        if let point = last {
            lines.append(PlotSegment(a:point,b:column.end))
            last = nil
        }
    }
}

/// Map local monotonic time to the observer's clock. Keep a small buffer of
/// real samples to draw through network jitter, never project beyond the newest.
struct ChartClock {
    // Let the full 550 ms filter and its next 50 ms knot settle before
    // display, even just before the next reading drawn, half a second on.
    static let bufferMS = 1150.0
    private var origin: Double?
    private var correction = 0.0
    private var lastArrival: TimeInterval?
    private(set) var latest = 0

    mutating func receive(stamp: Int, uptime: TimeInterval) {
        let proposed = Double(stamp) - 1000 * uptime
        if let origin, let lastArrival, uptime > lastArrival, abs(origin - proposed) < 1500 {
            // Limit drift correction to 2% of elapsed time. Packet jitter
            // must not reset the scroll position or move the graph backwards.
            let current = origin + correction * (uptime - lastArrival)
            self.origin = current
            correction = min(20,max(-20,(proposed-current)*4))
        } else {
            origin = proposed
            correction = 0
        }
        latest = stamp
        lastArrival = uptime
    }

    mutating func stop() { origin = nil; lastArrival = nil }
    var running: Bool { origin != nil }

    func end(at uptime: TimeInterval) -> Double {
        guard let origin, let lastArrival else { return Double(latest) }
        let drift = correction * (uptime - lastArrival)
        return min(Double(latest), origin + drift + uptime * 1000 - Self.bufferMS)
    }

    /// The live edge of a chart that steps with each reading instead of
    /// scrolling. It keeps the same buffer: per-CPU ticks often trail their
    /// overview by a reading, so an edge at the newest one leaves the last
    /// heatmap cell short every time they do.
    var settled: Double { running ? Double(latest) - Self.bufferMS : Double(latest) }
}

// An initial overview may arrive long after solo access was granted. The
// first launch is a separate timestamp and can follow the grant by seconds.
struct SoloTimer {
    enum Origin { case exclusive, launch }
    let origin: Origin
    let start: Int

    func clock(at stamp:Int) -> String { duration(max(0,stamp-start)/1000) }

    func banner(at stamp:Int) -> String {
        (origin == .exclusive ? "Exclusive for " : "Running solo for ") + clock(at:stamp)
    }
}

struct History {
    private(set) var clock = ChartClock()
    // A short sampling window can produce an outlier. Keep the time series
    // readable: the chart clamps it at the top without changing the reading.
    private(set) var cpuScale = 1

    // Labels anyone can explain. If a round step divides the CPU count,
    // count up from 0 (on the baseline) in at most six steps. Otherwise count
    // down from the CPU count, and label the baseline 0 only when the lowest
    // label sits more than half a step above it.
    var cpuTicks: [Int] {
        let top = Swift.max(1,cpuScale)
        if let s = ([1,2,5,10,20,25,50,100] + [4,8,12,16,24,40]).first(where:{ top % $0 == 0 && top / $0 <= 6 }) {
            return Array(stride(from:0,through:top,by:s))
        }
        let s = [1,2,4,5,10,20,25,50,100].first { (top + $0 - 1) / $0 <= 6 } ?? (top + 5) / 6
        let down = Array(stride(from:top,to:0,by:-s).reversed())
        return 2 * down[0] > s ? [0] + down : down
    }

    // A gridline on every label. The baseline is always drawn.
    var cpuGridTicks: [Int] { cpuTicks.first == 0 ? cpuTicks : [0] + cpuTicks }
    private(set) var values: [Reading] = []
    /// How many of the oldest readings are slimmed.
    private var slimmed = 0
    /// Readings that follow a gap, by seq. A new stream starts a new History.
    private(set) var breaks = Set<Int>()
    private var starts: [(count: UInt64, time: TimeInterval)] = []
    private var interrupted = false
    private(set) var observedSince: Int?
    private(set) var soloTimer: SoloTimer?
    private(set) var released: (label: String, stamp: Int, resumed: Bool, duration: Int?)?
    struct Phase: Identifiable {
        let id: Int
        let stamp: Int
        let owner: Solo?
        let gap: Bool
        var resumed = false
    }
    private(set) var phases: [Phase] = []
    private var phaseID = 0
    private var lastSolo: Solo?
    private var postReleaseStarts: UInt64?

    mutating func gap() {
        if let previous = values.last, !interrupted {
            phaseID += 1
            phases.append(Phase(id:phaseID,stamp:max(previous.stamp,phases.last?.stamp ?? 0),owner:nil,gap:true))
        }
        clock.stop()
        interrupted = true
        soloTimer = nil
        observedSince = nil
        lastSolo = nil
        starts.removeAll()
        released = nil
        postReleaseStarts = nil
    }

    // Active and Ending belong to the same exclusive interval. A gap
    // ends our observation even if the same owner appears on reconnect.
    func observedSoloDuration(for sample: Reading) -> Int? {
        guard let solo = sample.pool.solo, solo.exclusive else { return nil }
        func matches(_ phase: Phase) -> Bool {
            phase.owner?.id == solo.id && phase.owner?.exclusive == true
        }
        guard let index = phases.lastIndex(where:{ $0.stamp <= sample.stamp && matches($0) }) else { return nil }
        var start = index, end = index + 1
        while start > 0 && matches(phases[start-1]) { start -= 1 }
        while end < phases.count && matches(phases[end]) { end += 1 }
        let stop = end < phases.count ? phases[end].stamp : values.last?.stamp ?? sample.stamp
        guard stop >= sample.stamp else { return nil }
        return stop - phases[start].stamp
    }

    mutating func transition(_ solo: Solo?, at stamp: Int) {
        let continuous = !phases.isEmpty && phases.last?.gap != true
        if !continuous || solo?.id != lastSolo?.id || solo?.state != lastSolo?.state {
            phaseID += 1
            phases.append(Phase(id:phaseID,stamp:stamp,owner:solo,gap:false))
            if phases.count > 4096 { phases.removeFirst() }
        }
        if solo?.exclusive == true {
            if lastSolo?.id != solo?.id || lastSolo?.exclusive != true {
                observedSince = stamp
                soloTimer = continuous ? SoloTimer(origin:.exclusive,start:stamp) : nil
            }
            released = nil
            postReleaseStarts = nil
        } else {
            if let old = lastSolo, old.exclusive {
                released = (old.label, stamp, false, observedSince.map { max(0,stamp-$0) })
                postReleaseStarts = nil
            }
            observedSince = nil
            soloTimer = nil
        }
        lastSolo = solo
    }

    mutating func add(_ frame: Reading, uptime: TimeInterval) -> Reading {
        var r = frame
        if let prior = values.last {
            if prior.stream != r.stream || prior.pool.pid != r.pool.pid || r.stamp < prior.stamp {
                self = History()
            } else if r.stamp - prior.stamp > 3500 { gap() }
        }
        // Keep each surviving workload's color when rows arrive or finish.
        // A neutral band combines overflow, without attributing it to a label.
        let priorBands = Dictionary(uniqueKeysWithValues:(values.last?.groups ?? []).compactMap { g in
            g.band.map { (g.id,$0) }
        })
        var available = Set(0..<6)
        for i in r.groups.indices {
            if let band = priorBands[r.groups[i].id], available.remove(band) != nil {
                r.groups[i].band = band
            }
        }
        for i in r.groups.indices where r.groups[i].band == nil {
            let band = r.groups[i].other == true ? 6 : available.min() ?? 6
            r.groups[i].band = band
            available.remove(band)
        }
        cpuScale = max(cpuScale,r.pool.budget,r.system.host?.cpus ?? 0)
        clock.receive(stamp:r.stamp,uptime:uptime)
        if interrupted { breaks.insert(r.seq); interrupted = false }
        transition(r.pool.solo, at: r.stamp)
        // Cache the owner's confirmed start across retries and label merges.
        if soloTimer == nil, let owner = r.pool.solo, owner.exclusive,
           let group = r.groups.first(where:{ $0.label == owner.label && $0.progress?.job_id == owner.id }),
           let start = group.progress?.first_start_ms, start > 0, start <= r.stamp {
            soloTimer = SoloTimer(origin:.launch,start:start)
        }
        if let text = r.pool.starts, let count = UInt64(text) {
            // Average over a short rolling window so bursty launches don't
            // alternate between a spike and zero on every quarter-second tick.
            if let last = starts.last, count < last.count || uptime <= last.time { starts.removeAll() }
            while starts.count > 1 && starts[1].time <= uptime - 3 { starts.removeFirst() }
            if let first = starts.first, uptime - first.time >= 0.5 {
                r.pool.starts_per_sec = Double(count - first.count) / (uptime - first.time)
            }
            starts.append((count,uptime))
            if released != nil && postReleaseStarts == nil { postReleaseStarts = count }
            if let mark = postReleaseStarts, count > mark, r.pool.solo == nil, r.pool.live > 0 {
                if !phases.isEmpty { phases[phases.count-1].resumed = true }
                released?.resumed = true
            }
        } else { starts.removeAll() }
        if let release = released, r.stamp - release.stamp > 15_000 { released = nil }
        while phases.count > 1 && phases[1].stamp < r.stamp-900_000 { phases.removeFirst() }
        // Only the caller wants the ticks. pace(for:) looks back 60 s at each
        // run's progress; nothing older needs it.
        var kept = r
        if kept.cpuTicks != nil { kept.cpuTicks = nil }
        values.append(kept)
        while values.count > 3601 || (values.first?.stamp ?? r.stamp) < r.stamp - 900_000 {
            breaks.remove(values.removeFirst().seq)
            slimmed = max(0,slimmed-1)
        }
        while slimmed < values.count && values[slimmed].stamp < r.stamp - 65_000 {
            values[slimmed].slim()
            slimmed += 1
        }
        return r
    }
}

extension History {
    /// Spans with no readings: the feed dropped, or readings stopped for
    /// more than 3.5 s. Each runs from the last reading before to the first after.
    var dataGaps: [(start: Int, end: Int)] {
        guard !breaks.isEmpty else { return [] }
        return values.indices.dropFirst().compactMap { i in
            breaks.contains(values[i].seq) ? (values[i-1].stamp, values[i].stamp) : nil
        }
    }

    /// How often figures change, and the window redraws for them.
    static let textMS = 500

    /// A figure for text: the mean of about the last 2 s of readings, as of
    /// the latest half-second boundary. It changes at most twice a second and
    /// doesn't jump with each 250 ms reading. The chart keeps every sample.
    func steady(_ value:(Reading) -> Double?) -> Double? {
        guard let latest = values.last else { return nil }
        let end = latest.stamp - latest.stamp % Self.textMS
        var sum = 0.0, n = 0
        for r in values.reversed() where r.stamp <= end {
            if r.stamp <= end - 2000 { break }
            if let v = value(r) { sum += v; n += 1 }
            if breaks.contains(r.seq) { break }
        }
        return n > 0 ? sum / Double(n) : value(latest)
    }

    /// A label's CPUs for text, smoothed like every other figure. The feed
    /// sends none while any of the label's tasks is new and unmeasured, which
    /// is most of the time for short tasks. Then this is the last full
    /// reading from the past minute, and `cpusEstimated` says so.
    func steadyCPUs(_ group:Group) -> Double? {
        func cpus(_ r: Reading) -> Double? { r.groups.first { $0.id == group.id }?.cpus }
        if let v = steady(cpus) { return v }
        if let m = group.cpus_measured, m > 0 { return steady { r in r.groups.first { $0.id == group.id }.flatMap { $0.cpus ?? $0.cpus_measured } } ?? m }
        guard let end = values.last?.stamp else { return nil }
        for r in values.reversed() {
            if r.stamp < end - 60_000 { break }
            if let v = cpus(r) { return v }
            if breaks.contains(r.seq) { break }
        }
        return nil
    }

    /// The latest reading has no CPU figure for this label, so the text shows an earlier one.
    func cpusEstimated(_ group:Group) -> Bool {
        group.cpus == nil && group.live > 0 && steadyCPUs(group) != nil
    }


    // Estimate from a continuous window for one submission. Aggregated labels
    // can gain or lose members, so their apparent slope is not a throughput.
    func pace(for group:Group) -> (rate: Double, eta: Int?)? {
        guard !interrupted, let end = values.last?.stamp,
              let p = group.progress, let id = p.job_id, p.withdrawn == 0,
              group.live > 0 else { return nil }
        let completed = p.completed
        var span = 0, delta = 0, lastChange = Int.max
        for row in values.reversed() {
            let age = end - row.stamp
            guard age <= 60_000, let prior = Self.progress(ofJob:id,in:row),
                  prior.job_id == id, prior.total == p.total, prior.withdrawn == 0,
                  prior.done <= p.done, prior.failed <= p.failed else { break }
            span = age
            delta = completed - prior.completed
            if delta > 0 { lastChange = min(age,lastChange) }
            if breaks.contains(row.seq) { break }
        }
        guard span >= 10_000, delta >= 3, lastChange <= 15_000 else { return nil }
        let rate = 1000 * Double(delta) / Double(span)
        let seconds = Double(p.total - completed) / rate
        // A few remaining parallel tasks may finish in any order.
        let eta = group.queued > 0 && seconds < Double(Int.max) ? max(1,Int(ceil(seconds))) : nil
        return (rate,eta)
    }

    // The owner's line below the bar: "48m 46s elapsed · 34s average", with "~17m 50s left" at the right.
    // Any part that is unknown is left out rather than shown as a dash.
    /// A job's progress in a reading, whether it has a row or sits in a label's list.
    static func progress(ofJob id:Int, in r:Reading) -> InputProgress? {
        for g in r.groups {
            if g.progress?.job_id == id { return g.progress }
            if let m = g.progress?.jobs?.first(where:{ $0.job_id == id }) { return m }
        }
        return nil
    }

    func timing(for group:Group) -> RowTiming? {
        guard let stamp = values.last?.stamp else { return nil }
        var row = RowTiming()
        let outlook = outlook(for:group)
        if let outlook {
            if group.live == 0 && group.queued > 0 { row.held = true; row.facts.append(outlook) }
            else if outlook.hasPrefix("~") { row.left = outlook }
            else if !outlook.hasPrefix("estimate") { row.facts.append(outlook) }
        }
        if let text = Self.elapsed(group,at:stamp) { row.facts.append(text) }
        if let avg = averageTask(for:group) {
            row.facts.append((avg.estimated ? "~" : "") + taskTime(avg.seconds) + " average")
        }
        return row.facts.isEmpty && row.left == nil ? nil : row
    }

    /// "6m 47s elapsed" since a run or a job of known size started. Several
    /// runs of a job without one have no shared start: "longest running 6m 47s".
    static func elapsed(_ group:Group, at stamp:Int) -> String? {
        let p = group.progress
        if group.tasks.declared {
            return group.tally?.first_start_ms.flatMap { $0 > 0 && stamp >= $0 ? duration((stamp-$0)/1000) + " elapsed" : nil }
        }
        if p?.job_id != nil {
            return p?.first_start_ms.flatMap { $0 > 0 ? duration((stamp-$0)/1000) + " elapsed" : nil }
        }
        return p?.oldest_start_ms.flatMap { $0 > 0 && stamp >= $0 && group.live > 0 ? "longest running " + duration((stamp-$0)/1000) : nil }
    }

    /// The ETA, or why there is none: too few finishes, or what holds the work.
    /// A label with several jobs gets no estimate: its slope is not a throughput.
    func outlook(for group:Group) -> String? {
        // The hold names the cause; the server's waiting_for_cpu covers any hold.
        if group.live == 0 && group.queued > 0 { return group.waitText }
        let tasks = group.tasks
        if tasks.declared, let total = tasks.total {
            // One run's estimate says nothing about the job: use the job's own pace.
            let open = total - tasks.done - tasks.cancelled
            guard let stamp = values.last?.stamp, let start = group.tally?.first_start_ms, start > 0, stamp > start,
                  tasks.done >= 5, open > group.live else { return nil }
            let seconds = Double(stamp - start) / 1000 / Double(tasks.done) * Double(open)
            return seconds < 1e9 ? etaText(Int(seconds.rounded(.up))) : nil
        }
        // Five finishes never come for a job with five tasks or fewer.
        let small = (group.progress?.total ?? 0) <= 5
        if let p = group.progress, p.eta_reason == "too_few" && small { return nil }
        if let text = group.progress?.serverETA { return text }
        guard let p = group.progress, p.job_id != nil, group.live > 0 else { return nil }
        if let eta = pace(for:group)?.eta { return etaText(eta) }
        return p.completed < 5 && group.queued > 0 && !small ? "estimate after 5 finish" : nil
    }

    /// Average task time. Prefer the server's sums over finished tasks.
    /// Otherwise Little's law: running ÷ finish rate, true in steady state.
    /// Never 1 ÷ rate, which is the gap between finishes.
    func averageTask(for group:Group) -> (seconds: Double, estimated: Bool)? {
        if let s = group.progress?.averageTask { return (s,false) }
        guard let pace = pace(for:group), pace.rate > 0, group.live > 0 else { return nil }
        return (Double(group.live) / pace.rate, true)
    }

    /// Why a label's waiting tasks wait, in full sentences that name the
    /// solo owner and what it waits for. Nil when nothing waits.
    func blocker(for group:Group, host:String) -> String? {
        guard let r = values.last, group.queued > 0 else { return nil }
        let place = host.isEmpty ? "this host" : host
        func running(_ g:Group) -> String {
            if let p = g.progress, let id = p.job_id {
                let since = p.first_start_ms.map { ", running " + duration(Swift.max(0,r.stamp-$0)/1000) } ?? ""
                return "\(g.label) (run \(id)\(since))"
            }
            return "\(g.label) (" + taskCount(g.jobs,"run") + ", \(g.live.formatted()) running)"
        }
        func solo(_ s:Solo, own:Bool) -> String {
            let who = own ? "It" : "Blocked: \(s.label) (run \(s.id))"
            switch s.state {
            case "waiting":
                return who + " wants \(place) to itself and lets other runs take " + (s.ordinary_turns.map { taskCount($0,"more turn") } ?? "a turn") + " first."
            case "interlude":
                return who + " waits for the interlude" + (s.interludeLeft.map { " (\($0))" } ?? "") + " so other work can run, then wants \(place) to itself."
            case "draining":
                // Jobs with running tasks, from single-job rows and label lists.
                var busy = [(id:Int,label:String)]()
                for g in r.groups {
                    if let id = g.progress?.job_id, g.live > 0 { busy.append((id,g.label)) }
                    for m in g.progress?.jobs ?? [] where (m.running ?? 0) > 0 { if let id = m.job_id { busy.append((id,g.label)) } }
                }
                busy.removeAll { $0.id == s.id }
                if let id = s.oldest_job {
                    let name = busy.first { $0.id == id }.map { $0.label + " " } ?? ""
                    let age = s.oldest_start_ms.map { ", running " + duration(Swift.max(0,r.stamp-$0)/1000) } ?? ""
                    let others = busy.filter { $0.id != id }.count
                    return who + " is waiting for \(name)(run \(id)\(age))" +
                        (others > 0 ? " and \(others) other running " + (others == 1 ? "run" : "runs") : "") +
                        " to finish, then runs alone on \(place)."
                }
                let groups = r.groups.filter { $0.live > 0 && $0.label != s.label }
                var names = groups.prefix(3).map(running)
                if groups.count > 3 { names.append(taskCount(groups.count-3,"more job")) }
                if names.isEmpty, let n = s.draining { names = [taskCount(n,"running task")] }
                let list = names.count > 1 ? names.dropLast().joined(separator:", ") + " and " + names.last! : names.first ?? "running tasks"
                return who + " is waiting for \(list) to finish, then runs alone on \(place)."
            default:
                return who + " has \(place) to itself" + (soloTimer.map { " (for \($0.clock(at:r.stamp)))" } ?? "") + "."
            }
        }
        let lines = group.holds.keys.sorted().map { reason -> String in
            let s = r.pool.solo
            switch reason {
            case _ where soloHoldRun(reason) != nil && s != nil: return solo(s!, own:false)
            case "draining other tasks" where s != nil, "waiting for ordinary jobs" where s != nil, "interlude" where s != nil: return solo(s!, own:true)
            case "cpu":
                let spare = r.pool.spare
                return "Waiting for CPU: " + String(format:"%.1f",spare).replacingOccurrences(of:"-",with:"−") + " of \(r.pool.budget) free; a task starts at 1.0."
            default:
                let words = waitWords(reason)
                return words.prefix(1).uppercased() + words.dropFirst() + "."
            }
        }
        return lines.isEmpty ? nil : lines.joined(separator:"\n")
    }
}

/// The line under a row's bar. `facts` are in order of importance, so a
/// narrow row drops them from the end; `left` is the time left, at the right.
struct RowTiming: Equatable {
    var facts: [String] = []
    var left: String?
    /// Nothing runs and the first fact says why.
    var held = false
    var text: String { (facts + [left].compactMap { $0 }).joined(separator:" · ") }
}

/// "no data from pup 9:12 PM–9:15 PM": a dropped feed, named, not a blank hole.
func gapLabel(host: String, start: Int, end: Int) -> String {
    func clock(_ ms: Int) -> String { Date(timeIntervalSince1970:Double(ms)/1000).formatted(date:.omitted,time:.shortened) }
    let from = clock(start), to = clock(end)
    return "no data from " + (host.isEmpty ? "this host" : host) + " " + (from == to ? from : from + "–" + to)
}
