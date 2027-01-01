import Foundation

enum MonitorError: LocalizedError {
    case noPool, failure(String)
    var errorDescription: String? {
        switch self {
        case .noPool: return "No running pool"
        case .failure(let message): return message
        }
    }
}

struct Host: Codable {
    let cpus: Int
    let busy, idle: Double
}

struct Solo: Codable, Equatable {
    let id: Int
    let label, state: String
    var why: String?
    var draining, ordinary_turns: Int?
    // While draining: the oldest other running task and its job.
    var oldest_start_ms, oldest_job: Int?
    // A solo given --on that got its CPUs: other runs keep the rest.
    var cpus: String?
    /// While other work has its interlude before this solo may start draining (v0.5.0).
    /// The pool sends the interlude as phase "waiting" with interlude_ms, so a v0.4.11
    /// app keeps reading the feed; decoding turns that into phase "interlude".
    var interlude_ms: Int?
    var exclusive: Bool { state == "active" || state == "ending" }
    /// The phases a feed may name. An unknown phase means a feed the app can't read.
    static let phases = ["waiting", "interlude", "draining", "active", "ending"]
    /// "2m 14s left": the interlude's remaining time, when the feed sends it.
    var interludeLeft: String? { interlude_ms.map { duration(Swift.max(1,($0 + 999) / 1000)) + " left" } }
    var title: String {
        let on = cpus.map { ($0.contains(where:{ $0 == "," || $0 == "-" }) ? " on CPUs " : " on CPU ") + $0 } ?? ""
        switch state {
        case "waiting": return "Solo waiting"
        case "interlude": return "Solo waiting"
        case "draining": return "Draining" + on
        case "active": return "Solo active" + on
        case "ending": return "Solo ending" + on
        default: return "Unknown solo state"
        }
    }
}

extension Solo {
    private enum Keys: String, CodingKey {
        case id, label, state, why, draining, ordinary_turns, oldest_start_ms, oldest_job, cpus, interlude_ms
    }
    /// Reads a solo as the feed and status send it. A waiting solo with time left in an
    /// interlude is in the interlude; a v0.5.0 pool before the review named that phase itself.
    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: Keys.self)
        let state = try c.decode(String.self, forKey: .state)
        let interlude = try c.decodeIfPresent(Int.self, forKey: .interlude_ms)
        self.init(id: try c.decode(Int.self, forKey: .id), label: try c.decode(String.self, forKey: .label),
                  state: state == "waiting" && (interlude ?? 0) > 0 ? "interlude" : state,
                  why: try c.decodeIfPresent(String.self, forKey: .why),
                  draining: try c.decodeIfPresent(Int.self, forKey: .draining),
                  ordinary_turns: try c.decodeIfPresent(Int.self, forKey: .ordinary_turns),
                  oldest_start_ms: try c.decodeIfPresent(Int.self, forKey: .oldest_start_ms),
                  oldest_job: try c.decodeIfPresent(Int.self, forKey: .oldest_job),
                  cpus: try c.decodeIfPresent(String.self, forKey: .cpus), interlude_ms: interlude)
    }
}

// Per-job fields that tell the owner's story. Older servers omit them,
// so each is optional and the app shows a line only when its data exists.
protocol Story {
    var max: Int? { get }
    var first_start_ms: Int? { get }
    var finished_n: Int? { get }
    var finished_wall_ms: Int? { get }
    var finished_cpu_ms: Int? { get }
    var fast_exits: Int? { get }
    var retried: Int? { get }
    var asleep: Int? { get }
    var timeout_ms: Int? { get }
    var eta_lo_ms: Int? { get }
    var eta_hi_ms: Int? { get }
    var eta_reason: String? { get }
}

extension Story {
    /// Mean wall time of a finished task, from the server's sums.
    var averageTask: Double? {
        guard let n = finished_n, n > 0, let wall = finished_wall_ms, wall > 0 else { return nil }
        return Double(wall) / Double(n) / 1000
    }
    /// CPU per task over finished tasks. A live reading is a burst; this is the whole run.
    var cpuEach: Double? {
        guard let n = finished_n, n > 0, let wall = finished_wall_ms, wall > 0, let cpu = finished_cpu_ms, cpu >= 0 else { return nil }
        return Double(cpu) / Double(wall)
    }
    /// The server's estimate in words, or nil when it sent none.
    var serverETA: String? {
        func span() -> String? {
            guard let lo = eta_lo_ms, let hi = eta_hi_ms, lo >= 0, hi >= lo else { return nil }
            // Within 20%, one number reads better than a range.
            if hi * 10 <= lo * 12 { return etaText((lo + hi) / 2000) }
            return "~" + duration(lo / 1000) + " to " + duration(hi / 1000) + " left"
        }
        switch eta_reason {
        case "ok": return span()
        case "too_few": return "estimate after 5 finish"
        case "waiting_for_cpu": return "waiting for CPU"
        case "starved": return "starved for CPU" + (span().map { " · " + $0 + " at its share" } ?? "")
        default: return nil
        }
    }
}

struct Job: Decodable, Identifiable, Story {
    let id: Int
    let label: String
    let total, running, waiting, done, failed: Int
    var weight, submitted_ms, disk_wait_ms, max_label: Int?
    var held, output_dir: String?
    /// The run's working directory (v0.5).
    var dir: String?
    /// The run's own name, run --name (v0.5.1).
    var name: String?
    var solo: Bool?
    var max, first_start_ms, finished_n, finished_wall_ms, finished_cpu_ms: Int?
    var fast_exits, retried, asleep, timeout_ms, eta_lo_ms, eta_hi_ms, oldest_start_ms: Int?
    var eta_reason: String?
    // Local status only: the argv as submitted (arguments past a few KB
    // counted in command_more), retries per task, and the latest failures.
    var command: [String]?
    var command_more, retries, failed_more: Int?
    var failures: [Failure]?
    var share: Share?
    // v0.5.0 local status: the run --weight asked when another is in force,
    // and the memory need in force with where it comes from.
    var requested_weight: Int?
    var memory_max_bytes, memory_need_bytes, memory_p90_bytes: UInt64?
    var memory_need_source: String?
    var memory_samples: Int?
    var resolved: Int { done + failed }
    var commandLine: String? { commandText(command,command_more) }

    func matches(_ other: Job) -> Bool {
        id == other.id && label == other.label && submitted_ms != nil && submitted_ms == other.submitted_ms
    }
}

/// A job waiting its fair-share turn: what its project and the preferred
/// project use now, at what weights.
struct Share: Codable, Equatable {
    let project: String
    let cpus: Double
    let weight: Int
    let share_project: String
    let share_cpus: Double
    let share_weight: Int
}

struct Failure: Codable, Equatable {
    let index, code: Int
    /// Why, when the pool knows: "memory limit", "pool out of memory", "host out of memory", "timeout".
    let error: String?
}

struct Attempt: Decodable, Identifiable {
    struct Demand: Decodable {
        let runnable_threads, waiting_threads: Double
        let interval_ms: Int
        let partial: Bool?
    }
    let job, index, pid: Int
    let `try`: Int
    let seconds, cpus: Double
    var pending: Bool
    var missed_samples: Int?
    var memory_bytes: UInt64?
    var demand: Demand?
    var id: String { "\(job)/\(index)/\(self.try)/\(pid)" }
    var measured: Double? { pending || (missed_samples ?? 0) > 0 ? nil : cpus }
}

struct Status: Decodable {
    struct Disk: Decodable {
        struct Contributor: Decodable {
            let label, direction: String
            let matched_bytes, span_ms: Int
            let next_ms: Int?
        }
        let mode, state: String
        let waiting: Int
        let release, trigger: String?
        let contributors: [Contributor]?
    }
    struct Memory: Decodable { let state: String; let cause: String? }
    let pid, budget, max_live, sample_ms: Int
    let balance: Double
    let starts: UInt64?
    let now_ms: Int?
    let host: Host?
    let solo: Solo?
    let disk: Disk?
    let memory: Memory?
    let memory_pressure, automatic, budget_automatic: Bool?
    let idle, warning, pool_version, accounting: String?
    var pool_release: String?
    var pool_started_ms: Int?
    let jobs: [Job]
    let tasks: [Attempt]
    // Newer servers: available = min(budget − charge, host idle), and totals since start.
    var available, charge, host_idle: Double?
    var cpu_limit: String?
    var done_total, failed_total: Int?
    // v0.5.0: standing job limits (set --job --max-job), standing project
    // weights, the cap on a submitted weight and the solo gap.
    var label_limits, project_weights: [String:Int]?
    var max_weight, solo_gap_pct: Int?
}

