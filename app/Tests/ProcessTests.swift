import Foundation
import XCTest
@testable import RipsawCore

final class ProcessTests: XCTestCase {
    private func writeCLI(_ contents: String) throws -> Endpoint {
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at:dir, withIntermediateDirectories:true)
        let url = dir.appendingPathComponent("ripsaw")
        try ("#!/bin/sh\n"+contents+"\n").write(to:url,atomically:true,encoding:.utf8)
        try FileManager.default.setAttributes([.posixPermissions:0o700],ofItemAtPath:url.path)
        addTeardownBlock { try? FileManager.default.removeItem(at:dir) }
        return Endpoint(executable:url.path,home:dir.path,alias:"")
    }

    func testDetachedArgumentBoundaries() throws {
        var s = Submission()
        s.executable = "/usr/bin/printf"
        s.arguments = "hello world\n$(date)\n--literal"
        s.why = "Fair timing"
        s.solo = true
        let args = try s.command()
        XCTAssertTrue(args.contains("--detach"))
        XCTAssertTrue(args.contains("--solo"))
        XCTAssertEqual(Array(args.suffix(4)),[s.executable,"hello world","$(date)","--literal"])
    }

    func testPrivateStatus() async throws {
        let ep = try writeCLI(#"""
        [ "$#" = 2 ] && [ "$1" = status ] && [ "$2" = --json ] && [ -n "$RIPSAW_HOME" ] || exit 40
        echo '{"pid":111,"budget":1,"balance":0,"sample_ms":100,"max_live":4,"jobs":[],"tasks":[]}'
        """#)
        let s = try await ep.details(9)
        XCTAssertEqual(s.reading.pool.pid,111)
        XCTAssertEqual(s.reading.seq,9)
    }

    func testActualCLIWhenProvided() async throws {
        guard let exe = ProcessInfo.processInfo.environment["TEST_RIPSAW"] else {
            throw XCTSkip("Set TEST_RIPSAW to an absolute Go binary path for an additional compatibility check.")
        }
        let dir = URL(fileURLWithPath:"/tmp/rs-" + UUID().uuidString)
        defer { try? FileManager.default.removeItem(at:dir) }
        let ep = Endpoint(executable:exe,home:dir.path,alias:"")
        do { _ = try await ep.details(1); XCTFail("Should not start the pool") }
        catch MonitorError.noPool {}
        XCTAssertFalse(FileManager.default.fileExists(atPath:dir.appendingPathComponent("pool.sock").path))
    }

    func testSSHOnlyAcceptsFixedReadOnlyCommand() throws {
        var ep = Endpoint(executable:"",home:"",alias:"build-01")
        let p = try ep.command(Endpoint.watch(false))
        XCTAssertEqual(p.executableURL?.path,"/usr/bin/ssh")
        XCTAssertTrue(p.arguments?.contains("-oStrictHostKeyChecking=yes") == true)
        XCTAssertThrowsError(try ep.command(["cancel","42"]))
        XCTAssertThrowsError(try ep.command(["status","--json"]))
        for alias in ["-A","foo bar","user@host","x;date","/tmp/a"] {
            ep.alias = alias
            XCTAssertThrowsError(try ep.command(Endpoint.watch(true)))
        }
    }

    func testDrainsDiagnosticPipeAndIgnoresNoise() async throws {
        let ep = try writeCLI(#"""
        head -c 180000 /dev/zero >&2
        printf '%s\n' '{"v":1,"seq":1,"pool_id":"a","ts_ms":101,"type":"hello","interval_ms":1000}'
        printf '%s\n' '{"v":1,"seq":2,"pool_id":"a","ts_ms":102,"type":"overview","pid":1,"budget":8,"balance":8,"max_live":32,"sample_ms":100,"starts":0,"solo":null,"counts":{"jobs":0,"running":0,"waiting":0},"groups":[],"omitted":{"groups":0,"jobs":0,"running":0,"waiting":0}}'
        """#)
        let child = Child(try ep.command(Endpoint.watch(true)))
        var count = 0
        for await event in child.events() {
            switch event {
            case .change: count += 1
            case .exit(let result): XCTAssertEqual(result.code,0); XCTAssertEqual(result.message.utf8.count,4096)
            case .error(let text): XCTFail(text)
            }
        }
        XCTAssertEqual(count,2)
    }
}

extension ProcessTests {
    func testOptionalRemoteObserver() async throws {
        guard let host = ProcessInfo.processInfo.environment["TEST_RIPSAW_SSH"] else {
            throw XCTSkip("Set TEST_RIPSAW_SSH to an authorized read-only SSH host.")
        }
        let ep = Endpoint(executable:"",home:"",alias:host)
        let child = Child(try ep.command(Endpoint.watch(false)))
        defer { child.stop() }
        var session = Session()
        for await event in child.events() {
            switch event {
            case .change(let update):
                session.accept(update,uptime:ProcessInfo.processInfo.systemUptime)
                if session.connected {
                    XCTAssertFalse(session.generation.isEmpty)
                    print("Remote watch received an authoritative overview.")
                    return
                }
            case .exit(let result):
                if result.code == 1 && result.message.contains("no running pool") {
                    print("Remote observer confirmed no pool.")
                    return
                }
                XCTFail(result.message)
                return
            case .error(let error): XCTFail(error); return
            }
        }
        XCTFail("Observer ended before establishing the remote state.")
    }

    func testObserverFinishBurstPreservesNextOverview() async throws {
        // Hold the consumer back while a busy pool delivers several waves of results.
        let overview = #"{"v":1,"seq":SEQ,"pool_id":"a","ts_ms":102,"type":"overview","pid":1,"budget":96,"balance":96,"max_live":480,"sample_ms":100,"starts":480,"solo":null,"counts":{"jobs":0,"running":0,"waiting":0},"groups":[],"omitted":{"groups":0,"jobs":0,"running":0,"waiting":0}}"#
        let ep = try writeCLI("""
        echo '{"v":1,"seq":1,"pool_id":"a","ts_ms":101,"type":"hello","interval_ms":250}'
        echo '\(overview.replacingOccurrences(of:"SEQ",with:"2"))'
        awk 'BEGIN {for (i=1; i<=2400; ++i) printf "{\\"v\\":1,\\"seq\\":%d,\\"pool_id\\":\\"a\\",\\"ts_ms\\":102,\\"type\\":\\"job_finished\\",\\"job\\":{\\"id\\":%d,\\"label\\":\\"test:job\\",\\"total\\":1,\\"done\\":1,\\"failed\\":0,\\"result\\":\\"success\\",\\"code\\":0}}\\n", i+2,i}'
        echo '\(overview.replacingOccurrences(of:"SEQ",with:"2403"))'
        """)
        let child = Child(try ep.command(Endpoint.watch(false)))
        let stream = child.events()
        try await Task.sleep(for:.milliseconds(300))
        var session = Session()
        for await event in stream {
            switch event {
            case .change(let update): session.accept(update,uptime:ProcessInfo.processInfo.systemUptime)
            case .error(let message): XCTFail(message)
            case .exit(let exit): XCTAssertEqual(exit.code,0)
            }
        }
        XCTAssertEqual(session.finished,2400)
        XCTAssertEqual(session.current?.seq,2403)
        XCTAssertEqual(session.outcomes.first?.id,2400)
    }

    func testObserverOverflowStopsStream() async throws {
        let ep = try writeCLI(#"""
        printf '%s\n' '{"v":1,"seq":1,"pool_id":"a","ts_ms":101,"type":"hello","interval_ms":1000}'
        awk 'BEGIN {for (i = 2; i < 640; ++i) print "{\"v\":1,\"seq\":"i",\"pool_id\":\"a\",\"ts_ms\":102,\"type\":\"overview\",\"pid\":1,\"budget\":8,\"balance\":8,\"max_live\":32,\"sample_ms\":100,\"starts\":0,\"solo\":null,\"counts\":{\"jobs\":0,\"running\":0,\"waiting\":0},\"groups\":[],\"omitted\":{\"groups\":0,\"jobs\":0,\"running\":0,\"waiting\":0}}"}'
        """#)
        let child = Child(try ep.command(Endpoint.watch(false)))
        let stream = child.events()
        try await Task.sleep(for:.milliseconds(600))
        var lost = false
        for await event in stream {
            if case .error(let message) = event { lost = message.contains("fell behind") }
        }
        XCTAssertTrue(lost)
    }
}
