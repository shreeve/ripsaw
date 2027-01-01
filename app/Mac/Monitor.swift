import SwiftUI
import AppKit

@MainActor
@Observable
final class Monitor {
    let timeScale = TimeScaleSetting()
    private var displayed: Feed
    private var pending: Feed?
    @ObservationIgnored private var feeds: [String:Feed] = [:]
    var connecting: String?
    var endpoint: Endpoint { displayed.endpoint }
    var session: Session {
        get { displayed.session }
        set { displayed.session = newValue }
    }
    var sheet: Sheet? {
        didSet { if sheet != nil, pending != nil { cancelPending() } }
    }
    var windowWidth: CGFloat = 1240
    var filter = ""
    /// Open job and run rows, by Group.id, per host. Job rows are saved across
    /// launches. While a row that needs it is open on this Mac's host, local
    /// status refreshes every second for tasks, commands and runs past the feed's 40.
    private(set) var rows: OpenRows {
        didSet {
            guard rows != oldValue else { return }
            if rows.saved != oldValue.saved && !previewing { UserDefaults.standard.set(rows.saved, forKey:"openJobs") }
            follow()
        }
    }
    /// The job (Group.id) whose details popover is showing.
    var details: String? { didSet { if details != oldValue { follow() } } }
    /// Runs shown under an open job past the first 20, by job Group.id.
    var runLimits: [String:Int] = [:]
    /// A row just opened, for the list to scroll into view.
    var reveal: String?
    var busyDetail = false
    private var request = 0
    @ObservationIgnored private var follower: Task<Void,Never>?
    var problem: String?
    var busy = false
    private var config: TargetFile
    var targets: [SystemTarget] {
        #if DEBUG
        if let previewTargets { return previewTargets }
        #endif
        return config.targets
    }
    #if DEBUG
    var previewTray: NSWindow?
    /// Design checks: rows shown open whatever the open set says.
    var expandedAtLaunch: [String] = []
    /// Design checks: hosts and sessions for the Overview popover, and whether it opens at launch.
    var previewTargets: [SystemTarget]?
    var previewSessions: [String:Session] = [:]
    /// Design checks: the displayed host's heatmap.
    var previewIntervals: [CPUInterval] = []
    var overviewAtLaunch = false
    #endif
    var previewing: Bool {
        #if DEBUG
        return UserDefaults.standard.string(forKey:"fixture") != nil
        #else
        return false
        #endif
    }
    var output = ""
    /// Small, Medium (the default) and Large: 0, 1, 2. Scales the main window's
    /// text, spacing and panels; the charts redraw at whatever size they get.
    var viewSize: Int { didSet { UserDefaults.standard.set(viewSize, forKey:"uiSize"); UI.scale = UI.scales[viewSize] } }
    var appearance: String { didSet { UserDefaults.standard.set(appearance, forKey:"appearance"); applyAppearance() } }
    var network: Bool { didSet { UserDefaults.standard.set(network, forKey:"network") } }
    var theme: Theme { didSet { UserDefaults.standard.set(theme.rawValue, forKey:"theme"); Theme.current = theme } }

