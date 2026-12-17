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
    var exclusive: Bool { state == "active" || state == "ending" }
    var title: String {
        switch state {
        case "waiting": return "Solo waiting"
        case "draining": return "Draining"
        case "active": return "Solo active"
        case "ending": return "Solo ending"
        default: return "Unknown solo state"
        }
    }
}

struct Job: Decodable, Identifiable {
    let id: Int
    let label: String
    let total, running, waiting, done, failed: Int
    var weight, submitted_ms, disk_wait_ms: Int?
    var held, output_dir: String?
    var solo: Bool?
    var resolved: Int { done + failed }

    func matches(_ other: Job) -> Bool {
        id == other.id && label == other.label && submitted_ms != nil && submitted_ms == other.submitted_ms
    }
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
    struct Memory: Decodable { let state: String }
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
    let jobs: [Job]
    let tasks: [Attempt]
}

struct InputProgress: Codable {
    let total, done, failed, withdrawn: Int
    let job_id: Int?
    var first_start_ms: Int?
    var submitted_ms: Int?
    var started: Int?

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

struct Group: Codable, Identifiable {
    let label: String
    var jobs = 0, live = 0, queued = 0
    var cpus: Double? = 0
    var holds: [String:Int] = [:]
    var other: Bool?
    var progress: InputProgress?
    var band: Int?
    var id: String { other == true ? "remainder" : "label:" + label }
    var taskSummary: String {
        if let p = progress {
            // Every count, in the order work moves: done, failed, running, waiting.
            if p.total == 1 {
                return p.done == 1 ? "Done" : p.failed == 1 ? "Failed" : live > 0 ? "Running" : "Waiting"
            }
            var parts = ["\(p.done.formatted()) of \(p.total.formatted()) done"]
            if p.failed > 0 { parts.append("\(p.failed.formatted()) failed") }
            if live > 0 { parts.append("\(live.formatted()) running") }
            if queued > 0 { parts.append("\(queued.formatted()) waiting") }
            return parts.joined(separator:" · ")
        }
        // Running + waiting excludes previously completed tasks on older feeds.
        let count = live > 0 ? live : queued
        let tasks = count.formatted() + (count == 1 ? " task" : " tasks")
        if live == 0 { return tasks + " waiting" }
        return tasks + " running" + (queued > 0 ? " • \(queued.formatted()) waiting" : "")
    }

    var reason: String {
        if holds.count > 1 { return "\(holds.count) reasons" }
        return holds.keys.first ?? ""
    }
    mutating func combine(_ item: Group) {
        jobs += item.jobs
        live += item.live
        queued += item.queued
        if let a = cpus, let b = item.cpus { cpus = a + b } else { cpus = nil }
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
}

struct Metrics: Codable {
    var host: Host?
    var alignedCPU: Bool?
    var memory_state = "unavailable"
    var memory_guard: Bool?
    var disk_mode, disk_state: String?
    var disk_waiting, io_sample_ms: Int?
    var read_bytes_per_sec, write_bytes_per_sec, rx_bytes_per_sec, tx_bytes_per_sec: Double?

    mutating func clearRates() {
        io_sample_ms = nil
        read_bytes_per_sec = nil
        write_bytes_per_sec = nil
        rx_bytes_per_sec = nil
        tx_bytes_per_sec = nil
    }
}

// Full details only live in the current snapshot. History keeps small projections.
struct Reading: Identifiable {
    let stream: String
    let seq: Int
    let stamp: Int
    var pool: Pool
    var groups: [Group]
    var system: Metrics
    var id: String { "\(stream):\(seq)" }
    var date: Date { Date(timeIntervalSince1970: Double(stamp) / 1000) }
    var phase: String { pool.solo?.state ?? "shared" }
    var used: Double? {
        guard groups.allSatisfy({ $0.cpus != nil }) else { return nil }
        return groups.reduce(0) { $0 + ($1.cpus ?? 0) }
    }

    // Only measured work contributes to the stack. Never infer a missing
    // band's height from another workload or expose a subtotal as pool use.
    func cpuBand(_ band: Int) -> ClosedRange<Double>? {
        var base = 0.0, amount = 0.0
        var measured = false
        for group in groups {
            guard let rate = group.cpus, rate >= 0 else { continue }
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

    func cpu(_ job: Job) -> Double? {
        let items = byJob[job.id] ?? []
        guard items.count == job.running, items.allSatisfy({ $0.measured != nil }) else { return nil }
        return items.reduce(0) { $0 + $1.cpus }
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
                throw MonitorError.failure("Inconsistent job counters")
            }
            let a = tasks[j.id] ?? []
            let present = a.count == j.running && a.allSatisfy { $0.measured != nil }
            let cpu = present ? a.reduce(0) { $0 + $1.cpus } : nil
            let holds = j.waiting > 0 ? [j.held ?? "unreported":j.waiting] : [:]
            labels[j.label, default: Group(label: j.label)].combine(
                Group(label: j.label, jobs: 1, live: j.running, queued: j.waiting, cpus: cpu, holds: holds))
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
            var other = Group(label: "Other", other: true)
            for item in top.dropFirst(16) { other.combine(item) }
            groups = Array(top.prefix(16)) + [other]
        }
        let pool = Pool(pid: s.pid, budget: s.budget, balance: s.balance, charge: Double(s.budget) - s.balance,
                        max_live: s.max_live, sample_ms: s.sample_ms, jobs: s.jobs.count, live: s.tasks.count,
                        queued: queued, starts: s.starts.map(String.init), solo: s.solo)
        let metrics = Metrics(host: s.host, memory_state: s.memory?.state ?? "unavailable", memory_guard: s.memory_pressure,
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
            throw MonitorError.failure(state == "stale" ? "Observer lost contact with the pool" : "Observer unavailable")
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
              ["shared", "waiting", "draining", "active", "ending"].contains(phase),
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