struct InputProgress: Codable, Story {
    let total, done, failed, withdrawn: Int
    let job_id: Int?
    var first_start_ms: Int?
    var submitted_ms: Int?
    var started: Int?
    var max, finished_n, finished_wall_ms, finished_cpu_ms, fast_exits, retried, asleep, retries: Int?
    // Newer feeds: the command (first frame only) and the latest failures.
    var command: [String]?
    var command_more, failed_more: Int?
    var failures: [Failure]?
    var share: Share?
    /// The run's working directory, sent with its command (v0.5).
    var dir: String?
    /// The run's own name (run --name, v0.5.1), sent with its command.
    var name: String?
    var commandLine: String? { commandText(command,command_more) }
    var timeout_ms, eta_lo_ms, eta_hi_ms, oldest_start_ms: Int?
    var eta_reason: String?
    // A label with several jobs: one entry per job (running ones first, at
    // most 40) with its own counts. Entries decode as InputProgress too.
    var running, waiting: Int?
    var held: String?
    var jobs: [InputProgress]?
    var omitted_jobs: Int?

    // The fraction, bar and pace all advance on terminal outcomes only.
    var completed: Int { done + failed }
    var fraction: Double { Double(completed) / Double(total) }
    var percent: Int { completed == total ? 100 : min(99,Int((fraction * 100).rounded())) }

    // A queued retry has already started. The old watch format doesn't
    // distinguish it from a fresh input. Only infer an exact count if all
    // inputs are currently running or have succeeded.
    func startedCount(live:Int) -> Int? {
        if let started, started >= done + live && started <= total { return started }
        return done + live == total ? total : nil
    }

    func valid(jobs:Int,live:Int,waiting:Int) -> Bool {
        guard total > 0, job_id == nil || (jobs == 1 && (job_id ?? 0) > 0) else { return false }
        var remaining = total
        for n in [done,failed,withdrawn,live,waiting] {
            guard n >= 0, n <= remaining else { return false }
            remaining -= n
        }
        return remaining == 0
    }
}

/// An optional kept behind a reference, so a row without one stays small.
/// JSON reads and writes it as the plain optional.
@propertyWrapper
struct Boxed<Value: Codable>: Codable {
    private final class Box { var value: Value; init(_ value: Value) { self.value = value } }
    private var box: Box?
    init(wrappedValue: Value?) { box = wrappedValue.map(Box.init) }
    init(from decoder: Decoder) throws { box = Box(try Value(from: decoder)) }
    func encode(to encoder: Encoder) throws { try box?.value.encode(to: encoder) }
    var wrappedValue: Value? {
        get { box?.value }
        set { box = newValue.map(Box.init) }
    }
}
extension KeyedDecodingContainer {
    func decode<T>(_: Boxed<T>.Type, forKey key: Key) throws -> Boxed<T> { Boxed(wrappedValue: try decodeIfPresent(T.self, forKey: key)) }
}
extension KeyedEncodingContainer {
    mutating func encode<T>(_ value: Boxed<T>, forKey key: Key) throws { try encodeIfPresent(value.wrappedValue, forKey: key) }
}

/// A job's outcomes over its ended and its present runs, and its size when
/// a run gave one with --job-total.
struct JobTally: Codable, Equatable {
    var total: Int?
    var done, failed, withdrawn: Int
    var first_start_ms: Int?

    var valid: Bool {
        let most = 1 << 60
        return [total ?? 1,done,failed,withdrawn,first_start_ms ?? 0].allSatisfy { $0 >= 0 && $0 < most }
    }
}

/// The counts on a job's or run's row. With a total, the parts add up to it:
/// done + running + waiting + to come + cancelled. Done includes failures.
struct TaskCounts: Equatable {
    var done = 0, failed = 0, cancelled = 0, running = 0, waiting = 0
    /// Known only from one run's own -n or from --job-total.
    var total: Int?
    /// The --job-total that the job has gone past, so it is no total at all.
    var expected: Int?
    /// The total is the job's, from --job-total, not one run's.
    var declared = false
    /// A single task has no counts, just a state.
    var word: String?

    init(_ g: Group) {
        running = g.live
        waiting = g.queued
        if let t = g.tally {
            (done,failed,cancelled) = (t.done + t.failed,t.failed,t.withdrawn)
            if let n = t.total, n > 0 {
                if submitted <= n { total = n; declared = true } else { expected = n }
                return
            }
        }
        guard let p = g.progress else { return }
        let own = p.job_id != nil && p.total > 1
        if g.tally == nil || own { (done,failed,cancelled) = (p.completed,p.failed,p.withdrawn) }
        if own { total = p.total }
        if p.total == 1 && submitted == 1 {
            word = p.done == 1 ? "Finished" : p.failed == 1 ? "Failed" : p.withdrawn == 1 ? "Cancelled" : g.live > 0 ? "Running" : "Waiting"
        }
    }

    private var submitted: Int { done + cancelled + running + waiting }
    /// Tasks of the job that no run has brought yet.
    var toCome: Int { total.map { Swift.max(0,$0 - submitted) } ?? 0 }
    var complete: Bool { total.map { done == $0 } ?? false }
    private func share(_ n: Int) -> Double { total.map { Double(n) / Double($0) } ?? 0 }

    /// The bar's done, failed and running lengths; the rest of it is empty.
    /// One failure among thousands still shows: it gets at least `least`,
    /// taken from the longest part.
    func lengths(_ width: Double, least: Double) -> (done: Double, failed: Double, running: Double) {
        var parts = [done - failed,running].map { share($0) * width }
        var red = share(failed) * width
        if failed > 0, red < least {
            let short = least - red, rest = width - parts[0] - parts[1] - red
            red = least
            if rest < Swift.max(parts[0],parts[1]) {
                let i = parts[0] >= parts[1] ? 0 : 1
                parts[i] = Swift.max(0,parts[i] - short)
            }
        }
        return (parts[0],red,parts[1])
    }
    /// 100 only when every task is done, and 0 only when none is.
    var percent: Int? {
        guard total != nil else { return nil }
        return complete ? 100 : done == 0 ? 0 : Swift.min(99,Swift.max(1,Int((share(done) * 100).rounded())))
    }

    /// What the row leads with: "7 of 23 done", "7 done" or "21 running".
    var lead: String {
        if let word { return word }
        if let total { return "\(done.formatted()) of \(total.formatted()) done" }
        if done > 0 || expected != nil { return "\(done.formatted()) done" }
        if running > 0 { return "\(running.formatted()) running" }
        return waiting > 0 ? "\(waiting.formatted()) waiting" : cancelled > 0 ? "\(cancelled.formatted()) cancelled" : "Waiting"
    }
    var failures: String? { word == nil && failed > 0 ? "(\(failed.formatted()) failed)" : nil }

    enum Part { case expected, running, waiting, toCome, cancelled }
    /// The rest of the line, without zeros and without repeating the lead.
    /// A narrow row leaves out the waiting count, then the running one.
    func rest(without dropped: Set<Part> = []) -> [(part: Part, text: String)] {
        guard word == nil else { return [] }
        var parts = [(part: Part, text: String)]()
        func add(_ part: Part,_ n: Int,_ name: String) {
            let text = "\(n.formatted()) \(name)"
            if n > 0 && text != lead && !dropped.contains(part) { parts.append((part,text)) }
        }
        add(.expected,expected ?? 0,"expected")
        add(.running,running,"running")
        add(.waiting,waiting,"waiting")
        add(.toCome,toCome,"to come")
        add(.cancelled,cancelled,"cancelled")
        return parts
    }
    var text: String {
        ([lead + (failures.map { " " + $0 } ?? "")] + rest().map(\.text)).joined(separator:" · ")
    }
}