    var current: Reading? { session.current }
    var standing: Standing { displayed.standing }
    /// Size and theme. `ui()` and `themed()` read statics, which don't redraw a
    /// view, so a view that reads no `session` reads this to follow a change.
    var look: (size: Int, theme: Theme) { (viewSize,theme) }
    var active: Bool { pending == nil && standing.connected && !endpoint.remote && !busy }
    var canSubmit: Bool { active || (pending == nil && !endpoint.remote && !busy && standing.message == "No running pool") }
    var row: CGFloat { ui(46) }
    var jobRow: CGFloat { ui(37) }
    var font: CGFloat { ui(13) }
    init(configURL:URL? = nil) {
        config = TargetFile(url:configURL)
        let d = UserDefaults.standard
        displayed = Feed(Endpoint(executable:d.string(forKey:"cli") ?? Endpoint.defaultCLI,
                            home:d.string(forKey:"poolHome") ?? "",alias:""))
        // The old "size" key only changed job rows, and its Large was today's
        // Medium. Keep Small for anyone who chose it.
        let size = max(0,min(2,d.object(forKey:"uiSize") != nil ? d.integer(forKey:"uiSize") :
            d.object(forKey:"size") != nil && d.integer(forKey:"size") == 0 ? 0 : 1))
        viewSize = size
        UI.scale = UI.scales[size]
        appearance = d.string(forKey:"appearance") ?? "System"
        network = d.object(forKey:"network") as? Bool ?? true
        theme = Theme.current
        rows = OpenRows(saved:d.dictionary(forKey:"openJobs") as? [String:[String]])
        do {
            try config.load()
            displayed.endpoint.displayName = targets.first?.name
        } catch { problem = error.localizedDescription }
        #if DEBUG
        // Design checks: open rows at launch, e.g. -expand "label:emdb:disk|job:4".
        if let rows = d.string(forKey:"expand") {
            expandedAtLaunch = rows.split(separator:"|").map(String.init)
            follow()
        }
        if previewing {
            if d.integer(forKey:"scene") == 36, let target = targets.last {
                displayed.endpoint.displayName = target.name
                displayed.endpoint.alias = target.alias
            }
            do { try loadPreview() } catch { problem = error.localizedDescription }
            for i in previewIntervals { displayed.record(i) }
            if let target = targets.first(where:{ previewSessions[$0.alias] != nil && $0.alias == d.string(forKey:"viewing") }) ?? targets.first(where:{ !$0.local && previewSessions[$0.alias] != nil }) {
                displayed.endpoint.displayName = target.name
                displayed.endpoint.alias = target.alias
                session = previewSessions[target.alias] ?? Session()
            }
        }
        #endif
        follow()
    }

    var paused: Bool { displayed.paused }
    var processorHistory: [CPUInterval] { displayed.processorHistory }
    var processorFailure: Bool { displayed.processorFailure || session.oneShot || current?.system.host == nil }

    func setPaused(_ paused:Bool, for item:SystemTarget) {
        guard !previewing, !busy else { return }
        do {
            try config.setPaused(paused,for:item)
            syncFeeds()
        } catch { problem = error.localizedDescription }
    }

    func resume() {
        if let item = targets.first(where:{ $0.alias == endpoint.alias }) {
            setPaused(false,for:item)
        }
    }

    func applyAppearance() {
        switch appearance {
        case "Light": NSApp.appearance = NSAppearance(named:.aqua)
        case "Dark": NSApp.appearance = NSAppearance(named:.darkAqua)
        default: NSApp.appearance = nil
        }
    }

    func reloadTargets() {
        do {
            try config.load()
            syncFeeds()
        } catch { problem = error.localizedDescription }
    }

    @discardableResult
    func editTargets(add: String? = nil, remove: SystemTarget? = nil) -> Bool {
        do {
            try config.change(add:add,remove:remove)
            syncFeeds()
            return true
        } catch { problem = error.localizedDescription; return false }
    }

    func switchTo(_ item: SystemTarget) {
        guard !busy, sheet == nil, !previewing, let next = feeds[item.alias] else { return }
        select(next)
    }

    func configure(_ source: Endpoint) {
        guard !busy, !previewing else { return }
        if !targets.contains(where:{ $0.alias == source.alias }) {
            do { try config.change(add:source.alias) }
            catch { problem = error.localizedDescription; return }
        }
        let defaults = UserDefaults.standard
        defaults.set(source.executable, forKey:"cli")
        defaults.set(source.home, forKey:"poolHome")
        syncFeeds(settings:source)
        if let next = feeds[source.alias] { select(next) }
    }

    // A configured host owns one feed for as long as the app runs. Only
    // settings that change the data source require a replacement feed.
    private func syncFeeds(settings:Endpoint? = nil) {
        guard !previewing else { return }
        cancelPending()
        let base = settings ?? endpoint
        let selected = endpoint.alias
        var old = feeds
        if old.isEmpty { old[selected] = displayed }
        var next = [String:Feed]()
        for target in targets {
            var source = base
            source.alias = target.alias
            source.displayName = target.name
            let feed: Feed
            if let existing = old[target.alias],
               existing.endpoint.home == source.home, existing.endpoint.executable == source.executable {
                feed = existing
                old.removeValue(forKey:target.alias)
                if feed.endpoint.displayName != source.displayName { feed.endpoint.displayName = source.displayName }
            } else {
                feed = Feed(source)
            }
            feed.setPaused(target.paused)
            next[target.alias] = feed
        }
        for removed in old.values { removed.shutdown() }
        feeds = next
        if let current = next[selected] ?? next[""], current !== displayed { present(current) }
    }

