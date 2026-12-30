import Foundation

struct Endpoint: Equatable {
    var executable: String
    var home: String
    var alias: String
    var remote: Bool { !alias.isEmpty }
    var displayName: String?
    var name: String { displayName ?? (remote ? alias : "This Mac") }

    /// The command inside the app, which an install from the disk image relies on.
    static var bundledCLI: String { Bundle.main.bundlePath + "/Contents/Helpers/ripsaw" }

    /// An installed command first: it is normally a link to the bundled one, and a
    /// separate copy is what the pool runs from.
    static var defaultCLI: String {
        let user = FileManager.default.homeDirectoryForCurrentUser.path
        let candidates = ["\(user)/.local/bin/ripsaw","/opt/homebrew/bin/ripsaw","/usr/local/bin/ripsaw",bundledCLI]
        return candidates.first(where: FileManager.default.isExecutableFile(atPath:)) ?? candidates[0]
    }

    private func ssh(_ arguments: [String]) throws -> Process {
        guard TargetFile.validAlias(alias) else { throw MonitorError.failure("Choose a trusted SSH host alias.") }
        let p = Process()
        p.standardInput = FileHandle.nullDevice
        p.executableURL = URL(fileURLWithPath: "/usr/bin/ssh")
        p.arguments = ["-T", "-oBatchMode=yes", "-oStrictHostKeyChecking=yes", "-oClearAllForwardings=yes",
                       "-oForwardAgent=no", "-oForwardX11=no", "-oConnectTimeout=8",
                       "-oServerAliveInterval=5", "-oServerAliveCountMax=2",
                       alias] + arguments
        return p
    }

    func command(_ arguments: [String], directory: String? = nil) throws -> Process {
        if remote {
            guard arguments == Self.watch(false) || arguments == Self.watch(true) else {
                throw MonitorError.failure("Choose a trusted SSH host alias. Remote access is observation only.")
            }
            return try ssh(["~/.local/bin/ripsaw"] + arguments)
        }
        let p = Process()
        p.standardInput = FileHandle.nullDevice
        guard executable.hasPrefix("/"), FileManager.default.isExecutableFile(atPath: executable) else {
            throw MonitorError.failure("Choose the installed ripsaw executable in Settings.")
        }
        p.executableURL = URL(fileURLWithPath: executable)
        p.arguments = arguments
        if let directory { p.currentDirectoryURL = URL(fileURLWithPath: directory, isDirectory: true) }
        var env = ProcessInfo.processInfo.environment
        env["PATH"] = [URL(fileURLWithPath: executable).deletingLastPathComponent().path,
                       "/opt/homebrew/bin", "/usr/local/bin", env["PATH"] ?? "/usr/bin:/bin"].joined(separator: ":")
        env["RIPSAW_HOME"] = home.isEmpty ? nil : home
        p.environment = env
        return p
    }

    static func watch(_ slow: Bool) -> [String] {
        ["watch", "--jsonl", "--interval", slow ? "1s" : "250ms"]
    }

    func run(_ args: [String], directory: String? = nil) async throws -> Data {
        let p = try command(args, directory: directory)
        return try await Task.detached(priority: .userInitiated) {
            var data = Data()
            let child = Child(p)
            let result = try child.drain { block in
                guard data.count + block.count <= 32 * 1024 * 1024 else {
                    throw MonitorError.failure("Status exceeds the 32 MB local limit")
                }
                data.append(block)
            }
            if result.code != 0 {
                if result.message.contains("no running pool") { throw MonitorError.noPool }
                throw MonitorError.failure(result.message.isEmpty ? "Command exited \(result.code)" : result.message)
            }
            return data
        }.value
    }

    func details(_ seq: Int) async throws -> Snapshot {
        let data = try await run(["status","--json"])
        // From v0.5.1, status without a pool exits 0 with "running": false.
        struct Probe: Decodable { let running: Bool? }
        if (try? JSONDecoder().decode(Probe.self, from: data))?.running == false { throw MonitorError.noPool }
        return try await Task.detached { try Snapshot.local(data, seq: seq) }.value
    }
}

struct Exit { let code: Int32; let message: String }

// Both pipes must drain at the same time. Stderr has a small diagnostic budget.
final class Child: @unchecked Sendable {
    let process: Process
    private let lock = NSLock()
    private var deadline = 0.0
    private var stopped = false
    private var expired = false
    private var diagnostic = Data()
    init(_ process: Process) { self.process = process }

    func renew(_ seconds: Double) {
        lock.lock()
        deadline = ProcessInfo.processInfo.systemUptime + seconds
        lock.unlock()
    }

    func stop() {
        lock.lock()
        stopped = true
        lock.unlock()
        if process.isRunning { process.terminate() }
        DispatchQueue.global().asyncAfter(deadline: .now() + 1) { [self] in
            if process.isRunning { _ = kill(process.processIdentifier, SIGKILL) }
        }
    }

