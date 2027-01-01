import Foundation

// The Overview popover: one summary card per configured host, built from the
// History each host's feed already keeps. Views only draw what this computes.

func balance(_ n: Double) -> String {
    // Rounding must never imply that a whole CPU is available.
    if n < 1 && n >= 0.95 { return "<1" }
    return String(format:"%+.1f",abs(n) < 0.05 ? 0 : n).replacingOccurrences(of:"-",with:"−")
}

/// A byte rate in at most three digits: "41 KB/s", "139 MB/s", "1.2 GB/s".
/// A value that would round to 1000 moves to the next unit instead.
func bytes(_ v: Double?) -> String {
    guard let v else { return "—" }
    if v < 999.5 { return String(format:"%.0f B/s", max(0,v)) }
    var n = v
    for unit in ["KB","MB","GB","TB"] {
        n /= 1000
        if n < 9.95 { return String(format:"%.1f %@/s", n, unit) }
        if n < 999.5 || unit == "TB" { return String(format:"%.0f %@/s", n, unit) }
    }
    return "—"
}

/// The headline figure: never more than the host's idle CPUs.
func shownAvailable(spare: Double, idle: Double?) -> Double { idle.map { min(spare,$0) } ?? spare }
func shownAvailable(_ h: History, _ r: Reading) -> Double {
    let idle = r.system.host.map { host in min(Double(host.cpus),max(0,h.steady { $0.system.host?.idle } ?? host.idle)) }
    return shownAvailable(spare:h.steady { $0.pool.spare } ?? r.pool.spare,idle:idle)
}

/// A count for a small card: grouped up to 99,999, then "142K", "1.2M".
func compactCount(_ n: Int) -> String {
    if n <= 99_999 { return n.formatted() }
    if n < 999_500 { return "\(Int((Double(n)/1000).rounded()))K" }
    let m = Double(n)/1e6
    return m < 9.95 ? String(format:"%.1fM",m) : "\(Int(m.rounded()))M"
}

/// How long ago, short: "just now", "40s ago", "4 min ago", "2 h ago", "3 d ago".
func ago(_ seconds: Int) -> String {
    let s = max(0,seconds)
    if s < 5 { return "just now" }
    if s < 60 { return "\(s)s ago" }
    if s < 3600 { return "\(s/60) min ago" }
    if s < 86400 { return "\(s/3600) h ago" }
    return "\(s/86400) d ago"
}

private func sentence(_ s: String) -> String { s.prefix(1).uppercased() + s.dropFirst() }

/// A health chip. Calm chips stay gray with a green dot; only trouble is colored.
struct HostChip: Equatable {
    enum Tone { case calm, quiet, warn, bad }
    let text: String
    let tone: Tone

    /// Follows the server's own disk state. The app adds no threshold.
    static func disk(_ m: Metrics) -> HostChip {
        switch m.disk_state {
        case "normal"?, "idle"?: return HostChip(text:"Disk ok",tone:.calm)
        case "pressure"?:
            if m.disk_mode == "auto", let n = m.disk_waiting, n > 0 {
                return HostChip(text:"Disk busy · \(compactCount(n)) wait",tone:.warn)
            }
            return HostChip(text:"Disk busy",tone:.warn)
        default: return HostChip(text:"Disk —",tone:.quiet)
        }
    }

    /// Follows the memory guard first, then the memory reading.
    static func memory(_ m: Metrics) -> HostChip {
        if m.memory_guard == true {
            return m.memory_cause == "out-of-memory kill" ? HostChip(text:"Out of memory",tone:.bad)
                : HostChip(text:"Memory · work held",tone:.bad)
        }
        switch m.memory_state {
        case "normal": return HostChip(text:"Memory ok",tone:.calm)
        case "warning", "high", "critical": return HostChip(text:"Memory tight",tone:.warn)
        default: return HostChip(text:"Memory —",tone:.quiet)
        }
    }

    static func failures(_ n: Int) -> HostChip? {
        n > 0 ? HostChip(text:"\(compactCount(n)) failed in 15 min",tone:.bad) : nil
    }
}