    // If the first reading is still in flight, retain the old machine and
    // its readings together until the new host has data or a definite error.
    private func select(_ next:Feed) {
        cancelPending()
        guard next !== displayed else { return }
        if next.session.current != nil || next.session.message != "Connecting…" {
            present(next)
            return
        }
        pending = next
        next.ready = { [weak self, weak next] in
            guard let self, let next, self.pending === next else { return }
            self.present(next)
        }
        Task { [weak self, weak next] in
            try? await Task.sleep(for:.milliseconds(200))
            guard let self, let next, self.pending === next else { return }
            self.connecting = next.endpoint.name
        }
    }

    private func present(_ next: Feed) {
        next.ready = nil
        displayed = next
        pending = nil
        connecting = nil
        problem = nil
        request += 1
        busyDetail = false
        details = nil
        runLimits = [:]
        filter = ""
        output = ""
        follow()
    }

    private func cancelPending() {
        pending?.ready = nil
        pending = nil
        connecting = nil
    }

    func ensureStarted() { if feeds.isEmpty { syncFeeds() } }

    /// A window can be seen again: draw what arrived meanwhile.
    func show() {
        displayed.show()
        for feed in feeds.values { feed.show() }
    }

    /// One card per configured host, in target order. The shown host uses the
    /// displayed session; every other host has its own feed already running.
    func hostCards(now: Date = Date()) -> [HostCard] {
        targets.map { t in
            let viewing = t.alias == endpoint.alias
            return HostCard(t,session:viewing ? session : otherSession(t.alias),viewing:viewing,now:now)
        }
    }

    private func otherSession(_ alias: String) -> Session {
        if let feed = feeds[alias] { return feed.session }
        #if DEBUG
        if let s = previewSessions[alias] { return s }
        #endif
        return Session()
    }

    /// The Overview card's Reconnect: restart that host's feed now.
    func reconnect(_ item: SystemTarget) {
        guard !previewing, let feed = feeds[item.alias], !feed.paused else { return }
        feed.start()
    }

    /// Stop every feed while the Mac sleeps. `wake()` restarts them.
    func sleep() {
        guard !previewing else { return }
        cancelPending()
        for feed in feeds.values where !feed.paused { feed.suspend("Paused while this Mac sleeps") }
    }

    func shutdown() {
        cancelPending()
        for feed in feeds.values { feed.shutdown() }
        feeds.removeAll()
    }

    func wake() {
        guard !previewing else { return }
        for feed in feeds.values where !feed.paused { feed.start() }
    }

    func start() {
        guard !previewing, !paused else { return }
        cancelPending()
        request += 1
        busyDetail = false
        displayed.start()
    }

    func isOpen(_ id: String) -> Bool {
        #if DEBUG
        if expandedAtLaunch.contains(id) { return true }
        #endif
        return rows.isOpen(id,host:endpoint.alias)
    }

    func isRunOpen(_ id: String) -> Bool {
        #if DEBUG
        if expandedAtLaunch.contains(id) { return true }
        #endif
        return rows.isRunOpen(id,host:endpoint.alias)
    }

    /// Opens or closes a job row. With `all`, every listed job row follows it (Option-click).
    func toggle(_ id: String, all: [String]? = nil) {
        if let all { rows.toggleAll(id,visible:all,host:endpoint.alias); return }
        rows.toggle(id,host:endpoint.alias)
        if isOpen(id) { reveal = id }
    }
    func setOpen(_ id: String, _ open: Bool) {
        rows.set(id,open:open,host:endpoint.alias)
        if open { reveal = id }
    }
    func toggleRun(_ id: String) {
        rows.toggleRun(id,host:endpoint.alias)
        if isRunOpen(id) { reveal = id }
    }

    private var following: Bool {
        #if DEBUG
        if !expandedAtLaunch.isEmpty { return true }
        #endif
        return details != nil || rows.anyOpen(host:endpoint.alias)
    }