    func drain(_ handle: (Data) throws -> Void) throws -> Exit {
        let output = Pipe(), err = Pipe()
        process.standardOutput = output
        process.standardError = err
        renew(12)
        try process.run()
        let timer = DispatchSource.makeTimerSource(queue: .global())
        timer.schedule(deadline: .now(), repeating: .milliseconds(500))
        timer.setEventHandler { [weak self] in
            guard let self else { return }
            self.lock.lock()
            let late = ProcessInfo.processInfo.systemUptime > self.deadline
            if late { self.expired = true }
            let stop = late || self.stopped
            self.lock.unlock()
            if stop && self.process.isRunning { self.stop() }
        }
        timer.resume()
        defer { timer.cancel() }
        let done = DispatchGroup()
        done.enter()
        DispatchQueue.global().async { [self] in
            defer { done.leave() }
            while autoreleasepool(invoking: {
                guard let bytes = try? err.fileHandleForReading.read(upToCount: 4096), !bytes.isEmpty else { return false }
                diagnostic.append(bytes.prefix(max(0,4096-diagnostic.count)))
                return true
            }) {}
        }
        do {
            // A watch reads for as long as the app is open. Without a pool per
            // read, every block and decoded line stayed in memory until it ended.
            while try autoreleasepool(invoking: {
                let block = output.fileHandleForReading.availableData
                if block.isEmpty { return false }
                try handle(block)
                return true
            }) {}
        } catch {
            stop()
            process.waitUntilExit()
            throw error
        }
        process.waitUntilExit()
        done.wait()
        lock.lock()
        let timeout = expired
        lock.unlock()
        if timeout { throw MonitorError.failure("Timed out. Check ripsaw status before retrying a command.") }
        return Exit(code: process.terminationStatus,
                    message: String(decoding:diagnostic,as:UTF8.self).trimmingCharacters(in:.whitespacesAndNewlines))
    }
}

struct Submission {
    var label = ""
    var executable = ""
    var arguments = ""
    var directory = FileManager.default.homeDirectoryForCurrentUser.path
    var count = 1, retries = 0, maxLive = 0
    var timeout = "", why = ""
    var solo = false

    func command() throws -> [String] {
        let path = executable.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !path.isEmpty, directory.hasPrefix("/"), count > 0, retries >= 0, maxLive >= 0 else {
            throw MonitorError.failure("Enter a command, an absolute working directory and valid limits.")
        }
        var args = ["run","--detach","-n",String(count),"-r",String(retries),"--max",String(maxLive)]
        if !label.isEmpty { args += ["-l", label] }
        if !timeout.isEmpty { args += ["-t", timeout] }
        if solo {
            args += ["--solo"]
            if !why.isEmpty { args += ["--why", why] }
        }
        args += ["--", path]
        if !arguments.isEmpty { args += arguments.components(separatedBy: "\n") }
        return args
    }
}

extension Endpoint {
    // Fallback for a pool before v0.5.1, whose watch feed has no cpu_ticks:
    // removable in v0.6. Fixed read-only Linux observer, separate from the
    // pool and its watch.
    // Report server time and raw ticks. Match the host meter's treatment of
    // iowait as idle and avoid counting guest ticks twice.
    private static let linuxTicks = """
    exec python3 -u -c '
    import json, time
    while True:
        busy, idle = [], []
        with open("/proc/stat") as f:
            next(f)
            for line in f:
                if not line.startswith("cpu"):
                    break
                fields = line.split()
                if fields[0] != "cpu" + str(len(busy)):
                    raise SystemExit(1)
                ticks = list(map(int, fields[1:9]))
                rest = ticks[3] + ticks[4]
                busy.append(sum(ticks) - rest)
                idle.append(rest)
        print(json.dumps(dict(stamp=time.time_ns()//1000000, busy=busy, idle=idle)))
        time.sleep(0.25)
    '
    """

    func processorStream() throws -> AsyncStream<CPUTicks> {
        let child = Child(try ssh([Self.linuxTicks]))
        return AsyncStream(bufferingPolicy:.bufferingNewest(CPUTicks.bufferCount)) { continuation in
            continuation.onTermination = { [weak child] _ in child?.stop() }
            DispatchQueue.global(qos:.utility).async {
                defer { continuation.finish() }
                var line = Data()
                let decoder = JSONDecoder()
                func buffer(_ piece:Data) throws {
                    guard line.count + piece.count <= 131072 else { throw MonitorError.failure("CPU sample too large") }
                    line.append(piece)
                }
                _ = try? child.drain { data in
                    var rest = data[...]
                    while let newline = rest.firstIndex(of:10) {
                        try buffer(rest[..<newline])
                        let ticks = try decoder.decode(CPUTicks.self,from:line)
                        child.renew(5)
                        if case .terminated = continuation.yield(ticks) {
                            throw CancellationError()
                        }
                        line.removeAll(keepingCapacity:true)
                        rest = rest[(newline+1)...]
                    }
                    try buffer(rest)
                }
            }
        }
    }
}