/// The one line that says why work waits.
struct HoldLine: Equatable {
    let text: String
    /// A host-wide guard holds all new work.
    let severe: Bool

    /// Shown only when work waits and either CPUs are free or a host-wide
    /// guard holds it: the line answers "why wait with CPUs free?".
    static func make(_ r: Reading, free: Double) -> HoldLine? {
        guard r.pool.queued > 0 else { return nil }
        if r.system.memory_guard == true {
            let cause = r.system.memory_cause == "out-of-memory kill" ? "out-of-memory kill" : "memory is tight"
            return HoldLine(text:"Work held: " + cause,severe:true)
        }
        guard free >= 1 else { return nil }
        var holds = [String:Int]()
        for g in r.groups { for (k,n) in g.holds { holds[k,default:0] += n } }
        let known = holds.filter { !["","unreported"].contains($0.key) }
        let top = (known.isEmpty ? holds : known).max { $0.value != $1.value ? $0.value < $1.value : $0.key > $1.key }
        return HoldLine(text:sentence(waitWords(top?.key ?? "")),severe:false)
    }
}

/// The CPU split now, smoothed like the side panel. Jobs + Other + Idle = CPUs.
struct CPUNow: Equatable {
    let cpus: Int
    let jobs: Double?
    let other, idle: Double
    /// Host busy as a fraction of its CPUs.
    let busy: Double
    /// Jobs is a lower bound: some task is too new to measure.
    var estimated = false

    /// Every group counts: a group with a task too new to measure adds what
    /// its measured tasks use, so Jobs is a lower bound, never a group short.
    static func make(_ h: History, _ r: Reading) -> CPUNow? {
        guard let host = r.system.host, host.cpus > 0 else { return nil }
        let steady = h.steady
        let cpus = Double(host.cpus)
        let usage = (steady { $0.system.host?.busy } ?? host.busy) / cpus
        let exact = r.used != nil
        let pool = (exact ? steady { $0.used } : steady { $0.used ?? $0.usedAtLeast }) ?? r.usedAtLeast
        let idle = (min(cpus,max(0,steady { $0.system.host?.idle } ?? host.idle)) * 10).rounded() / 10
        let jobs = (min(cpus - idle,max(0,pool)) * 10).rounded() / 10
        return CPUNow(cpus:host.cpus,jobs:jobs,other:max(0,cpus - idle - jobs),idle:idle,busy:min(1,max(0,usage)),
                      estimated:!exact)
    }

    /// One reading's Jobs, unsmoothed, by the same rule: every group's
    /// figure or measured part, at most the host's busy CPUs.
    static func jobs(_ r: Reading) -> (cpus: Double, estimated: Bool) {
        let pool = max(0,r.used ?? r.usedAtLeast)
        guard let host = r.system.host, host.cpus > 0 else { return (pool,r.used == nil) }
        return (min(pool,max(0,min(Double(host.cpus),host.busy))),r.used == nil)
    }
}

/// Jobs' CPUs as every view writes them: "~" before a lower bound.
func jobsCPUText(_ cpus: Double?, estimated: Bool) -> String {
    guard let cpus else { return "—" }
    return (estimated ? "~" : "") + String(format:"%.1f",cpus)
}

/// The memory split now, smoothed like the CPU split. Jobs + Other + Free
/// = physical memory. Free is what new work can use; reserved is what
/// running tasks may still grow into, which can exceed free.
struct MemoryNow: Equatable {
    let total, jobs, other, free, reserved: Double
    /// False when the pool did not report Ripsaw's share: Other is then all memory in use.
    var jobsKnown = true

    /// Set aside beyond what is free: new work with a memory need waits.
    var short: Double { max(0,reserved - free) }