    /// Local status is worth a refresh: a popover, an open run, a one-run job
    /// shown open (its run's details), or an open job with runs the feed left out.
    private var needsDetail: Bool {
        #if DEBUG
        if !expandedAtLaunch.isEmpty { return true }
        #endif
        if details != nil { return true }
        guard let groups = current?.groups else { return false }
        return groups.contains { g in
            guard g.other != true, isOpen(g.id) else { return false }
            return g.jobs == 1 || g.members.isEmpty || (g.progress?.omitted_jobs ?? 0) > 0 || g.members.contains { isRunOpen($0.id) }
        }
    }

    private func follow() {
        follower?.cancel()
        follower = nil
        guard following, !previewing, !endpoint.remote else { return }
        follower = Task { [weak self] in
            while let self, self.following, !Task.isCancelled {
                if self.needsDetail { self.refreshDetails() }
                try? await Task.sleep(for:.seconds(1))
            }
        }
    }

    /// Cancels a run through the CLI's cancel path. The job name guards against
    /// an ID that a restarted Ripsaw gave to another run; an older CLI takes the ID alone.
    func cancel(job id: Int, label: String) {
        guard !previewing, !endpoint.remote, !busy, session.connected else { return }
        let source = endpoint
        busy = true
        Task {
            defer { busy = false }
            do {
                do { _ = try await source.run(["cancel",String(id),label]) }
                catch MonitorError.failure(let message) where message.contains("usage: ripsaw cancel ID") && !message.contains("LABEL") {
                    _ = try await source.run(["cancel",String(id)])
                }
                refreshDetails()
            } catch { problem = error.localizedDescription }
        }
    }

    func refreshDetails() {
        guard !previewing, !endpoint.remote, session.connected, !busyDetail else { return }
        request += 1
        let token = request, generation = session.generation, state = session.detailEpoch
        busyDetail = true
        let source = endpoint
        Task {
            defer { if request == token { busyDetail = false } }
            do {
                let detail = try await source.details(token)
                guard request == token, session.generation == generation, session.detailEpoch == state,
                      session.connected, detail.reading.pool.pid == current?.pool.pid else { return }
                if session.oneShot { session.passive(detail) } else { session.detail = detail }
            } catch {
                // A refresh repeats every second; the feed reports a lost host.
            }
        }
    }

    func perform(_ args: [String], directory: String? = nil) {
        guard !previewing, !endpoint.remote, !busy else { return }
        guard args.first == "run", canSubmit else {
            problem = "The current engine cannot guard this operation against a Ripsaw restart."
            return
        }
        let source = endpoint
        busy = true
        Task {
            defer { busy = false }
            do {
                let data = try await source.run(args, directory:directory)
                sheet = nil
                output = String(decoding:data,as:UTF8.self).trimmingCharacters(in:.newlines)
                if output.hasPrefix("/") { sheet = .output }
                if session.oneShot || !session.connected { start() }
            } catch {
                sheet = nil
                problem = error.localizedDescription
            }
        }
    }

}

// One independent session, sampler and cancellation epoch per observed host.
// Only the displayed session participates in SwiftUI observation.
/// What the app's root shows: the menus, the header and the menu bar icon.
/// Reading `session` there rebuilt the whole window four times a second.
struct Standing: Equatable {
    let stale, connected: Bool
    let message: String
    let solo: Solo?
    init(_ s: Session) { stale = s.stale; connected = s.connected; message = s.message; solo = s.solo }
}

@MainActor
@Observable
private final class Feed {
    /// The latest readings. Reading this always gives the newest. While no
    /// window can be seen, changes wait and redraw nothing; `show()`
    /// announces them. `standing` is announced either way.
    var session: Session {
        get { access(keyPath:\.session); return latest }
        set { set(newValue,announce:true) }
    }
    private func set(_ next: Session, announce: Bool) {
        if !Presence.shared.visible { Presence.shared.update() }
        if announce && Presence.shared.visible { withMutation(keyPath:\.session) { latest = next } }
        else { latest = next; unseen = true }
        let now = Standing(next)
        if now != standing { standing = now }
    }
    /// A reading that only moves the figures waits for the next half second,
    /// where they change (`History.steady`): each one drawn lays out the
    /// whole window. Returns whether it was announced.
    private func take(_ next: Session) -> Bool {
        let due = next.redraws(after:latest)
        set(next,announce:due)
        return due
    }
    /// Changes only when it differs, unlike `session` with every reading.
    private(set) var standing = Standing(Session())
    @ObservationIgnored private var latest = Session()
    @ObservationIgnored private var unseen = false
    func show() {
        guard unseen else { return }
        unseen = false
        withMutation(keyPath:\.session) {}
        withMutation(keyPath:\.processorHistory) {}
    }
    private(set) var processorHistory: [CPUInterval] {
        get { access(keyPath:\.processorHistory); return intervals }
        set {
            setIntervals(newValue,announce:true)
        }
    }
    @ObservationIgnored private var intervals = [CPUInterval]()
    private func setIntervals(_ next: [CPUInterval], announce: Bool) {
        if announce && Presence.shared.visible { withMutation(keyPath:\.processorHistory) { intervals = next } }
        else { intervals = next; unseen = true }
    }
    var processorFailure = false