struct Group: Codable, Identifiable {
    let label: String
    var jobs = 0, live = 0, queued = 0
    var cpus: Double? = 0
    /// While `cpus` is null: what the measured tasks use, a lower bound.
    var cpus_measured: Double? = nil
    var holds: [String:Int] = [:]
    var other: Bool?
    @Boxed var progress: InputProgress?
    var band: Int?
    var member: Bool?
    /// The live limit the label's jobs share, from newer feeds.
    var max_label: Int?
    /// Weight, memory need and memory in use, from v0.5 feeds.
    var facts: FeedFacts?
    /// The whole job, its ended runs included, from feeds with `job_tally`.
    @Boxed var tally: JobTally?
    var id: String {
        if other == true { return "remainder" }
        if member == true { return "job:\(progress?.job_id ?? 0)" }
        return "label:" + label
    }

    /// One row per job for a label with several, from the server's list.
    /// Per-job CPU is not in the feed, so it stays unknown.
    var members: [Group] {
        guard jobs > 1, let list = progress?.jobs else { return [] }
        return list.compactMap { p in
            guard let running = p.running, let waiting = p.waiting,
                  p.valid(jobs:1,live:running,waiting:waiting) else { return nil }
            return Group(label:label,jobs:1,live:running,queued:waiting,cpus:nil,
                         holds:waiting > 0 ? [p.held ?? "unreported":waiting] : [:],
                         progress:p,band:band,member:true,max_label:max_label)
        }
    }
    var tasks: TaskCounts { TaskCounts(self) }
    var taskSummary: String { tasks.text }

    /// How many runs the job has, unless each is one task: then the counts
    /// of running and waiting tasks already say it.
    var runCount: String? {
        jobs > 1 && progress?.total == jobs ? nil : taskCount(jobs,"run")
    }

    /// The owner's "each takes 1/3 of a CPU": CPUs ÷ running tasks. With
    /// fewer than two running it would only repeat the total, so it's omitted.
    func each(_ cpus: Double?) -> String? {
        guard live >= 2, let cpus else { return nil }
        return String(format:"%.1f each",cpus/Double(live))
    }

    /// Why tasks wait, short, for a one-line run list: "1 at a time
    /// (--max-label 1)", or with several reasons the count held by each.
    func holdLine(labelLive: Int? = nil) -> String? {
        guard queued > 0, !holds.isEmpty else { return nil }
        func name(_ k: String) -> String {
            switch k {
            case "label limit": return max_label.map { "\($0 == 1 ? "1" : "up to \($0.formatted())") at a time (\(Flag.jobLimit) \($0))" } ?? "job limit"
            case "job limit": return progress?.max.flatMap { $0 > 0 ? "\($0 == 1 ? "1" : "up to \($0.formatted())") at a time (\(Flag.runLimit) \($0))" : nil } ?? "run limit"
            case "cpu": return "waiting for CPU"
            case "fair share": return share.map { "waiting its turn (\($0.share_project) next)" } ?? "waiting its turn"
            case "", "unreported": return "waiting"
            default: return waitWords(k)
            }
        }
        if holds.count == 1, let k = holds.keys.first { return name(k) }
        return holds.sorted { $0.value != $1.value ? $0.value > $1.value : $0.key < $1.key }
            .map { name($0.key) + " (\($0.value.formatted()))" }.joined(separator:" · ")
    }

    /// Each hold in plain words, most-held first. `label` is the job's row
    /// when this is one of its runs; `running` names the job's running runs.
    func holdWords(label: Group? = nil, running: [Int] = [], pool: Pool? = nil) -> [HoldWords] {
        guard queued > 0 else { return [] }
        return holds.sorted { $0.value != $1.value ? $0.value > $1.value : $0.key < $1.key }.map { k, n in
            var w = HoldWords.explain(k, group:self, label:label, running:running, pool:pool)
            if holds.count > 1 { w.after = [w.after, "(\(n.formatted()) waiting)"].compactMap { $0 }.joined(separator:" ") }
            return w
        }
    }

    var reason: String {
        if holds.count > 1 { return "\(holds.count) reasons" }
        return holds.keys.first ?? ""
    }
    /// Why the waiting tasks wait, in the glossary's words.
    /// The fair-share terms for this row: its own, or a waiting run's.
    var share: Share? { progress?.share ?? progress?.jobs?.first(where:{ $0.share != nil })?.share }

    var waitText: String {
        if holds.count > 1 { return "waiting (\(holds.count) reasons)" }
        if reason == "fair share", let s = share { return "waiting its turn: \(s.share_project) starts next" }
        // With the limit known, say it: "waiting: runs 1 at a time (--max-label 1)".
        // "label limit" is the job's (name's) limit and "job limit" the run's:
        // the feed keeps its v0.4 hold names through v0.5.x.
        if reason == "label limit" || reason == "job limit", let line = holdLine(), line.contains("--") { return "waiting: runs " + line }
        return waitWords(reason)
    }
    mutating func combine(_ item: Group) {
        jobs += item.jobs
        live += item.live
        queued += item.queued
        if let a = cpus, let b = item.cpus { cpus = a + b; cpus_measured = nil }
        else {
            // What the measured tasks of both use, a lower bound.
            let part = (cpus ?? cpus_measured ?? 0) + (item.cpus ?? item.cpus_measured ?? 0)
            cpus = nil
            cpus_measured = part > 0 || cpus_measured != nil || item.cpus_measured != nil ? part : nil
        }
        for (key, value) in item.holds { holds[key, default: 0] += value }
    }
}

struct Pool: Codable {
    let pid, budget: Int
    let balance, charge: Double
    let max_live, sample_ms, jobs, live, queued: Int
    let starts: String?
    var starts_per_sec: Double?
    var solo: Solo?
    // Newer servers only. available never exceeds what the host has idle.
    var available, host_idle: Double?
    var cpu_limit: String?
    var done_total, failed_total: Int?
    /// Distinct labels, including those folded into "More labels".
    var labels: Int?
    /// The pool's release tag and when it started (newer pools only).
    var release: String?
    var started_ms: Int?
    /// v0.5 feeds: standing job limits for the jobs listed, standing project
    /// weights and the cap on a submitted weight, as in status.
    var label_limits, project_weights: [String:Int]?
    var max_weight: Int?
    var spare: Double { available ?? balance }
}

/// The status bar's connection line: "Connected · Ripsaw 0.2.11 · running 3d 4h".
/// Parts an older pool doesn't report are left out. A quiet feed says how long it has been quiet.
func connectionText(stale: Bool, quiet: Int?, release: String?, started: Int?, now: Int?) -> String {
    if stale { return quiet.map { "No data for " + uptimeText($0) } ?? "Waiting for data" }
    var parts = ["Connected"]
    if let r = release, !r.isEmpty { parts.append("Ripsaw " + (r.hasPrefix("v") ? String(r.dropFirst()) : r)) }
    if let started, let now, now >= started { parts.append("running " + uptimeText((now - started) / 1000)) }
    return parts.joined(separator: " · ")
}

/// "45s", "12m", "2h 15m", "3d 4h": the two largest units, zeros dropped.
func uptimeText(_ seconds: Int) -> String {
    let d = seconds / 86_400, h = seconds % 86_400 / 3600, m = seconds % 3600 / 60
    if d > 0 { return h > 0 ? "\(d)d \(h)h" : "\(d)d" }
    if h > 0 { return m > 0 ? "\(h)h \(m)m" : "\(h)h" }
    return m > 0 ? "\(m)m" : "\(max(0, seconds))s"
}

/// The list header: "4 jobs · 9 runs · 7 running · 91 waiting", zero terms dropped.
/// Runs show only when some job has more than one run: "2 jobs · 2 running".
/// `single` says every run is one task, so the task counts already say it.
/// (The feed's `labels` count jobs and its `jobs` count runs.)
func headerText(_ p: Pool, labels shown: Int, single: Bool = false) -> String {
    let labels = p.labels ?? shown
    if p.jobs == 0 { return "No jobs" }
    var parts = [String]()
    if labels > 0 { parts.append(taskCount(labels,"job")) }
    if labels != p.jobs && !single { parts.append(taskCount(p.jobs,"run")) }
    if p.live > 0 { parts.append("\(p.live.formatted()) running") }
    if p.queued > 0 { parts.append("\(p.queued.formatted()) waiting") }
    return parts.joined(separator:" · ")
}