    static func make(_ h: History, _ r: Reading) -> MemoryNow? {
        guard let total = r.system.memory_total, total > 0, r.system.memory_available != nil else { return nil }
        let free = min(total,max(0,h.steady { $0.system.memory_available } ?? r.system.memory_available ?? 0))
        // macOS footprints count compressed pages at full size, and shared
        // pages once per task: the sum can pass what is in use.
        let jobs = min(total - free,max(0,h.steady { $0.system.memory_jobs } ?? r.system.memory_jobs ?? 0))
        let reserved = max(0,r.system.memory_reserved ?? 0)
        return MemoryNow(total:total,jobs:jobs,other:max(0,total - free - jobs),free:free,reserved:reserved,
                         jobsKnown:r.system.memory_jobs != nil)
    }
}

/// A sparkline on linear time over the last 15 minutes. x runs 0…1, left to
/// right; `a` and `b` stack (Jobs, Other) or `b` is zero (a byte rate).
struct Spark: Equatable {
    struct Point: Equatable { let x, a, b: Double }
    static let window = 900_000.0
    /// Runs of points; an empty bucket ends a run, so gaps stay empty.
    var runs: [[Point]] = []
    var last: Point? { runs.last?.last }
    var peak: Double { runs.joined().map { $0.a + $0.b }.max() ?? 0 }
    var isEmpty: Bool { runs.isEmpty }

    static func make(_ values: [Reading], end: Int, buckets: Int, _ value: (Reading) -> (Double,Double)?) -> Spark {
        let start = Double(end) - window
        let width = window / Double(buckets)
        var sums = [(t: Double, a: Double, b: Double, n: Double)](repeating:(0,0,0,0),count:buckets)
        for r in values where Double(r.stamp) >= start && r.stamp <= end {
            guard let (a,b) = value(r) else { continue }
            let i = min(buckets-1,Int((Double(r.stamp) - start) / width))
            sums[i].t += Double(r.stamp); sums[i].a += a; sums[i].b += b; sums[i].n += 1
        }
        var spark = Spark(), run = [Point]()
        for s in sums {
            guard s.n > 0 else {
                if !run.isEmpty { spark.runs.append(run); run = [] }
                continue
            }
            run.append(Point(x:(s.t/s.n - start)/window,a:s.a/s.n,b:s.b/s.n))
        }
        if !run.isEmpty { spark.runs.append(run) }
        return spark
    }

    /// Jobs on the floor and Other above, from each reading. A reading with no
    /// job figure keeps the last one, so an unmeasured task doesn't flash blue.
    static func cpu(_ h: History, end: Int, buckets: Int = 104) -> Spark {
        var jobs = 0.0
        return make(h.values,end:end,buckets:buckets) { r in
            guard let host = r.system.host else { return nil }
            let busy = min(Double(host.cpus),max(0,host.busy))
            // A partial reading still updates the floor when it has measured work.
            if let used = r.used { jobs = used } else if r.usedAtLeast > 0 { jobs = r.usedAtLeast }
            let j = min(busy,max(0,jobs))
            return (j,busy - j)
        }
    }

    static func rate(_ h: History, end: Int, buckets: Int = 40, _ value: @escaping (Reading) -> Double?) -> Spark {
        make(h.values,end:end,buckets:buckets) { r in value(r).map { ($0,0) } }
    }
}

/// Grid math for the popover. Cards never reorder by load.
enum FleetLayout {
    static let card = 236.0, gap = 12.0, padding = 16.0
    /// More than this and the popover is the wrong tool.
    static let shown = 6

    static func columns(_ count: Int) -> Int {
        switch count {
        case ..<2: return 1
        case 2, 4: return 2
        default: return 3
        }
    }
    static func width(_ count: Int) -> Double {
        let c = Double(columns(count))
        return 2*padding + card*c + gap*(c-1)
    }
    /// Card indices, row by row; a short last row stays left-aligned.
    static func rows(_ count: Int) -> [[Int]] {
        let n = min(count,shown), c = columns(count)
        return stride(from:0,to:n,by:c).map { Array($0..<min(n,$0+c)) }
    }
    static func hidden(_ count: Int) -> Int { max(0,count - shown) }
}

/// One host's card, computed from its session.
struct HostCard {
    enum Phase: Equatable {
        case live
        /// No reading for a while; the figures are the last known.
        case stale(seconds: Int)
        case connecting
        case offline(reason: String, seen: Int?)
        /// Reachable with no pool, the normal state once an idle pool exits.
        case idle
        case paused
    }
    enum Solo: Equatable { case exclusive(String), next(String) }

