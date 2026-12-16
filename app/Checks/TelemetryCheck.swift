// Read-only smoke test with a live local pool and two trusted Linux aliases.
// Exercise the real monitor without a chart, an open window or a shared config.
import Foundation

@main struct TelemetryCheck {
    @MainActor private static func stallDashboard() {
        Thread.sleep(forTimeInterval:12)
    }

    @MainActor static func main() async throws {
        let args = CommandLine.arguments
        guard args.count == 3 else { print("Pass two live SSH aliases."); exit(2) }
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        defer { try? FileManager.default.removeItem(at:dir) }
        var file = TargetFile(url:dir.appendingPathComponent("config.json"))
        try file.load()
        for alias in args.dropFirst() { try file.change(add:alias) }
        let m = Monitor(configURL:file.url)
        defer { m.shutdown() }
        m.ensureStarted()
        let targets = m.targets
        func check(_ t:SystemTarget) -> Int {
            m.switchTo(t)
            let n = m.session.history.values.count, cores = m.processorHistory.count
            print(t.name, n, "overviews,", cores, "per-CPU intervals", m.session.message)
            precondition(m.endpoint.alias == t.alias && m.session.connected)
            precondition(n > 5 && cores > 5 && !m.processorFailure)
            precondition(m.processorHistory.last?.loads.count == m.current?.system.host?.cpus)
            return cores
        }
        try await Task.sleep(for:.seconds(5))
        // Simulate a stalled dashboard in this isolated observer. The independent
        // watch keeps collecting while the main actor cannot consume updates.
        let before = targets.map(check)
        stallDashboard()
        try await Task.sleep(for:.seconds(2))
        var holes = false
        for (t,n) in zip(targets,before) {
            m.switchTo(t)
            let rows = m.processorHistory
            let tail = rows.dropFirst(max(0,n-1))
            let gaps = zip(tail,tail.dropFirst()).map { $1.start - $0.end }
            let longest = tail.map { $0.end - $0.start }.max() ?? 0
            print(t.name, "added", rows.count-n, "largest gap (ms)", gaps.max() ?? 0,
                  "longest interval (ms)", longest)
            if rows.count-n < 44 || gaps.contains(where: { $0 != 0 }) || longest > 1000 { holes = true }
        }
        if holes { print("Lost processor coverage during the dashboard stall"); exit(1) }
        let initial = targets.map(check)
        m.setPaused(true,for:targets[1])
        m.switchTo(targets[1])
        precondition(m.paused && m.session.stale)
        let saved = m.processorHistory.count, stamp = m.current?.stamp
        m.reloadTargets()
        try await Task.sleep(for:.seconds(13))
        precondition(m.paused && m.processorHistory.count == saved && m.current?.stamp == stamp)
        precondition(check(targets[0]) > initial[0]+30)
        precondition(check(targets[2]) > initial[2]+30)
        m.setPaused(false,for:targets[1])
        try await Task.sleep(for:.seconds(5))
        _ = check(targets[1])
        precondition(m.current?.stamp != stamp)
        precondition(m.editTargets(remove:targets[1]))
        precondition(m.endpoint.alias.isEmpty && m.targets.count == 2)
        m.setPaused(true,for:targets[0])
        m.shutdown()
        let relaunched = Monitor(configURL:file.url)
        defer { relaunched.shutdown() }
        relaunched.ensureStarted()
        try await Task.sleep(for:.seconds(4))
        precondition(relaunched.paused && relaunched.current == nil && relaunched.processorHistory.isEmpty)
        relaunched.switchTo(targets[2])
        precondition(relaunched.endpoint.alias == targets[2].alias && relaunched.processorHistory.count > 5)
        print("Passed preloading, pause, retention, resume, removal and relaunch.")
    }
}