struct Metrics: Codable {
    var host: Host?
    var alignedCPU: Bool?
    var memory_state = "unavailable"
    var memory_guard: Bool?
    /// Why the guard holds: "stalled over 10 s", "stalled over 1 min" or "out-of-memory kill".
    var memory_cause: String?
    var disk_mode, disk_state: String?
    var disk_waiting, io_sample_ms: Int?
    var read_bytes_per_sec, write_bytes_per_sec, rx_bytes_per_sec, tx_bytes_per_sec: Double?
    /// The load average over 1, 5 and 15 minutes, as in `uptime`.
    var cpu_load: [Double]?
    /// Average disk requests in flight and percent of time stalled on the disk,
    /// each over 10 seconds, 1 minute and 5 minutes. Stall is Linux only.
    var disk_load, disk_stall: [Double]?
    var write_iops, flush_iops: Double?
    /// The host's memory in bytes, from v0.5.2 feeds: physical total, what
    /// new work can use (free), Ripsaw's tasks' share, and the part of free
    /// set aside for running tasks to grow into.
    var memory_total, memory_available, memory_jobs, memory_reserved: Double?
    /// The run at the front of the memory queue while runs wait for memory
    /// (capability memory_turn, v0.5.3).
    var memory_turn: MemoryTurn?
    /// Filesystems with less free space than the host's warning level
    /// (capability disk_low, v0.5.3).
    var disk_low: [DiskLow]?

    mutating func clearRates() {
        io_sample_ms = nil
        cpu_load = nil
        disk_load = nil
        disk_stall = nil
        write_iops = nil
        flush_iops = nil
        read_bytes_per_sec = nil
        write_bytes_per_sec = nil
        rx_bytes_per_sec = nil
        tx_bytes_per_sec = nil
    }
}

struct MemoryTurn: Codable, Equatable {
    let run: Int
    let label: String
    var name: String?
    let need_bytes: UInt64
    let source: String
    var fits_bytes: UInt64?
    /// What holds the front run itself when not its memory need, such as disk space.
    var held: String?

    /// "Waiting: emdb:soak needs 3.0 GB (pinned)", and "· itself waits for disk space"
    var text: String {
        "Waiting: \(label) needs \(sizeText(need_bytes))" + (source.isEmpty ? "" : " (\(source))")
            + (held.map { " · itself waits for \($0)" } ?? "")
    }
}

struct DiskLow: Codable, Equatable {
    let mount: String
    let free_bytes: UInt64
    var threshold_bytes: UInt64?

    /// "Low disk: /System/Volumes/Data has 3.0 GB free"
    var text: String { "Low disk: \(mount) has \(sizeText(free_bytes)) free" }
}

// Full details only live in the current snapshot. History keeps small projections.
/// One sample of a host. The chart keeps 3,600 of these per host and the array
/// is copied with each new one, so the figures sit behind one reference: a copy
/// is a pointer, and a change copies this reading's figures only if shared.
struct Reading: Identifiable {
    private final class Figures {
        var pool: Pool, groups: [Group], system: Metrics, cpuTicks: CPUTicks?
        init(_ pool: Pool, _ groups: [Group], _ system: Metrics, _ cpuTicks: CPUTicks?) {
            self.pool = pool; self.groups = groups; self.system = system; self.cpuTicks = cpuTicks
        }
    }
    let stream: String
    let seq: Int
    let stamp: Int
    private var figures: Figures

    init(stream: String, seq: Int, stamp: Int, pool: Pool, groups: [Group], system: Metrics, cpuTicks: CPUTicks? = nil) {
        self.stream = stream; self.seq = seq; self.stamp = stamp
        figures = Figures(pool,groups,system,cpuTicks)
    }
    private mutating func own() {
        if !isKnownUniquelyReferenced(&figures) {
            figures = Figures(figures.pool,figures.groups,figures.system,figures.cpuTicks)
        }
    }
    var pool: Pool { get { figures.pool } _modify { own(); yield &figures.pool } }
    var groups: [Group] { get { figures.groups } _modify { own(); yield &figures.groups } }
    var system: Metrics { get { figures.system } _modify { own(); yield &figures.system } }
    /// The host's per-CPU ticks from the feed (cpu_ticks), if it sends them.
    var cpuTicks: CPUTicks? { get { figures.cpuTicks } _modify { own(); yield &figures.cpuTicks } }

    /// Drops what only the latest minute's readings are asked for: each job's
    /// progress and its list of runs, up to 40 of them. The chart and its
    /// tooltip need names and CPUs.
    mutating func slim() {
        own()
        for i in figures.groups.indices {
            figures.groups[i].progress = nil
            figures.groups[i].facts = nil
            figures.groups[i].holds = [:]
        }
        figures.pool.label_limits = nil
        figures.pool.project_weights = nil
    }
    var id: String { "\(stream):\(seq)" }
    var date: Date { Date(timeIntervalSince1970: Double(stamp) / 1000) }
    var phase: String { pool.solo?.state ?? "shared" }
    var used: Double? {
        guard groups.allSatisfy({ $0.cpus != nil }) else { return nil }
        return groups.reduce(0) { $0 + ($1.cpus ?? 0) }
    }
    /// Jobs' CPUs, at least: each group's total, or while some of its tasks
    /// are too new to measure, what its measured tasks use. Equal to `used`
    /// when every group is measured. A host starting short tasks all the
    /// time always has one unmeasured, and dropping whole groups for it
    /// moved most of dude's jobs into Other (Jobs 3.8, Other 11.8).
    var usedAtLeast: Double {
        groups.reduce(0) { $0 + Swift.max(0,$1.cpus ?? $1.cpus_measured ?? 0) }
    }

    // Only measured work contributes to the stack: a group's total, or its
    // measured tasks while others are new. Never infer a missing band's
    // height from another workload or expose a subtotal as pool use.
    func cpuBand(_ band: Int) -> ClosedRange<Double>? {
        var base = 0.0, amount = 0.0
        var measured = false
        for group in groups {
            guard let rate = group.cpus ?? group.cpus_measured, rate >= 0 else { continue }
            let index = group.band ?? 6
            if index < band { base += rate }
            if index == band {
                measured = true
                amount += rate
            }
        }
        return measured ? base...(base + amount) : nil
    }
}

struct Snapshot {
    var reading: Reading
    var detail: Status?
    var byJob: [Int:[Attempt]] = [:]
    var allGroups: [Group] = []
    var pending: Bool { detail == nil }

    /// CPUs a job's running tasks use now, when every one is measured.
    func cpus(job id: Int) -> Double? {
        guard let items = byJob[id], !items.isEmpty, items.allSatisfy({ $0.measured != nil }) else { return nil }
        return items.reduce(0) { $0 + $1.cpus }
    }

    /// A label's jobs as member rows, from local status, for feeds that don't list them.
    func members(of group: Group) -> [Group] {
        guard group.other != true, group.jobs > 1, let jobs = detail?.jobs else { return [] }
        return jobs.filter { $0.label == group.label }.map { j in
            var p = InputProgress(total:j.total,done:j.done,failed:j.failed,
                                  withdrawn:Swift.max(0,j.total-j.done-j.failed-j.running-j.waiting),job_id:j.id)
            p.share = j.share
            p.submitted_ms = j.submitted_ms
            p.first_start_ms = j.first_start_ms
            p.max = j.max
            p.timeout_ms = j.timeout_ms
            p.finished_n = j.finished_n
            p.finished_wall_ms = j.finished_wall_ms
            p.finished_cpu_ms = j.finished_cpu_ms
            p.name = j.name
            return Group(label:j.label,jobs:1,live:j.running,queued:j.waiting,cpus:nil,
                         holds:j.waiting > 0 ? [j.held ?? "unreported":j.waiting] : [:],
                         progress:p,band:group.band,member:true,max_label:group.max_label ?? j.max_label)
        }
    }

    /// The status entry for a job row: by ID and label, or a label's only job.
    func job(for group: Group) -> Job? {
        guard group.other != true, let jobs = detail?.jobs else { return nil }
        if let id = group.progress?.job_id { return jobs.first { $0.id == id && $0.label == group.label } }
        let same = jobs.filter { $0.label == group.label }
        return group.jobs == 1 && same.count == 1 ? same[0] : nil
    }