    let id: String
    let name: String
    let local: Bool
    let viewing: Bool
    let phase: Phase
    var cpus: Int?
    var budget: Int?
    var free: Double?
    var cpu: CPUNow?
    var jobs = 0, running = 0, waiting = 0
    var hold: HoldLine?
    var disk, network: Double?
    var chips: [HostChip] = []
    var solo: Solo?
    var cpuSpark = Spark()
    var diskSpark = Spark()
    var networkSpark = Spark()
    var detail = ""

    /// Seconds without a reading before a stale card turns offline.
    static let offlineAfter = 60

    static func phase(_ s: Session, paused: Bool, now: Date) -> Phase {
        if paused { return .paused }
        if s.message == "No running pool" { return .idle }
        guard let r = s.current else {
            return s.message == "Connecting…" || s.message.isEmpty ? .connecting : .offline(reason:s.message,seen:nil)
        }
        let age = Int(now.timeIntervalSince(r.date).rounded())
        guard s.stale else { return .live }
        if age <= offlineAfter { return .stale(seconds:max(0,age)) }
        return .offline(reason:s.message,seen:age)
    }

    init(_ target: SystemTarget, session s: Session, viewing: Bool, now: Date = Date()) {
        id = target.id
        name = target.name
        local = target.local
        self.viewing = viewing
        phase = Self.phase(s,paused:target.paused,now:now)
        guard let r = s.current else { return }
        let h = s.history
        cpus = r.system.host?.cpus
        budget = r.pool.budget
        let end = phase == .live ? r.stamp : max(r.stamp,Int(now.timeIntervalSince1970 * 1000))
        cpuSpark = .cpu(h,end:end)
        if case .offline = phase { return }
        if phase == .idle { return }
        let free = shownAvailable(h,r)
        self.free = free
        cpu = CPUNow.make(h,r)
        // Jobs are names (the feed's labels); a pool without that count gives its runs.
        jobs = r.pool.labels ?? r.pool.jobs; running = r.pool.live; waiting = r.pool.queued
        hold = HoldLine.make(r,free:free)
        func sum(_ a: Double?,_ b: Double?) -> Double? { a == nil && b == nil ? nil : (a ?? 0) + (b ?? 0) }
        if r.system.read_bytes_per_sec != nil || r.system.write_bytes_per_sec != nil {
            disk = h.steady { sum($0.system.read_bytes_per_sec,$0.system.write_bytes_per_sec) }
        }
        if r.system.rx_bytes_per_sec != nil || r.system.tx_bytes_per_sec != nil {
            network = h.steady { sum($0.system.rx_bytes_per_sec,$0.system.tx_bytes_per_sec) }
        }
        diskSpark = .rate(h,end:end) { sum($0.system.read_bytes_per_sec,$0.system.write_bytes_per_sec) }
        networkSpark = .rate(h,end:end) { sum($0.system.rx_bytes_per_sec,$0.system.tx_bytes_per_sec) }
        chips = [HostChip.disk(r.system),HostChip.memory(r.system)] + [HostChip.failures(Self.recentFailures(h))].compactMap { $0 }
        if let solo = r.pool.solo {
            self.solo = solo.exclusive ? .exclusive(solo.label) : .next(solo.label)
        }
        detail = Self.detail(r,cpu:cpu,disk:disk,network:network)
    }

    /// Failures that happened within the chart window. The since-start total
    /// only grows, so showing it would keep the card red for good.
    static func recentFailures(_ h: History) -> Int {
        guard let first = h.values.first(where:{ $0.pool.failed_total != nil })?.pool.failed_total,
              let last = h.values.last(where:{ $0.pool.failed_total != nil })?.pool.failed_total else { return 0 }
        return max(0,last - first)
    }

    /// The pool's budget, not idle CPUs, caps what is available.
    var budgetLimited: Bool { budget.map { b in cpus.map { b < $0 } ?? false } ?? false }