    func record(_ interval: CPUInterval, announce: Bool = true) {
        // Work on the only copy, and announce the change once.
        var list = intervals
        intervals = []
        if let last = list.last, last.end > interval.start || last.loads.count != interval.loads.count {
            list.removeAll()
        }
        list.append(interval)
        while list.count > 3601 || (list.first?.end ?? interval.end) < interval.end - 900_000 {
            list.removeFirst()
        }
        setIntervals(list,announce:announce)
    }
    var endpoint: Endpoint
    var ready: (() -> Void)?
    private(set) var paused = false

    init(_ endpoint: Endpoint) { self.endpoint = endpoint }

    private var watcher: Task<Void,Never>?
    private var sampler: Task<Void,Never>?
    private var child: Child?
    private var epoch = 0
    private var processors: Task<Void,Never>?
    private var processorCount = 0
    /// The heatmap from the feed's cpu_ticks, for pools from v0.5.1.
    private var feedTicks = FeedTicks()
    private var rates = Metrics()
    private var reconnects = 0
    private var pendingHello: Update?
    func setPaused(_ value:Bool) {
        if value && !paused {
            shutdown()
            paused = true
            session.disconnect("Telemetry paused")
        } else if !value && (paused || watcher == nil) {
            paused = false
            start()
        }
    }

    func shutdown() {
        epoch += 1
        watcher?.cancel()
        watcher = nil
        sampler?.cancel()
        sampler = nil
        child?.stop()
        child = nil
        stopProcessors()
        feedTicks.reset()
    }

    func suspend(_ reason: String) {
        shutdown()
        var next = session
        next.disconnect(reason)
        session = next
    }

    func start() {
        guard !paused else { return }
        shutdown()
        let token = epoch
        pendingHello = nil
        rates = Metrics()
        if session.message == "Telemetry paused" { session.message = "Connecting…" }

        watcher = Task { [weak self] in
            guard let self else { return }
            do {
                let c = Child(try endpoint.command(Endpoint.watch(false)))
                guard token == epoch else { return }
                child = c
                for await event in c.events() {
                    guard token == epoch, !Task.isCancelled else { return }
                    switch event {
                    case .change(let update):
                        consume(update)
                    case .error(let message):
                        offline(message, retry:true)
                    case .exit(let exit):
                        if exit.code == 2 && !endpoint.remote {
                            await passive(token)
                        } else if exit.code == 1 && exit.message.contains("no running pool") {
                            offline("No running pool", retry:true)
                        } else {
                            let permanent = exit.code == 2 || exit.code == 127 ||
                                ["Permission denied", "Host key verification failed","IDENTIFICATION HAS CHANGED"].contains(where:exit.message.contains)
                            let reason = exit.code == 2 || exit.code == 127 ? "Remote watch unavailable. Update the remote CLI." : exit.message
                            offline(reason.isEmpty ? "Watch ended unexpectedly" : reason, retry:!permanent)
                        }
                    }
                }
            } catch {
                if token == epoch { offline(error.localizedDescription,retry:false) }
            }
        }
    }

