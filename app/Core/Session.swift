import Foundation

enum Sheet: String, Identifiable {
    case submit, pool, help, output, inspector, settings
    var id: String { rawValue }
}

struct Session {
    var generation = ""
    var hostname = ""
    /// The pool's release tag and start time, from the watch hello.
    var release: String?
    var started: Int?
    var supportsRates = false
    /// The feed carries each overview's per-CPU ticks (v0.5.1).
    var supportsTicks = false
    /// The host's kinds of core, if it has more than one (v0.5.13).
    var cores: [CoreClass] = []
    /// The feed carries the host's memory (v0.5.2).
    var supportsMemory = false
    /// The pool sends each job's command and failures in the feed.
    var supportsDetail = false
    /// Commands by job ID. The feed sends each once per connection.
    private(set) var commands: [Int:String] = [:]
    /// Each run's working directory, sent once with its command.
    private(set) var dirs: [Int:String] = [:]
    /// Each run's run --name, sent once with its command.
    private(set) var names: [Int:String] = [:]
    var current: Reading?
    var detail: Snapshot?
    var history = History()
    struct FinishedRow {
        var group: Group
        let index: Int
        let time: TimeInterval
        /// "24m 10s elapsed", as it ended.
        var elapsed: String?
    }
    private(set) var finishing: [FinishedRow] = []
    // Terminal events this session has seen.
    private(set) var finished = 0
    private(set) var failed = 0
    private(set) var cancelled = 0
    // Tasks inside the jobs that ended, each job counted once. Older pools
    // send no totals, so the band counts these.
    private(set) var tasksFinished = 0
    private(set) var tasksFailed = 0
    private var ended = Set<Int>()
    // The band counts outcomes since this session first saw the host.
    private(set) var since: Date?
    var stale = true
    var message = "Connecting…"
    var oneShot = false
    var detailEpoch = 0
    var connected: Bool { current != nil && !stale }

    /// Whether this reading needs a redraw of the window after `old` was the
    /// latest: it crosses a half second, or more than figures changed.
    func redraws(after old: Session) -> Bool {
        guard let now = current, let before = old.current, generation == old.generation, stale == old.stale,
              now.stream == before.stream, !history.breaks.contains(now.seq),
              now.phase == before.phase, now.pool.solo == before.pool.solo else { return true }
        return now.stamp / History.textMS != before.stamp / History.textMS
    }
    var solo: Solo? { current?.pool.solo }

    mutating func clearDetail() {
        detail = nil
        detailEpoch += 1
    }

    mutating func disconnect(_ error: String) {
        stale = true
        message = error
        detailEpoch += 1
        finishing.removeAll()
        current?.system.clearRates()
        history.gap()
    }