    static func local(_ data: Data, seq: Int) throws -> Snapshot {
        let s = try JSONDecoder().decode(Status.self, from: data)
        let tasks = Dictionary(grouping: s.tasks, by: \.job)
        var labels = [String:Group]()
        var seen = Set<Int>()
        var queued = 0
        for j in s.jobs {
            guard seen.insert(j.id).inserted, j.total > 0, j.running >= 0, j.waiting >= 0,
                  j.done >= 0, j.failed >= 0, j.done <= j.total - j.failed,
                  j.waiting <= j.total, j.running <= j.total else {
                throw MonitorError.failure("Inconsistent run counters")
            }
            let a = tasks[j.id] ?? []
            let present = a.count == j.running && a.allSatisfy { $0.measured != nil }
            let cpu = present ? a.reduce(0) { $0 + $1.cpus } : nil
            let holds = j.waiting > 0 ? [j.held ?? "unreported":j.waiting] : [:]
            var g = Group(label: j.label, jobs: 1, live: j.running, queued: j.waiting, cpus: cpu, holds: holds)
            if cpu == nil, a.contains(where: { $0.measured != nil }) {
                g.cpus_measured = a.reduce(0) { $0 + ($1.measured ?? 0) }
            }
            labels[j.label, default: Group(label: j.label)].combine(g)
            queued += j.waiting
        }
        let sorted = labels.values.sorted {
            if $0.jobs != $1.jobs { return $0.jobs > $1.jobs }
            return $0.label < $1.label
        }
        var groups = sorted
        if sorted.count > 16 {
            var top = sorted.filter { $0.label == s.solo?.label }
            let rest = sorted.filter { $0.label != s.solo?.label }
            top += rest.filter { $0.live > 0 }
            top += rest.filter { $0.live == 0 }
            var other = Group(label: "More jobs", other: true)
            for item in top.dropFirst(16) { other.combine(item) }
            groups = Array(top.prefix(16)) + [other]
        }
        var pool = Pool(pid: s.pid, budget: s.budget, balance: s.balance, charge: Double(s.budget) - s.balance,
                        max_live: s.max_live, sample_ms: s.sample_ms, jobs: s.jobs.count, live: s.tasks.count,
                        queued: queued, starts: s.starts.map(String.init), solo: s.solo,
                        available: s.available, host_idle: s.host_idle, cpu_limit: s.cpu_limit, done_total: s.done_total, failed_total: s.failed_total,
                        labels: labels.count)
        pool.release = s.pool_release
        pool.started_ms = s.pool_started_ms
        let metrics = Metrics(host: s.host, memory_state: s.memory?.state ?? "unavailable", memory_guard: s.memory_pressure,
                              memory_cause: s.memory?.cause,
                              disk_mode: s.disk?.mode, disk_state: s.disk?.state, disk_waiting: s.disk?.waiting)
        let r = Reading(stream: "local-\(s.pid)", seq: seq, stamp: s.now_ms ?? Int(Date().timeIntervalSince1970 * 1000),
                        pool: pool, groups: groups, system: metrics)
        try r.validate()
        return Snapshot(reading: r, detail: s, byJob: tasks, allGroups: sorted)
    }
}

struct Envelope: Decodable {
    let v, seq, observed_ms: Int
    let stream_id, state: String
    let last_good_ms: Int?
    let pool: Pool?
    let groups: [Group]?
    let system: Metrics?

    func snapshot() throws -> Snapshot {
        guard v == 1, !stream_id.isEmpty, seq > 0, observed_ms >= 0 else {
            throw MonitorError.failure("Incompatible observer stream")
        }
        if state == "no_pool" { throw MonitorError.noPool }
        guard state == "live", let pool, let groups, let system else {
            throw MonitorError.failure(state == "stale" ? "Observer lost contact with Ripsaw" : "Observer unavailable")
        }
        let r = Reading(stream: stream_id, seq: seq, stamp: observed_ms, pool: pool, groups: groups, system: system)
        try r.validate()
        return Snapshot(reading: r, allGroups: groups)
    }
}

extension Reading {
    func validate() throws {
        let p = pool
        let bad = MonitorError.failure("Invalid overview counters or unknown solo phase")
        func bounded(_ n: Int) -> Bool { (0...Int(Int32.max)).contains(n) }
        guard p.pid > 0, p.budget > 0, p.max_live > 0, p.sample_ms > 0,
              p.charge >= 0, abs(p.charge - (Double(p.budget) - p.balance)) < 0.00001,
              p.starts.map({ UInt64($0) != nil }) ?? true, (p.starts_per_sec ?? 0) >= 0,
              (phase == "shared" || Solo.phases.contains(phase)),
              groups.count <= 17, Set(groups.map(\.id)).count == groups.count,
              groups.filter({$0.other != true}).count <= 16 else { throw bad }
        var j = 0, l = 0, q = 0
        for item in groups {
            guard bounded(item.jobs), item.jobs > 0, bounded(item.live), bounded(item.queued),
                  (item.cpus ?? 0) >= 0, item.holds.values.allSatisfy({ bounded($0) && $0 > 0 }),
                  item.holds.values.reduce(0,+) == item.queued else { throw bad }
            j += item.jobs
            l += item.live
            q += item.queued
        }
        guard j == p.jobs, l == p.live, q == p.queued else { throw bad }
    }
}

/// A count with its unit, singular for one: "1 running task", "3 turns".
func taskCount(_ count:Int,_ unit:String) -> String {
    count.formatted() + " " + unit + (count == 1 ? "" : "s")
}

/// Elapsed time: "12s", "4m 23s", "1h 07m". Never "04:23", which reads as h:mm or m:ss.
func duration(_ seconds: Int) -> String {
    let n = Swift.max(0,seconds)
    if n < 60 { return "\(n)s" }
    if n < 3600 { return "\(n/60)m " + String(format:"%02ds",n%60) }
    return "\(n/3600)h " + String(format:"%02dm",n/60%60)
}

/// The remaining duration as an estimate: "~17m 50s left".
func etaText(_ seconds: Int) -> String { "~" + duration(Swift.max(1,seconds)) + " left" }

/// Time per task: one decimal below ten seconds, then as elapsed.
func taskTime(_ seconds: Double) -> String {
    seconds < 9.95 ? String(format:"%.1fs",Swift.max(0,seconds)) : duration(Int(seconds.rounded()))
}

/// A finish rate. Slow jobs read better per minute than as 0.01 tasks/s.
func rateText(_ perSecond: Double) -> String {
    // One decimal everywhere; below 0.1 tasks/s, per minute keeps a digit.
    perSecond >= 0.095 ? String(format:"%.1f tasks/s",perSecond) : String(format:"%.1f tasks/min",perSecond*60)
}

/// The scheduler's hold reasons, in the glossary's words.
func waitWords(_ reason: String) -> String {
    switch reason {
    case "", "unreported": return "waiting"
    case "cpu": return "waiting for CPU"
    case "fair share": return "waiting its turn"
    case "job limit", "run limit": return "waiting: run limit reached"
    case "label limit": return "waiting: job limit reached"
    case "live limit": return "waiting: host's running-task limit reached"
    case "memory pressure", "memory warning": return "waiting for memory"
    case "memory need": return "waiting for room in memory"
    case "memory turn": return "waiting while a larger task gets room in memory"
    case "memory reading unavailable": return "waiting for a memory reading"
    case "incomplete CPU reading": return "waiting for a full CPU reading"
    case "disk I/O": return "waiting for disk"
    case "disk space": return "waiting for disk space"
    case "disk turn": return "waiting while an earlier task gets disk space"
    case "measuring launch": return "waiting while its first tasks are measured"
    case "draining other tasks": return "waiting for other runs' tasks to end"
    case "waiting for ordinary jobs": return "letting other runs take a turn first"
    case "interlude": return "letting other work run before its solo"
    default:
        if let run = soloHoldRun(reason) { return "blocked by solo run " + run }
        // --after: the feed keeps the older "after job N", where N is a run.
        for prefix in ["after job ","after run "] where reason.hasPrefix(prefix) {
            return "waiting for run " + reason.dropFirst(prefix.count) + " to end"
        }
        return "waiting: " + reason
    }
}