    var cpuText: String {
        guard let cpus else { return "" }
        let text = taskCount(cpus,"CPU")
        if let budget, budget < cpus { return text + " · \(budget) budget" }
        return text
    }

    /// The hero color: green from one free CPU, amber below, red when booked past the host.
    var freeTone: HostChip.Tone {
        guard let free else { return .quiet }
        return free >= 1 ? .calm : free >= 0 ? .warn : .bad
    }

    /// One sentence for VoiceOver: the card is a single element.
    var accessibility: String {
        var parts = [name]
        if let cpus { parts.append(taskCount(cpus,"CPU")) }
        switch phase {
        case .paused: parts.append("telemetry paused")
        case .connecting: parts.append("connecting")
        case .idle: parts.append("idle, no pool running")
        case let .offline(reason,seen):
            parts.append("offline" + (seen.map { ", last seen " + ago($0) } ?? "") + (reason.isEmpty ? "" : ", " + reason))
        case .live, .stale:
            if case .stale(let s) = phase { parts.append("last known \(ago(s))") }
            if let free { parts.append(balance(free).replacingOccurrences(of:"+",with:"") + " free") }
            if let cpu { parts.append("\(Int((cpu.busy*100).rounded())) percent busy") }
            parts.append(taskCount(jobs,"job"))
            parts.append("\(running.formatted()) running")
            parts.append("\(waiting.formatted()) waiting")
            if let hold { parts.append(hold.text) }
            parts += chips.map { $0.text.lowercased() }
        }
        return parts.joined(separator:", ")
    }

    private static func detail(_ r: Reading, cpu: CPUNow?, disk: Double?, network: Double?) -> String {
        var lines = [String]()
        if let c = cpu {
            lines.append("Jobs \(jobsCPUText(c.jobs,estimated:c.estimated)) · Other \(String(format:"%.1f",c.other)) · Idle \(String(format:"%.1f",c.idle)) CPUs")
        }
        let s = r.system
        var diskLine = "Disk: " + (s.disk_state ?? "not measured")
        if let mode = s.disk_mode { diskLine += " · mode \(mode)" }
        if let n = s.disk_waiting, n > 0 { diskLine += " · \(n.formatted()) waiting" }
        lines.append(diskLine)
        func triple(_ v: [Double]?,_ name: String,_ unit: String) {
            guard let v, v.count == 3 else { return }
            let f = v.map { unit == "%" ? "\(Int($0.rounded()))%" : String(format:"%.1f",$0) }
            lines.append("\(name) \(f[0]) now · \(f[1]) 1 min · \(f[2]) 5 min")
        }
        triple(s.disk_load,"Disk queue","")
        triple(s.disk_stall,"Disk stalled","%")
        if disk != nil { lines.append("Read \(bytes(s.read_bytes_per_sec)) · Write \(bytes(s.write_bytes_per_sec))") }
        if network != nil { lines.append("Network in \(bytes(s.rx_bytes_per_sec)) · out \(bytes(s.tx_bytes_per_sec))") }
        lines.append("Memory: \(s.memory_state)" + (s.memory_cause.map { " (\($0))" } ?? "") + (s.memory_guard == true ? " · new work held" : ""))
        var holds = [String:Int]()
        for g in r.groups { for (k,n) in g.holds { holds[k,default:0] += n } }
        if !holds.isEmpty {
            lines.append("Waiting: " + holds.sorted { $0.value != $1.value ? $0.value > $1.value : $0.key < $1.key }
                .map { "\(waitWords($0.key)) (\($0.value.formatted()))" }.joined(separator:" · "))
        }
        if let solo = r.pool.solo { lines.append("\(solo.title): \(solo.label)") }
        return lines.joined(separator:"\n")
    }
}

/// The popover's title figures: total CPUs and the free CPUs on hosts with live figures.
struct FleetTotal: Equatable {
    let cpus: Int
    let free: Double?
    init(_ cards: [HostCard]) {
        cpus = cards.compactMap(\.cpus).reduce(0,+)
        let free = cards.compactMap(\.free)
        self.free = free.isEmpty ? nil : free.reduce(0,+)
    }
}