    private func consume(_ update: Update) {
        // A hello alone is not a frame. Keep displaying the last coherent
        // reading until the first overview of the new connection arrives.
        switch update {
        case .hello:
            pendingHello = update
            return
        case .reading(var r):
            var next = session
            if let hello = pendingHello {
                if next.generation == r.stream && next.connected { next.history.gap() }
                next.accept(hello,uptime:ProcessInfo.processInfo.systemUptime)
                pendingHello = nil
            }
            reconnects = 0
            // Fallback for a pool before v0.5.1, which sends no rates on
            // macOS: sample this Mac's counters here. Removable in v0.6.
            if !endpoint.remote && !next.supportsRates {
                if sampler == nil { sampleIO(epoch) }
                r.system.read_bytes_per_sec = r.system.read_bytes_per_sec ?? rates.read_bytes_per_sec
                r.system.write_bytes_per_sec = r.system.write_bytes_per_sec ?? rates.write_bytes_per_sec
                r.system.rx_bytes_per_sec = r.system.rx_bytes_per_sec ?? rates.rx_bytes_per_sec
                r.system.tx_bytes_per_sec = r.system.tx_bytes_per_sec ?? rates.tx_bytes_per_sec
                r.system.disk_load = r.system.disk_load ?? rates.disk_load
                r.system.write_iops = r.system.write_iops ?? rates.write_iops
            }
            if let current = next.current, current.stream == r.stream {
                // Keep surviving rows in place while the engine reprioritizes
                // labels. Newly visible labels append in engine order.
                let rank = Dictionary(uniqueKeysWithValues:current.groups.enumerated().map { ($1.id,$0) })
                r.groups.sort { (rank[$0.id] ?? Int.max) < (rank[$1.id] ?? Int.max) }
            }
            if session.generation != r.stream || session.current?.pool.pid != r.pool.pid {
                stopProcessors()
                processorHistory.removeAll()
                feedTicks.reset()
            }
            next.accept(.reading(r),uptime: ProcessInfo.processInfo.systemUptime)
            let drawn = take(next)
            if next.supportsTicks && !feedTicks.absent {
                // The feed carries every host's per-CPU ticks, local or
                // remote, Linux or macOS.
                if processors != nil { stopProcessors() }
                if let interval = feedTicks.add(r.cpuTicks) {
                    record(interval,announce:drawn)
                    if processorFailure { processorFailure = false }
                }
            } else {
                // A pool that cannot read its ticks (over 512 CPUs, an
                // unreadable /proc/stat) sends none for good: sample as for
                // an older pool. A new connection tries the feed again.
                // Fallback for a pool before v0.5.1: Mach counters here, or
                // the python script over ssh. Removable in v0.6.
                startProcessors(count:r.system.host?.cpus)
            }
            ready?()
            return
        default: break
        }
        if case .gap = update {
            // A lost pool transition does not interrupt the OS counter stream.
            sampler?.cancel()
            sampler = nil
            rates.clearRates()
            feedTicks.reset()
        }
        var next = session
        next.accept(update, uptime:ProcessInfo.processInfo.systemUptime)
        session = next
    }

    func offline(_ text: String, retry: Bool) {
        if !session.stale || session.message != text {
            var next = session
            next.disconnect(text)
            session = next
        }
        sampler?.cancel()
        stopProcessors()
        feedTicks.reset()
        ready?()
        if retry {
            let id = epoch
            reconnects = min(5,reconnects+1)
            let ceiling = text == "No running pool" && !endpoint.remote ? 4.0 : 30.0
            let seconds = min(ceiling, pow(2.0,Double(reconnects))) + Double.random(in: 0...0.25)
            Task { [weak self] in
                try? await Task.sleep(for:.seconds(seconds))
                guard let self, id == self.epoch, !self.paused else { return }
                self.start()
            }
        }
    }

    private func passive(_ token: Int) async {
        do {
            var s = try await endpoint.details(token)
            guard epoch == token else { return }
            s.reading.system.read_bytes_per_sec = rates.read_bytes_per_sec
            s.reading.system.write_bytes_per_sec = rates.write_bytes_per_sec
            s.reading.system.rx_bytes_per_sec = rates.rx_bytes_per_sec
            s.reading.system.tx_bytes_per_sec = rates.tx_bytes_per_sec
            s.reading.system.disk_load = rates.disk_load
            s.reading.system.write_iops = rates.write_iops
            session.passive(s)
            ready?()
        } catch MonitorError.noPool {
            if epoch == token { offline("No running pool", retry:false) }
        } catch {
            if epoch == token { offline(error.localizedDescription,retry:false) }
        }
    }

    private func stopProcessors() {
        processors?.cancel()
        processors = nil
        processorCount = 0
        processorFailure = false
    }