/// What an expanded job row shows. Local status adds the command, running
/// tasks and failures; the watch feed alone gives the limits. A part the
/// server didn't send stays empty rather than guessed.
struct JobDetail {
    struct Running: Identifiable {
        let id: String
        let task, attempt: Int
        let seconds: Double
        let cpus: Double?
    }
    static let shownRunning = 8, shownFailures = 5

    var id: Int?
    var command: String?
    /// The run's working directory (v0.5 status and feed).
    var dir: String?
    /// Where a detached run writes its results (local status only).
    var folder: String?
    /// "Submitted 3:04 PM · waited 2m 03s · running 12m 04s".
    var timing: String?
    var limits: String?
    var running: [Running] = []
    var moreRunning = 0
    var failures: [String] = []
    var moreFailures = 0

    /// `sent` and `sentDir` are the command and directory the feed gave
    /// earlier for this run, if any.
    init(group: Group, job: Job?, tasks: [Attempt], sent: String? = nil, sentDir: String? = nil, now: Int? = nil) {
        let p = group.progress
        id = job?.id ?? p?.job_id
        command = job?.commandLine ?? p?.commandLine ?? sent
        dir = job?.dir ?? p?.dir ?? sentDir
        folder = job?.output_dir
        if let now {
            timing = runTiming(submitted:job?.submitted_ms ?? p?.submitted_ms, started:job?.first_start_ms ?? p?.first_start_ms,
                               now:now, running:group.live > 0)
        }
        // Newer servers always send finished_n, so a missing limit means none.
        let story: Story? = job.map { $0 as Story } ?? p.map { $0 as Story }
        if let story, story.finished_n != nil {
            var parts = [story.timeout_ms.map { "Time limit " + taskTime(Double($0)/1000) + " per task" } ?? "No time limit"]
            if let max = story.max, max > 0 { parts.append("at most \(max.formatted()) at a time") }
            if let n = job?.retries ?? p?.retries, n > 0 { parts.append((n == 1 ? "1 retry" : "\(n.formatted()) retries") + " per task") }
            limits = parts.joined(separator:" · ")
        }
        // Longest-running first, so stragglers stand out.
        if (job?.total ?? p?.total ?? 0) > 1 {
            let sorted = tasks.sorted { $0.seconds > $1.seconds }
            running = sorted.prefix(JobDetail.shownRunning).map {
                Running(id:$0.id,task:$0.index,attempt:$0.try,seconds:$0.seconds,cpus:$0.measured)
            }
            moreRunning = sorted.count - running.count
        }
        if let list = job?.failures ?? p?.failures, !list.isEmpty {
            let latest = list.suffix(JobDetail.shownFailures).reversed()
            failures = latest.map { "Task \($0.index.formatted()) · exit \($0.code)" + ($0.error.map { " · \($0)" } ?? "") }
            moreFailures = Swift.max(0,(p?.failed ?? job?.failed ?? 0) - failures.count)
        }
    }
}

/// The command as one line, noting arguments the server left out.
func commandText(_ args: [String]?, _ more: Int?) -> String? {
    guard let args, !args.isEmpty else { return nil }
    let n = more ?? 0
    return shellLine(args) + (n > 0 ? " … " + taskCount(n,"more argument") : "")
}

/// An argv as one shell line, quoting only what needs it.
func shellLine(_ args: [String]) -> String {
    let plain = Set("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./=:,+@%")
    return args.map { a in
        if !a.isEmpty && a.allSatisfy({ plain.contains($0) }) { return a }
        return "'" + a.replacingOccurrences(of:"'",with:"'\\''") + "'"
    }.joined(separator:" ")
}

/// One hold in plain words: why, the setting behind it (shown muted), and
/// what is running now.
struct HoldWords: Equatable {
    var why: String
    var setting: String?
    var after: String?
    var text: String { [why, setting, after].compactMap { $0 }.joined(separator:" ") }

    static func explain(_ reason: String, group g: Group, label: Group?, running: [Int], pool: Pool?) -> HoldWords {
        func times(_ n: Int) -> String { n == 1 ? "Runs 1 at a time —" : "Runs up to \(n.formatted()) at a time —" }
        switch reason {
        case "label limit":
            let live = label?.live ?? g.live
            let runs = running.isEmpty ? "" : " (" + (running.count == 1 ? "run " : "runs ") +
                running.prefix(3).map(String.init).joined(separator:", ") + (running.count > 3 ? ", …" : "") + ")"
            guard let n = g.max_label else {
                return HoldWords(why:"Runs a limited number at a time —",setting:"a job limit (\(Flag.jobLimit)) is set for \(g.label).",
                                 after:"\(live.formatted()) running now\(runs).")
            }
            return HoldWords(why:times(n),setting:"\(Flag.jobLimit) \(n) is set for \(g.label).",after:"\(live.formatted()) running now\(runs).")
        case "job limit", "run limit":
            guard let n = g.progress?.max, n > 0 else {
                return HoldWords(why:"Runs a limited number at a time —",setting:"its submitter set \(Flag.runLimit).",after:"\(g.live.formatted()) running now.")
            }
            return HoldWords(why:times(n),setting:"its submitter set \(Flag.runLimit) \(n).",after:"\(g.live.formatted()) running now.")
        case "cpu":
            guard let p = pool else { return HoldWords(why:"Waiting for a free CPU; a task starts when 1.0 is free.") }
            let free = String(format:"%.1f",p.spare).replacingOccurrences(of:"-",with:"−")
            if p.cpu_limit == "host idle" {
                return HoldWords(why:"Waiting for a free CPU: other programs keep this host busy, so only \(free) is idle and a task starts at 1.0.",
                                 setting:"Ripsaw counts only idle CPU (serve --host-idle).")
            }
            return HoldWords(why:"Waiting for a free CPU: running tasks use the budget, so \(free) of \(p.budget) is free and a task starts at 1.0.",
                             setting:"Budget \(taskCount(p.budget,"CPU")) (ripsaw set --cpus).")
        case "fair share":
            guard let s = g.share else { return HoldWords(why:"Waiting its turn: another project has used less CPU, so it starts next.") }
            let of = pool.map { " of \($0.budget)" } ?? ""
            let shares = s.weight == s.share_weight ? "Equal shares"
                : "Shares \(s.project) \(s.weight) : \(s.share_project) \(s.share_weight) (--weight)"
            return HoldWords(why:"Waiting its turn: \(s.project) is using " + String(format:"%.1f",s.cpus) + "\(of) CPUs, \(s.share_project) " +
                                 String(format:"%.1f",s.share_cpus) + ".",
                             setting:shares + ", so \(s.share_project) starts next.")
        case "live limit":
            let n = pool?.max_live
            return HoldWords(why:"Waiting for a slot: this host runs at most " + (n.map { taskCount($0,"task") } ?? "a set number of tasks") + " at once, across all runs.",
                             setting:"ripsaw set --max" + (n.map { " \($0)" } ?? "") + ".")
        case "memory pressure", "memory warning":
            return HoldWords(why:"Waiting for memory: the host is short of memory, so no new tasks start until it eases. Running tasks continue.")
        case "memory need":
            return HoldWords(why:"Waiting for room in memory: each task may need more than is free after running tasks grow into theirs.",
                             setting:"Its submitter set --memory-need or --memory-max.")
        case "memory turn":
            return HoldWords(why:"Waiting its turn for memory: an earlier task needs more room than is free, so it starts first and no one takes the memory it waits for.")
        case "memory reading unavailable":
            return HoldWords(why:"Waiting for a memory reading before starting more tasks.")
        case "incomplete CPU reading":
            return HoldWords(why:"Waiting for a full CPU reading of the running tasks.")
        case "measuring launch":
            return HoldWords(why:"Waiting while its first tasks are measured, so Ripsaw learns how much CPU each one uses.")
        case "disk I/O":
            return HoldWords(why:"Waiting for disk: this job's tasks read or write heavily, so new ones start at a slower pace.",
                             setting:"Disk pacing (ripsaw set --disk auto).")
        case "disk space":
            return HoldWords(why:"Waiting for disk space: each task may write more than is free on its disk after the space set aside for running tasks.",
                             setting:"Its submitter set --disk-need.")
        case "disk turn":
            return HoldWords(why:"Waiting its turn for disk space: an earlier task needs more room than is free, so it starts first and no one takes the space it waits for.")
        case "draining other tasks":
            return HoldWords(why:"Runs alone next: waiting for other runs' running tasks to end.",setting:"Its submitter used --solo.")
        case "waiting for ordinary jobs":
            return HoldWords(why:"Runs alone next: runs that were waiting each get a turn first.",setting:"Its submitter used --solo.")
        case "interlude":
            let left = pool?.solo?.interludeLeft.map { " (\($0))" } ?? ""
            return HoldWords(why:"Runs alone next: other work runs for an interlude\(left) first, so the host isn't held by solos back to back.",
                             setting:"The solo gap (ripsaw set --solo-gap).")
        case "", "unreported":
            return HoldWords(why:"Waiting; this host's Ripsaw didn't say why.")
        default:
            if let run = soloHoldRun(reason) {
                return HoldWords(why:"Waiting for solo run \(run) to run alone; other runs start again when it ends.",setting:"That run used --solo.")
            }
            let w = waitWords(reason)
            return HoldWords(why:w.prefix(1).uppercased() + w.dropFirst() + ".")
        }
    }
}