    mutating func accept(_ update: Update, uptime: Double) {
        switch update {
        case let .hello(id,name,_,rates,detail,release,started,ticks,memory,cores):
            if generation != id { self = Session() }
            generation = id
            hostname = name
            self.release = release
            self.started = started
            supportsRates = rates
            supportsDetail = detail
            supportsTicks = ticks
            supportsMemory = memory
            self.cores = cores
        case .reading(var sample):
            finishing.removeAll { item in
                uptime - item.time > 2 || sample.groups.contains { $0.id == item.group.id && $0.progress?.job_id != item.group.progress?.job_id }
            }
            for g in sample.groups {
                for p in [g.progress].compactMap({ $0 }) + (g.progress?.jobs ?? []) {
                    if let id = p.job_id, let line = p.commandLine { commands[id] = line }
                    if let id = p.job_id, let dir = p.dir { dirs[id] = dir }
                    if let id = p.job_id, let name = p.name { names[id] = name }
                }
            }
            if commands.count > 4096 { commands.removeAll() }
            if dirs.count > 4096 { dirs.removeAll() }
            if names.count > 4096 { names.removeAll() }
            // Later frames leave the name out: put it back on each run's row.
            for i in sample.groups.indices {
                if let id = sample.groups[i].progress?.job_id, let name = names[id] { sample.groups[i].progress?.name = name }
                for k in sample.groups[i].progress?.jobs?.indices ?? 0..<0 {
                    if let id = sample.groups[i].progress?.jobs?[k].job_id, let name = names[id] {
                        sample.groups[i].progress?.jobs?[k].name = name
                    }
                }
            }
            if sample.pool.release == nil { sample.pool.release = release }
            if sample.pool.started_ms == nil { sample.pool.started_ms = started }
            current = history.add(sample, uptime: uptime)
            if since == nil { since = Date() }
            stale = false
            message = ""
        case .gap:
            clearDetail()
            disconnect("Missing observations. Waiting for a fresh overview…")
        case let .solo(value, stamp):
            guard !stale else { return }
            history.transition(value, at: stamp)
            current?.pool.solo = value
            detailEpoch += 1
        case .completions(let jobs):
            for job in jobs { accept(.finished(job),uptime:uptime) }
        case .finished(let job):
            if job.result == "success", job.total > 0, job.done == job.total,
               let groups = current?.groups,
               let i = groups.firstIndex(where:{ $0.label == job.label && $0.progress?.job_id == job.id }) {
                var row = groups[i]
                row.live = 0; row.queued = 0; row.holds = [:]; row.cpus = 0
                let last = row.progress
                row.progress = InputProgress(total:job.total,done:job.done,failed:0,withdrawn:0,job_id:job.id)
                row.progress?.first_start_ms = last?.first_start_ms
                if var t = row.tally, let last {
                    t.done += job.done - last.done
                    row.tally = t
                }
                // A run may end while its job has more to come: that is no finish.
                if !row.tasks.declared || row.tasks.toCome == 0 {
                    let elapsed = current.flatMap { History.elapsed(row,at:$0.stamp) }
                    finishing.append(FinishedRow(group:row,index:i,time:uptime,elapsed:elapsed))
                    if finishing.count > 16 { finishing.removeFirst() }
                }
            }
            finished += 1
            if job.result == "failure" { failed += 1 }
            if job.result == "cancelled" { cancelled += 1 }
            if ended.insert(job.id).inserted {
                tasksFinished += Swift.max(0,job.done)
                tasksFailed += Swift.max(0,job.failed)
                if ended.count > 100_000 { ended.removeAll() }
            }
            commands[job.id] = nil
            dirs[job.id] = nil
            names[job.id] = nil
            if detail?.detail?.jobs.contains(where: { $0.id == job.id }) == true { detailEpoch += 1 }
        }
    }

    mutating func passive(_ snapshot: Snapshot) {
        let frame = snapshot.reading
        if generation != frame.stream { self = Session() }
        generation = frame.stream
        oneShot = true
        accept(.reading(frame), uptime: ProcessInfo.processInfo.systemUptime)
        detail = snapshot
        message = "Snapshot · refresh manually"
    }
}

struct SavedResult: Decodable {
    let id, code: Int
    let error: String?
    static func read(_ path: String) -> SavedResult? {
        let file = URL(fileURLWithPath: path, isDirectory: true).appendingPathComponent("result.json")
        guard let info = try? file.resourceValues(forKeys:[.isRegularFileKey,.fileSizeKey]),
              info.isRegularFile == true, (info.fileSize ?? Int.max) < 65536,
              let data = try? Data(contentsOf: file) else { return nil }
        return try? JSONDecoder().decode(SavedResult.self, from: data)
    }
}

enum WatchEvent {
    case change(Update)
    case exit(Exit)
    case error(String)
}

extension Child {
    // Batch adjacent completions only when the dashboard falls behind. Keep
    // every overview, gap and solo transition in order and bound both queues.
    func events() -> AsyncStream<WatchEvent> {
        let capacity = 512
        return AsyncStream(bufferingPolicy: .bufferingNewest(capacity)) { continuation in
            continuation.onTermination = { [weak self] _ in self?.stop() }
            DispatchQueue.global(qos: .userInitiated).async {
                defer { continuation.finish() }
                var batch = [Completion]()
                var backlog = false
                func send(_ update:Update) throws {
                    guard case .enqueued(let remaining) = continuation.yield(.change(update)) else {
                        throw MonitorError.failure("Watch reader fell behind. Reconnecting…")
                    }
                    backlog = capacity - remaining > 64
                }
                func flush() throws {
                    guard !batch.isEmpty else { return }
                    let jobs = batch
                    batch = []
                    try send(.completions(jobs))
                }
                do {
                    var decoder = Framer()
                    let result = try self.drain { data in
                        try decoder.append(data) { event in
                            // Bound the text in each batch to 32 KB.
                            if backlog, case .finished(let job) = event,
                               job.label.utf8.count + job.result.utf8.count <= 1024 {
                                batch.append(job)
                                if batch.count == 32 { try flush() }
                                return
                            }
                            try flush()
                            if case .reading = event { self.renew(6) }
                            try send(event)
                        }
                    }
                    try flush()
                    try decoder.finish()
                    continuation.yield(.exit(result))
                } catch {
                    try? flush()
                    continuation.yield(.error(error.localizedDescription))
                }
            }
        }
    }
}