    // Fallback for pools before v0.5.1, whose feed has no cpu_ticks.
    // Removable in v0.6 with localTicks, sampleProcessors and HostIO.c.
    private func startProcessors(count:Int?) {
        guard let count, (1...4096).contains(count), count != processorCount else { return }
        stopProcessors()
        processorCount = count
        let id = epoch
        processors = Task { [weak self] in
            guard let self else { return }
            var backoff = 1
            while !Task.isCancelled, id == epoch {
                await sampleProcessors(count:count)
                guard !Task.isCancelled, id == epoch else { return }
                if !processorFailure { backoff = 1 }
                processorFailure = true
                do { try await Task.sleep(for:.seconds(backoff)) } catch { return }
                backoff = min(30,backoff*2)
            }
        }
    }

    // Read Mach counters independently of SwiftUI drawing, menu tracking and
    // window moves. Only publishing the timestamped samples needs the main actor.
    private nonisolated static func localTicks(count:Int) -> AsyncStream<CPUTicks> {
        AsyncStream(bufferingPolicy:.bufferingNewest(CPUTicks.bufferCount)) { continuation in
            let reader = Task.detached(priority:.userInitiated) {
                defer { continuation.finish() }
                while !Task.isCancelled {
                    var busy = [UInt64](repeating:0,count:count)
                    var idle = busy
                    guard readCPUTicks(&busy,&idle,Int32(count)) != 0 else { return }
                    let stamp = Int(Date.now.timeIntervalSince1970 * 1000)
                    let ticks = CPUTicks(stamp:stamp,busy:busy,idle:idle)
                    if case .terminated = continuation.yield(ticks) { return }
                    do { try await Task.sleep(for:.milliseconds(CPUTicks.cadenceMS)) } catch { return }
                }
            }
            continuation.onTermination = { _ in reader.cancel() }
        }
    }

    // Each connection needs its own baseline. Never join streams across a pause
    // or reconnect, or substitute the host average for missing measurements.
    private func sampleProcessors(count:Int) async {
        let stream: AsyncStream<CPUTicks>
        do {
            stream = endpoint.remote ? try endpoint.processorStream() : Self.localTicks(count:count)
        } catch { return }

        var previous: CPUTicks?
        for await ticks in stream {
            guard !Task.isCancelled else { return }
            guard ticks.busy.count == count, ticks.idle.count == count,
                  let stamp = session.current?.stamp, ticks.stamp > 0,
                  abs(Double(ticks.stamp)-Double(stamp)) < Double(CPUTicks.maxSkewMS) else {
                previous = nil
                processorFailure = true
                continue
            }
            if let previous, let interval = ticks.interval(since:previous) {
                if processorFailure { processorFailure = false }
                record(interval)
            }
            previous = ticks
        }
    }

    // Fallback for pools before v0.5.1, which send no rates on macOS.
    // Removable in v0.6.
    private func sampleIO(_ id: Int) {
        sampler = Task {
            var previous: (RSBytes,Double)?
            var load = LoadAverage()
            while !Task.isCancelled && id == epoch {
                let b = await Task.detached(priority:.utility) { readHostBytes() }.value
                guard !Task.isCancelled, id == epoch else { return }
                let t = ProcessInfo.processInfo.systemUptime
                if let (old,last) = previous, t > last {
                    func rate(_ now: UInt64,_ then: UInt64,_ stable: Bool) -> Double? {
                        stable && now >= then ? Double(now-then)/(t-last) : nil
                    }
                    let disk = b.disks > 0 && b.disks == old.disks
                    let net = b.interfaces > 0 && b.interfaces == old.interfaces
                    rates.read_bytes_per_sec = rate(b.read,old.read,disk)
                    rates.write_bytes_per_sec = rate(b.written,old.written,disk)
                    rates.rx_bytes_per_sec = rate(b.received,old.received,net)
                    rates.tx_bytes_per_sec = rate(b.sent,old.sent,net)
                    // Service time per second of wall time is the average number in flight.
                    let timed = disk && b.timed != 0 && old.timed != 0
                    rates.disk_load = load.add(rate(b.disk_ns,old.disk_ns,timed).map { $0/1e9 },seconds:t-last)
                    rates.write_iops = rate(b.writes,old.writes,timed)
                }
                previous = (b,t)
                try? await Task.sleep(for:.seconds(1))
            }
        }
    }
}