/// One run inside an open job, saying what it is rather than repeating
/// the job's counts: "Run 9332 · running 12m 04s · 1.2 CPUs", or
/// "Run 9334 · 3 finished · 1 running · 5 waiting · 1.4 CPUs".
func runLine(_ job: Group, now stamp: Int, cpus: Double?, hold: String?) -> String {
    var parts = ["Run " + String(job.progress?.job_id ?? 0)]
    if let p = job.progress, p.total == 1 {
        if job.live > 0 {
            parts.append("running" + (p.first_start_ms.map { $0 > 0 && stamp >= $0 ? " " + duration((stamp-$0)/1000) : "" } ?? ""))
        } else if job.queued > 0 { parts.append("waiting") }
        else { parts.append(p.failed > 0 ? "failed" : p.withdrawn > 0 ? "cancelled" : "finished") }
    } else if let p = job.progress {
        if p.completed > 0 || job.queued > 0 { parts.append("\(p.done.formatted()) finished") }
        if p.failed > 0 { parts.append("\(p.failed.formatted()) failed") }
        if job.live > 0 { parts.append("\(job.live.formatted()) running") }
        if job.queued > 0 { parts.append("\(job.queued.formatted()) waiting") }
    }
    if job.live > 0, let cpus { parts.append(String(format:"%.1f CPUs",cpus)) }
    if job.queued > 0, let hold { parts.append(hold) }
    return parts.joined(separator:" · ")
}

/// Exponentially damped averages over 10 s, 1 min and 5 min, as the kernel
/// computes the CPU load average. The first sample seeds all three.
struct LoadAverage {
    static let spans: [Double] = [10,60,300]
    private(set) var values: [Double]?

    mutating func add(_ value: Double?, seconds: Double) -> [Double]? {
        guard let value, value.isFinite, value >= 0, seconds > 0 else { values = nil; return nil }
        values = values.map { old in
            zip(old,Self.spans).map { avg,span in
                let keep = exp(-seconds/span)
                return avg*keep + value*(1-keep)
            }
        } ?? Array(repeating:value,count:3)
        return values
    }
}

/// Flag names the app quotes. The v0.5 rename may rename these; the old
/// names stay valid as aliases, so only this one place needs to change.
enum Flag {
    /// A job's (name's) shared task limit, standing or per run (--max-label before v0.5).
    static let jobLimit = "--max-job"
    /// One run's at-a-time limit.
    static let runLimit = "--max"
}

/// The run a "solo job N" hold names, also as a renamed feed's "solo run N".
func soloHoldRun(_ reason: String) -> String? {
    for prefix in ["solo job ", "solo run "] where reason.hasPrefix(prefix) { return String(reason.dropFirst(prefix.count)) }
    return nil
}

/// A run's times in words: "Submitted 3:04 PM · waited 2m 03s · running 12m 04s".
/// Parts the feed didn't send are left out.
func runTiming(submitted: Int?, started: Int?, now: Int, running: Bool,
               clock: (Int) -> String = { Date(timeIntervalSince1970:Double($0)/1000).formatted(date:.omitted,time:.shortened) }) -> String? {
    var parts = [String]()
    let submitted = submitted.flatMap { $0 > 0 ? $0 : nil }, started = started.flatMap { $0 > 0 ? $0 : nil }
    if let submitted { parts.append("Submitted " + clock(submitted)) }
    if let started {
        if let submitted, started >= submitted { parts.append("waited " + duration((started - submitted) / 1000)) }
        if now >= started { parts.append((running ? "running " : "started ") + duration((now - started) / 1000) + (running ? "" : " ago")) }
    } else if let submitted, now >= submitted {
        parts.append("waiting " + duration((now - submitted) / 1000))
    }
    return parts.isEmpty ? nil : parts.joined(separator:" · ")
}

/// Which Overview rows are open. Job rows (by Group.id) are kept per host
/// and saved across launches; run rows last while the app runs. Each list
/// keeps the most recently opened `kept` rows.
struct OpenRows: Equatable {
    static let kept = 64
    private(set) var jobs: [String:[String]] = [:]
    private(set) var runs: [String:[String]] = [:]

    init(saved: [String:[String]]? = nil) {
        jobs = (saved ?? [:]).mapValues { Array($0.suffix(Self.kept)) }.filter { !$0.value.isEmpty }
    }

    /// What to save: the open job rows by host.
    var saved: [String:[String]] { jobs }

    func isOpen(_ id: String, host: String) -> Bool { jobs[host]?.contains(id) == true }
    func isRunOpen(_ id: String, host: String) -> Bool { runs[host]?.contains(id) == true }
    func anyOpen(host: String) -> Bool { !(jobs[host] ?? []).isEmpty || !(runs[host] ?? []).isEmpty }

    mutating func set(_ id: String, open: Bool, host: String) { Self.set(&jobs, id, open, host) }
    mutating func setRun(_ id: String, open: Bool, host: String) { Self.set(&runs, id, open, host) }
    mutating func toggle(_ id: String, host: String) { set(id, open:!isOpen(id, host:host), host:host) }
    mutating func toggleRun(_ id: String, host: String) { setRun(id, open:!isRunOpen(id, host:host), host:host) }

    /// Option-click: every visible job row takes the clicked row's new state,
    /// as in a Finder outline.
    mutating func toggleAll(_ clicked: String, visible: [String], host: String) {
        let open = !isOpen(clicked, host:host)
        for id in visible { set(id, open:open, host:host) }
        set(clicked, open:open, host:host)
    }

    private static func set(_ table: inout [String:[String]], _ id: String, _ open: Bool, _ host: String) {
        var list = table[host] ?? []
        list.removeAll { $0 == id }
        if open { list.append(id) }
        if list.count > kept { list.removeFirst(list.count - kept) }
        table[host] = list.isEmpty ? nil : list
    }
}

/// The run rows under an open job: running first (longest running first),
/// then waiting (longest waiting first), then the rest by ID. The feed lists
/// at most 40 runs; on this Mac local status adds the rest.
struct RunList {
    /// Runs shown before "Show N more".
    static let page = 20
    /// The most one "Show N more" adds, so a huge job never lays out thousands of rows at once.
    static let step = 200
    var shown: [Group] = []
    /// Runs listed but not shown yet: the "Show N more" count.
    var more = 0
    /// Runs the feed left out that no list here can show: "and N more runs".
    var unlisted = 0

    init(feed: [Group], local: [Group] = [], omitted: Int = 0, limit: Int = RunList.page) {
        var all = feed
        let known = Set(feed.compactMap { $0.progress?.job_id })
        let extra = local.filter { $0.progress?.job_id.map { !known.contains($0) } ?? false }
        all += extra
        let sorted = Self.ordered(all)
        shown = Array(sorted.prefix(Swift.max(0,limit)))
        more = sorted.count - shown.count
        unlisted = Swift.max(0, omitted - extra.count)
    }

    /// How many the next "Show N more" adds.
    var next: Int { Swift.min(more, Self.step) }

    static func ordered(_ runs: [Group]) -> [Group] {
        func rank(_ g: Group) -> Int { g.live > 0 ? 0 : g.queued > 0 ? 1 : 2 }
        func id(_ g: Group) -> Int { g.progress?.job_id ?? Int.max }
        // When it started running, or was submitted. A run without that time
        // follows those with one, by ID, which is submission order.
        func since(_ g: Group) -> Int {
            guard rank(g) < 2 else { return 0 }
            let p = g.progress
            return (rank(g) == 0 ? p?.first_start_ms : p?.submitted_ms).flatMap { $0 > 0 ? $0 : nil } ?? Int.max
        }
        return runs.sorted { a, b in
            (rank(a), since(a), id(a)) < (rank(b), since(b), id(b))
        }
    }
}

/// A memory size, counted by 1024: "640 MB", "1.2 GB".
func sizeText(_ n: UInt64) -> String {
    let mb = Double(n) / 1_048_576
    if mb < 999.5 { return "\(Int(mb.rounded())) MB" }
    return String(format:"%.1f GB", mb / 1024)
}

/// A job's weight, memory need and memory in use, as a v0.5 watch feed
/// sends them, so a remote host's popover can show them.
struct FeedFacts: Codable, Equatable {
    var weight: Int
    var requested_weight: Int?
    /// "standing" (set --project), "capped" (--max-weight) or "submitted".
    var weight_source: String?
    var memory_need_bytes: UInt64?
    var memory_need_source: String?
    var memory_p90_bytes: UInt64?
    var memory_samples: Int?
    var memory_bytes: UInt64?
    var memory_tasks: Int?
}

/// What a job's details popover says beyond holds and timing: its limits and
/// where each comes from, its weight, memory need and memory in use. The
/// watch feed carries the limits, and from v0.5 also weight, memory need and
/// memory in use. Local status (`status` and `tasks`) adds detail on this
/// Mac. An older remote pool sends none of them: they stay nil and
/// `localOnly` says why.
struct JobFacts {
    struct Line: Equatable {
        let name: String
        let value: String
        var source: String?
    }
    var limits: [Line] = []
    var weight: Line?
    var memory: Line?
    var memoryInUse: Line?
    var solo: Line?
    /// The figures the feed lacks, named, when local status isn't here.
    var localOnly: String?

    init(group g: Group, runs: [Group], status: Status?, tasks: [Int:[Attempt]] = [:], pool: Pool?) {
        let mine = status?.jobs.filter { $0.label == g.label } ?? []
        // Limits, each with the lever behind it.
        if let n = g.max_label {
            let source: String?
            if let standing = (status?.label_limits ?? pool?.label_limits)?[g.label], standing == n {
                source = "standing: ripsaw set --job \(g.label) \(Flag.jobLimit) \(n)"
            } else if status != nil || pool?.label_limits != nil || g.facts != nil {
                source = "from a run's \(Flag.jobLimit) \(n)"
            } else { source = "shared by all its runs (\(Flag.jobLimit))" }
            limits.append(Line(name:"Job limit", value:Self.atATime(n), source:source))
        }
        let caps = (runs.isEmpty ? [g] : runs).compactMap { $0.progress?.max }.filter { $0 > 0 }
        if let lo = caps.min(), let hi = caps.max() {
            let value = lo == hi ? Self.atATime(lo) + (runs.count > 1 ? " each" : "") : "\(lo.formatted())–\(hi.formatted()) at a time, by run"
            limits.append(Line(name:"Run limit", value:value, source:"its submitter's \(Flag.runLimit)"))
        }
        let timeouts = Set((runs.isEmpty ? [g] : runs).compactMap { $0.progress?.timeout_ms }.filter { $0 > 0 })
        if timeouts.count == 1, let t = timeouts.first {
            limits.append(Line(name:"Time limit", value:taskTime(Double(t)/1000) + " per task", source:"--timeout"))
        }
        if let p = pool {
            limits.append(Line(name:"Host limit", value:taskCount(p.max_live,"task") + " at once, all runs", source:"ripsaw set --max"))
        }
        if let s = pool?.solo, s.label == g.label {
            let state = s.state == "interlude" ? "waits for the interlude" + (s.interludeLeft.map { " (\($0))" } ?? "") + " so other work can run" : s.title.lowercased()
            solo = Line(name:"Solo", value:"Run \(s.id) " + state)
        }
        guard let status else {
            if let f = g.facts {
                feedFacts(f,label:g.label,pool:pool)
            } else {
                localOnly = "Weight, memory need and memory in use need Ripsaw 0.5 or later on this host."
            }
            return
        }
        // The project's weight in force, and why it is that number.
        let lead = mine.first { $0.running > 0 } ?? mine.first
        if let j = lead, let w = j.weight {
            let project = String(g.label.prefix { $0 != ":" })
            let source: String
            if let standing = status.project_weights?[project], standing == w {
                source = "standing for \(project): ripsaw set --project \(project) --weight \(w)"
            } else if let asked = mine.compactMap(\.requested_weight).first {
                source = "asked \(asked), capped by --max-weight" + (status.max_weight.map { " \($0)" } ?? "")
            } else {
                source = "its project's run --weight"
            }
            weight = Line(name:"Weight", value:"\(w) for \(project)", source:source)
        }
        if let j = mine.first(where:{ $0.memory_need_bytes != nil && $0.running > 0 }) ?? mine.first(where:{ $0.memory_need_bytes != nil }),
           let need = j.memory_need_bytes {
            memory = Line(name:"Memory need", value:sizeText(need) + " per task",
                          source:Self.needSource(j.memory_need_source,p90:j.memory_p90_bytes,samples:j.memory_samples))
        } else if !mine.isEmpty {
            memory = Line(name:"Memory need", value:"none", source:"no --memory-need or --memory-max, so memory never holds it")
        }
        let ids = Set(mine.map(\.id))
        let live = ids.flatMap { tasks[$0] ?? [] }
        let used = live.compactMap(\.memory_bytes)
        if !used.isEmpty {
            memoryInUse = Line(name:"Memory in use", value:sizeText(used.reduce(0,+)),
                               source:"across " + taskCount(used.count,"running task"))
        }
    }

    static func atATime(_ n: Int) -> String { n == 1 ? "1 at a time" : "up to \(n.formatted()) at a time" }

    static func weightSource(_ source: String?, project: String, weight w: Int, asked: Int?, maxWeight: Int?) -> String {
        switch source {
        case "standing"?: return "standing for \(project): ripsaw set --project \(project) --weight \(w)"
        case "capped"?: return "asked \(asked.map(String.init) ?? "more"), capped by --max-weight" + (maxWeight.map { " \($0)" } ?? "")
        default: return "its project's run --weight"
        }
    }

    static func needSource(_ source: String?, p90: UInt64?, samples: Int?) -> String {
        switch source {
        case "learned"?:
            return "learned: p90 " + (p90.map(sizeText) ?? "peak") + " × 1.25" + (samples.map { " from " + taskCount($0,"task") } ?? "")
        case "declared"?: return "declared with --memory-need; learned use replaces it after 5 tasks"
        case "pinned"?: return "pinned with --memory-need SIZE!"
        case "cap"?: return "its --memory-max cap"
        case let other?: return other
        case nil: return "--memory-need"
        }
    }

    /// The same lines from a v0.5 feed, for a host without local status.
    private mutating func feedFacts(_ f: FeedFacts, label: String, pool: Pool?) {
        let project = String(label.prefix { $0 != ":" })
        weight = Line(name:"Weight", value:"\(f.weight) for \(project)",
                      source:Self.weightSource(f.weight_source,project:project,weight:f.weight,asked:f.requested_weight,maxWeight:pool?.max_weight))
        if let need = f.memory_need_bytes {
            memory = Line(name:"Memory need", value:sizeText(need) + " per task",
                          source:Self.needSource(f.memory_need_source,p90:f.memory_p90_bytes,samples:f.memory_samples))
        } else {
            memory = Line(name:"Memory need", value:"none", source:"no --memory-need or --memory-max, so memory never holds it")
        }
        if let used = f.memory_bytes, used > 0 {
            memoryInUse = Line(name:"Memory in use", value:sizeText(used),
                               source:"across " + taskCount(f.memory_tasks ?? 0,"running task"))
        }
    }
}
