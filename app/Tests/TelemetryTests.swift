import XCTest
@testable import RipsawCore

final class TelemetryTests: XCTestCase {
    let hello = #"{"v":1,"seq":1,"type":"hello","pool_id":"p","ts_ms":1,"interval_ms":250,"hostname":"build","os":"linux","version":"x","capabilities":["overview","gap","solo","job_finished"]}"#
    let overview = #"{"v":1,"seq":2,"type":"overview","pool_id":"p","ts_ms":101,"pid":3,"budget":1,"balance":-0.5,"max_live":4,"sample_ms":100,"starts":18446744073709551615,"accounting":"session","host":null,"memory":{"state":"normal"},"memory_pressure":false,"disk":null,"solo":{"id":1,"label":"demo:test","state":"active"},"counts":{"jobs":5,"running":1,"waiting":4},"groups":[{"label":"demo:test","jobs":1,"running":1,"waiting":0,"cpus":null,"holds":{}}],"omitted":{"groups":4,"jobs":4,"running":0,"waiting":4}}"#
    func testStream() throws {
        let lines = [hello,overview,
            #"{"v":1,"seq":3,"type":"gap","pool_id":"p","ts_ms":102}"#,
            overview.replacingOccurrences(of: "\"seq\":2", with: "\"seq\":4"),
            #"{"v":1,"seq":5,"type":"job_finished","pool_id":"p","ts_ms":104,"job":{"id":1,"label":"demo:test","total":1,"done":1,"failed":0,"result":"success","code":0}}"#]
        var f = Framer()
        var count = 0
        for b in (lines.joined(separator:"\n")+"\n").utf8 {
            try f.append(Data([b])) { event in
                count += 1
                if case let .reading(r) = event {
                    XCTAssertNil(r.used)
                    XCTAssertEqual(r.pool.starts, String(UInt64.max))
                    XCTAssertEqual(r.pool.charge, 1.5)
                    XCTAssertEqual(r.groups.last?.queued, 4)
                }
                if case .solo = event { XCTFail("transition during gap") }
            }
        }
        try f.finish()
        XCTAssertEqual(count,5)
    }

    func testBadStream() throws {
        for line in [String(repeating:"x",count:65536),overview.replacingOccurrences(of:"\"solo\":",with:"\"old\":"),
                     overview.replacingOccurrences(of:"\"jobs\":5",with:"\"jobs\":6"),
                     overview.replacingOccurrences(of:"\"v\":1",with:"\"v\":2")] {
            var f = Framer()
            XCTAssertThrowsError(try f.append(Data((hello+"\n"+line+"\n").utf8)) { _ in })
        }
        var f = Framer()
        try f.append(Data(hello.utf8)) { _ in }
        XCTAssertThrowsError(try f.finish())
    }

    func testInterruptedSolo() throws {
        let r = try JSONDecoder().decode(WatchFrame.self,from:Data(overview.utf8)).overview()
        var history = History()
        _ = history.add(r,uptime:0)
        XCTAssertEqual(history.observedSince, 101)
        history.gap()
        history.transition(nil, at: 120)
        XCTAssertNil(history.released)
    }

    func testLocal() throws {
        let data = Data(#"{"pid":1,"budget":2,"balance":2,"max_live":8,"sample_ms":100,"jobs":[{"id":42,"label":"dev:w","total":20000,"running":1,"waiting":19999,"done":0,"failed":0}],"tasks":[{"pid":14,"job":42,"index":1,"try":1,"seconds":2,"pending":false,"cpus":0}]}"#.utf8)
        let s = try Snapshot.local(data,seq:1)
        XCTAssertEqual(s.reading.pool.jobs,1)
        XCTAssertEqual(s.reading.pool.live,1)
        XCTAssertEqual(s.reading.pool.queued,19999)
        XCTAssertEqual(s.reading.used,0)
    }
}

extension TelemetryTests {
    func testStrictSequenceAndGapRecovery() throws {
        let gap = #"{"v":1,"seq":3,"type":"gap","pool_id":"p","ts_ms":104}"#
        let solo = #"{"v":1,"seq":4,"type":"solo","pool_id":"p","ts_ms":105,"solo":null}"#
        for records in [[hello,overview,solo],[hello,overview,gap,solo],
            [hello,overview.replacingOccurrences(of:"\"p\"",with:"\"new\"")]] {
            var framer = Framer()
            XCTAssertThrowsError(try framer.append(Data((records.joined(separator:"\n")+"\n").utf8)) { _ in })
        }
    }

    func testRapidTransitionsAndNoReleaseOnDisconnect() throws {
        let sample = try JSONDecoder().decode(WatchFrame.self,from:Data(overview.utf8)).overview()
        var s = Session()
        s.accept(.reading(sample),uptime:1)
        s.accept(.solo(Solo(id:1,label:"demo:test",state:"ending"),106),uptime:1.01)
        s.accept(.solo(Solo(id:2,label:"other",state:"active"),106),uptime:1.02)
        XCTAssertEqual(s.history.phases.map(\.owner?.state),["active","ending","active"])
        XCTAssertEqual(Set(s.history.phases.map(\.id)).count,3)
        XCTAssertNil(s.history.released)
        s.disconnect("lost")
        XCTAssertEqual(s.solo?.id,2)
        XCTAssertTrue(s.stale)
        XCTAssertNil(s.history.released)
        s.accept(.hello("otherPool","host",250),uptime:2)
        XCTAssertNil(s.current)
        XCTAssertTrue(s.history.phases.isEmpty)
    }

    func testEngineReplay() throws {
        let root = URL(fileURLWithPath:#filePath).deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
        let path = ProcessInfo.processInfo.environment["WATCH_TRACE"] ?? root.appendingPathComponent("cmd/ripsaw/testdata/watch-v1.jsonl").path
        let bytes = try Data(contentsOf:URL(fileURLWithPath:path))
        var framer = Framer()
        var state = Session()
        for offset in stride(from:0,to:bytes.count,by:1297) {
            try framer.append(bytes.subdata(in:offset..<min(offset+1297,bytes.count))) {
                state.accept($0,uptime:Double(offset)/1000)
            }
        }
        try framer.finish()
        XCTAssertTrue(state.connected)
        XCTAssertTrue(state.history.phases.contains { $0.owner?.state == "ending" })
        XCTAssertNil(state.solo)
        XCTAssertGreaterThan(state.cancelled,0)
        XCTAssertGreaterThan(state.failed,0)
    }

    func testLegacyReplayIsSeparate() throws {
        let url = URL(fileURLWithPath:#filePath).deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
            .appendingPathComponent("docs/design/Protocol/overview-v1.jsonl")
        guard FileManager.default.fileExists(atPath:url.path) else { throw XCTSkip("Private design replay unavailable") }
        var valid = 0
        for line in try Data(contentsOf:url).split(separator:10) {
            let message = try JSONDecoder().decode(Envelope.self,from:Data(line))
            if message.state == "live" { _ = try message.snapshot(); valid += 1 }
            else { XCTAssertThrowsError(try message.snapshot()) }
            var framer = Framer()
            XCTAssertThrowsError(try framer.append(Data(line)+Data([10])) { _ in })
        }
        XCTAssertEqual(valid,12)
    }

    func testLargeJobSnapshot() throws {
        let jobs = (1...3000).map { id in
            #"{"id":\#(id),"label":"group-\#(id)","total":1,"running":0,"waiting":1,"done":0,"failed":0}"#
        }.joined(separator:",")
        let json = #"{"pid":1,"budget":2,"balance":2,"max_live":8,"sample_ms":100,"jobs":[\#(jobs)],"tasks":[]}"#
        let snapshot = try Snapshot.local(Data(json.utf8),seq:1)
        XCTAssertEqual(snapshot.reading.pool.jobs,3000)
        XCTAssertEqual(snapshot.reading.groups.last?.jobs,2984)
        XCTAssertEqual(snapshot.allGroups.count,3000)
    }
}

extension TelemetryTests {
    func testRemoteRatesAreOptionalAndScopedToEachReading() throws {
        func frame(_ rates: String) throws -> Reading {
            let json = overview.replacingOccurrences(of:"\"disk\":null",with:"\"rates\":" + rates)
            return try JSONDecoder().decode(WatchFrame.self,from:Data(json.utf8)).overview()
        }
        let r = try frame(#"{"disk_read_bps":0,"disk_write_bps":4080,"net_rx_bps":null,"net_tx_bps":6600,"window_ms":1000}"#)
        XCTAssertEqual(r.system.read_bytes_per_sec,0)
        XCTAssertEqual(r.system.write_bytes_per_sec,4080)
        XCTAssertNil(r.system.rx_bytes_per_sec)
        XCTAssertEqual(r.system.tx_bytes_per_sec,6600)
        XCTAssertEqual(r.system.io_sample_ms,1000)
        var s = Session()
        s.accept(.reading(r),uptime:0)
        s.accept(.gap,uptime:1)
        XCTAssertNil(s.current?.system.tx_bytes_per_sec)
        s.accept(.reading(try frame("{}")),uptime:2)
        XCTAssertNil(s.current?.system.read_bytes_per_sec)
        XCTAssertNil(s.current?.system.write_bytes_per_sec)
        XCTAssertThrowsError(try frame(#"{"net_tx_bps":-1}"#))
    }

    func testDiskLoadStallAndOperationsDecode() throws {
        func frame(_ rates: String) throws -> Reading {
            let json = overview.replacingOccurrences(of:"\"disk\":null",with:"\"rates\":" + rates)
            return try JSONDecoder().decode(WatchFrame.self,from:Data(json.utf8)).overview()
        }
        let r = try frame(#"{"disk_read_bps":1,"disk_write_bps":2,"cpu_load":[626.93,875.18,745.6],"disk_load":[2.6,2.4,2.1],"disk_stall_pct":[46,38.5,30],"disk_write_iops":850,"disk_flush_iops":60}"#)
        XCTAssertEqual(r.system.cpu_load,[626.93,875.18,745.6])
        XCTAssertEqual(r.system.disk_load,[2.6,2.4,2.1])
        XCTAssertEqual(r.system.disk_stall,[46,38.5,30])
        XCTAssertEqual(r.system.write_iops,850)
        XCTAssertEqual(r.system.flush_iops,60)
        // Wrong lengths and out-of-range values drop only that measurement.
        let bad = try frame(#"{"disk_read_bps":1,"cpu_load":[1,-2,3],"disk_load":[1,2],"disk_stall_pct":[101,1,1]}"#)
        XCTAssertNil(bad.system.cpu_load)
        XCTAssertNil(bad.system.disk_load)
        XCTAssertNil(bad.system.disk_stall)
        XCTAssertEqual(bad.system.read_bytes_per_sec,1)
        var m = r.system
        m.clearRates()
        XCTAssertNil(m.cpu_load)
        XCTAssertNil(m.disk_load)
        XCTAssertNil(m.disk_stall)
        XCTAssertNil(m.write_iops)
        XCTAssertNil(m.flush_iops)
    }

    func testMemoryGuardCauseDecodes() throws {
        let json = overview.replacingOccurrences(of:#""memory":{"state":"normal"},"memory_pressure":false"#,
            with:#""memory":{"state":"high","cause":"out-of-memory kill"},"memory_pressure":true"#)
        let r = try JSONDecoder().decode(WatchFrame.self,from:Data(json.utf8)).overview()
        XCTAssertEqual(r.system.memory_cause,"out-of-memory kill")
        XCTAssertEqual(r.system.memory_guard,true)
        let plain = try JSONDecoder().decode(WatchFrame.self,from:Data(overview.utf8)).overview()
        XCTAssertNil(plain.system.memory_cause)
    }

    func testLoadAverageSeedsThenDecays() {
        var l = LoadAverage()
        XCTAssertEqual(l.add(4,seconds:1),[4,4,4])
        let v = try! XCTUnwrap(l.add(0,seconds:1))
        XCTAssertEqual(v[0],4*exp(-0.1),accuracy:1e-9)
        XCTAssertTrue(v[0] < v[1] && v[1] < v[2] && v[2] < 4)
        XCTAssertNil(l.add(nil,seconds:1))
        XCTAssertEqual(l.add(1,seconds:1),[1,1,1],"a missing sample restarts the averages")
        XCTAssertNil(l.add(.nan,seconds:1))
    }

    func testThroughputTracksAttemptsAndTerminalJobsSeparately() throws {
        var s = Session()
        s.accept(.hello("p","host",250),uptime:0)
        for i in 0...4 {
            let json = overview.replacingOccurrences(of:"18446744073709551615",with:i == 0 ? "1" : "5")
            let sample = try JSONDecoder().decode(WatchFrame.self,from:Data(json.utf8)).overview()
            s.accept(.reading(sample),uptime:Double(i)/4)
        }
        XCTAssertEqual(s.current?.pool.starts_per_sec,4)
        XCTAssertEqual(s.finished,0)
        for id in 1...105 {
            s.accept(.finished(Completion(id:id,label:"example",total:1,done:1,failed:0,result:"success",code:0)),uptime:2)
        }
        XCTAssertEqual(s.finished,105)
        s.accept(.gap,uptime:3)
        let sample = try JSONDecoder().decode(WatchFrame.self,from:Data(overview.utf8)).overview()
        s.accept(.reading(sample),uptime:4)
        XCTAssertNil(s.current?.pool.starts_per_sec)
        s.accept(.hello("next","host",250),uptime:5)
        XCTAssertEqual(s.finished,0)
    }
}

extension TelemetryTests {
    func testScrollUsesMonotonicTimeAndIgnoresArrivalJitter() {
        var clock = ChartClock()
        clock.receive(stamp:1_000_000,uptime:10)
        let first = clock.end(at:10.1)
        XCTAssertEqual(clock.end(at:10.12) - first,20,accuracy:0.001)
        let before = clock.end(at:10.29)
        clock.receive(stamp:1_000_250,uptime:10.30)
        XCTAssertEqual(clock.end(at:10.30)-before,10,accuracy:0.001)
        XCTAssertEqual(clock.end(at:12),1_000_250)
        clock.stop()
        XCTAssertFalse(clock.running)
        XCTAssertEqual(clock.end(at:22),1_000_250)
        clock.receive(stamp:12_000,uptime:30)
        XCTAssertEqual(clock.end(at:30.1),12_100-ChartClock.bufferMS,accuracy:0.001)
    }

    func testRatesCapabilityBeforeFirstMeasurement() throws {
        let lines = hello.replacingOccurrences(of:"[\"overview\"",with:"[\"rates\",\"overview\"") + "\n" + overview + "\n"
        var session = Session()
        var frame = Framer()
        try frame.append(Data(lines.utf8)) { session.accept($0,uptime:0) }
        XCTAssertTrue(session.supportsRates)
        XCTAssertNil(session.current?.system.read_bytes_per_sec)
        session.accept(.hello("p2","host",250),uptime:1)
        XCTAssertFalse(session.supportsRates)
    }
}

extension TelemetryTests {
    func testProgressIdentityTimingAndCompletion() throws {
        var state = Session()
        state.accept(.hello("a","host",250),uptime:0)
        let sample = try JSONDecoder().decode(WatchFrame.self,from:Data(overview.utf8)).overview()
        func push(_ tick:Int,_ id:Int?,_ done:Int) {
            let progress = InputProgress(total:100,done:done,failed:0,withdrawn:0,job_id:id,first_start_ms:1000)
            let group = Group(label:"one",jobs:id == nil ? 2 : 1,live:1,queued:99-done,cpus:1,progress:progress)
            let r = Reading(stream:"a",seq:tick+2,stamp:1000+tick*1000,pool:sample.pool,groups:[group],system:sample.system)
            state.accept(.reading(r),uptime:Double(tick))
        }
        for i in 0...10 { push(i,1,i) }
        XCTAssertEqual(state.history.pace(for:state.current!.groups[0])?.eta,90)
        XCTAssertEqual(state.history.timing(for:state.current!.groups[0])?.text,"10s elapsed · ~1.0s average · ~1m 30s left")
        push(11,nil,11)
        XCTAssertNil(state.history.pace(for:state.current!.groups[0]))
        XCTAssertNil(state.history.timing(for:state.current!.groups[0]))
        push(12,1,12)
        XCTAssertNil(state.history.pace(for:state.current!.groups[0])?.eta)
        state.accept(.gap,uptime:13)
        push(14,1,14)
        XCTAssertNil(state.history.pace(for:state.current!.groups[0])?.eta)
        state.accept(.finished(Completion(id:1,label:"one",total:100,done:100,failed:0,result:"success",code:0)),uptime:15)
        XCTAssertEqual(state.finishing.first?.group.progress?.done,100)
        push(16,2,0)
        XCTAssertTrue(state.finishing.isEmpty)
        XCTAssertEqual(state.finished,1)
    }

    func testProgressWireAndOverlap() throws {
        let field = #""progress":{"total":844,"done":317,"failed":0,"withdrawn":0,"job_id":27,"first_start_ms":77},"holds":{}"#
        let json = overview.replacingOccurrences(of:#""running":1,"waiting":0,"cpus":null,"holds":{}"#,with:#""running":45,"waiting":482,"cpus":42,"# + field)
        let row = try JSONDecoder().decode(WatchFrame.self,from:Data(json.utf8)).groups!.first!
        let p = try XCTUnwrap(try row.group().progress)
        XCTAssertEqual(p.done,317)
        XCTAssertEqual(p.first_start_ms,77)
        XCTAssertFalse(p.valid(jobs:2,live:45,waiting:482))
        XCTAssertFalse(p.valid(jobs:1,live:44,waiting:482))
        XCTAssertFalse(InputProgress(total:10,done:10,failed:1,withdrawn:0,job_id:1).valid(jobs:1,live:0,waiting:0))
    }
}

extension TelemetryTests {
    func testSoloTimerStartsAtGrantAndContinuesThroughCleanup() {
        var history = History()
        history.transition(Solo(id:1,label:"demo:test",state:"draining"),at:500)
        XCTAssertNil(history.soloTimer)
        history.transition(Solo(id:1,label:"demo:test",state:"active"),at:1000)
        XCTAssertEqual(history.soloTimer?.banner(at:82_000),"Exclusive for 1m 21s")
        history.transition(Solo(id:1,label:"demo:test",state:"ending"),at:83_000)
        XCTAssertEqual(history.soloTimer?.clock(at:3_662_000),"1h 01m")
        history.transition(Solo(id:2,label:"demo:test",state:"active"),at:3_663_000)
        XCTAssertEqual(history.soloTimer?.clock(at:3_662_999),"0s")
        history.transition(nil,at:3_664_000)
        XCTAssertNil(history.soloTimer)
    }

    func testSoloTimerJoiningMidJobUsesOnlyMatchingLaunch() throws {
        var frame = try JSONDecoder().decode(WatchFrame.self,from:Data(overview.utf8)).overview()
        var history = History()
        _ = history.add(frame,uptime:0)
        XCTAssertNil(history.soloTimer)
        frame.groups[0].progress = InputProgress(total:1,done:0,failed:0,withdrawn:0,job_id:2,first_start_ms:1)
        _ = history.add(frame,uptime:0.1)
        XCTAssertNil(history.soloTimer)
        frame.groups[0].progress = InputProgress(total:1,done:0,failed:0,withdrawn:0,job_id:1,first_start_ms:1)
        _ = history.add(frame,uptime:0.2)
        XCTAssertEqual(history.soloTimer?.banner(at:167_001),"Running solo for 2m 47s")
        frame.groups[0].progress = nil
        _ = history.add(frame,uptime:0.3)
        XCTAssertEqual(history.soloTimer?.start,1)
        history.gap()
        _ = history.add(frame,uptime:0.4)
        XCTAssertNil(history.soloTimer)
    }

    func testObservedSoloDurationStopsAtGapAndIncludesEnding() throws {
        var frame = try JSONDecoder().decode(WatchFrame.self,from:Data(overview.utf8)).overview()
        var history = History()
        let first = history.add(frame,uptime:1)
        frame.pool.solo = Solo(id:1,label:"demo:test",state:"ending")
        func next(_ seq: Int, _ delay: Int) -> Reading {
            Reading(stream:frame.stream,seq:seq,stamp:frame.stamp+delay,pool:frame.pool,groups:frame.groups,system:frame.system)
        }
        let ending = history.add(next(3,1000),uptime:2)
        history.gap()
        let resumed = history.add(next(4,1250),uptime:2.25)
        history.transition(nil,at:resumed.stamp+500)
        XCTAssertEqual(history.observedSoloDuration(for:first),1000)
        XCTAssertEqual(history.observedSoloDuration(for:ending),1000)
        XCTAssertEqual(history.observedSoloDuration(for:resumed),500)
    }

    func testPartialCPUChartPreservesMeasuredBands() {
        let pool = Pool(pid:1,budget:10,balance:7,charge:3,max_live:40,sample_ms:100,jobs:3,live:3,queued:0,starts:nil)
        var r = Reading(stream:"p",seq:2,stamp:100,pool:pool,groups:[
            Group(label:"a",live:1,cpus:0.5,band:0),
            Group(label:"b",live:1,cpus:nil,band:1),
            Group(label:"c",live:1,cpus:1,band:2)
        ],system:Metrics())
        XCTAssertNil(r.used)
        XCTAssertEqual(r.cpuBand(0),0...0.5)
        XCTAssertNil(r.cpuBand(1))
        XCTAssertEqual(r.cpuBand(2),0.5...1.5)
        r.groups[1].cpus = 0
        XCTAssertEqual(r.cpuBand(1),0.5...0.5)
        XCTAssertEqual(r.used,1.5)
        r.groups[1].cpus = 1
        XCTAssertEqual(r.cpuBand(2),1.5...2.5)
        XCTAssertEqual(r.used,2.5)
    }

    func testCPUAxisCountsUpByRoundStepsOrDownFromTheTop() throws {
        var frame = try JSONDecoder().decode(WatchFrame.self,from:Data(overview.utf8)).overview()
        let cases: [(Int,[Int])] = [
            (10,[0,2,4,6,8,10]),(16,[0,4,8,12,16]),(80,[0,20,40,60,80]),(96,[0,16,32,48,64,80,96]),
            (4,[0,1,2,3,4]),(1,[0,1]),(12,[0,2,4,6,8,10,12]),(24,[0,4,8,12,16,20,24]),
            (9,[1,3,5,7,9]),(11,[1,3,5,7,9,11]),(17,[1,5,9,13,17]),(22,[2,6,10,14,18,22]),
            (23,[0,3,7,11,15,19,23]),(94,[0,14,34,54,74,94])]
        for (cpus,expected) in cases {
            frame.system.host = Host(cpus:cpus,busy:0,idle:Double(cpus))
            var history = History()
            _ = history.add(frame,uptime:1)
            XCTAssertEqual(history.cpuTicks,expected,"\(cpus) CPUs")
            XCTAssertEqual(history.cpuGridTicks,expected.first == 0 ? expected : [0] + expected)
        }
    }

    func testOutlierDoesNotRescaleOrDiscardRawCPU() throws {
        var frame = try JSONDecoder().decode(WatchFrame.self,from:Data(overview.utf8)).overview()
        frame.system.host = Host(cpus:10,busy:5,idle:5)
        frame.groups[0].cpus = 120
        var history = History()
        let sample = history.add(frame,uptime:1)
        XCTAssertEqual(history.cpuScale,10)
        XCTAssertEqual(sample.used,120)
    }
}

extension TelemetryTests {
    func testLabelWithoutProgressNeverDisplaysObservationTime() throws {
        let r = try JSONDecoder().decode(WatchFrame.self,from:Data(overview.utf8)).overview()
        var h = History()
        let g = Group(label:"build",jobs:1,live:2)
        func push(_ t:Int,_ groups:[Group]) {
            _ = h.add(Reading(stream:"p",seq:t,stamp:1000*t,pool:r.pool,groups:groups,system:r.system),uptime:Double(t))
        }
        push(1,[g])
        push(3,[g])
        XCTAssertNil(h.timing(for:g))
        XCTAssertNil(h.pace(for:g))
        h.gap()
        push(4,[g])
        XCTAssertNil(h.timing(for:g))
        push(5,[])
        push(6,[g])
        XCTAssertNil(h.timing(for:g))
    }

    func testPaceIncludesFailuresAndWithholdsTailEstimate() throws {
        let r = try JSONDecoder().decode(WatchFrame.self,from:Data(overview.utf8)).overview()
        var h = History()
        for t in 0...30 {
            let n = min(t,10)
            let progress = InputProgress(total:12,done:n/2,failed:n-n/2,withdrawn:0,job_id:7)
            let g = Group(label:"test",jobs:1,live:2,queued:10-n,progress:progress)
            _ = h.add(Reading(stream:"p",seq:t,stamp:1000*t,pool:r.pool,groups:[g],system:r.system),uptime:Double(t))
            if t == 9 || t == 30 { XCTAssertNil(h.pace(for:g)) }
            if t == 10 {
                XCTAssertEqual(h.pace(for:g)?.rate,1)
                XCTAssertNil(h.pace(for:g)?.eta)
            }
        }
    }
}

extension TelemetryTests {
    func testCPUTrendExcludesMissingDataAndNeverBridgesBreaks() throws {
        let base = try JSONDecoder().decode(WatchFrame.self,from:Data(overview.utf8)).overview()
        var h = History()
        func add(_ t:Int,_ cpu:Double?) {
            let group = Group(label:"worker",jobs:1,live:1,cpus:cpu)
            _ = h.add(Reading(stream:"p",seq:t,stamp:t,pool:base.pool,groups:[group],system:base.system),uptime:Double(t)/1000)
        }
        add(1000,4)
        add(1250,nil)
        add(1500,4)
        add(2750,0)
        h.gap()
        add(3000,nil)
        add(4000,4)
        let trend = CPUTrend(history:h,width:760,scale:ChartTimeScale())
        XCTAssertEqual(trend.points.filter { $0.startsRun }.count,2)
        XCTAssertFalse(trend.points.contains { $0.age > 1 && $0.age < 1.25 })
        XCTAssertTrue(trend.points.allSatisfy { $0.host == nil })
        XCTAssertEqual(try XCTUnwrap(trend.points.first).bands[0],4,accuracy:1e-6)
        XCTAssertEqual(try XCTUnwrap(trend.points.last).bands[0],4,accuracy:1e-6)
        let idle = try XCTUnwrap(trend.points.last(where:{ $0.age >= 1.25 }))
        XCTAssertLessThan(idle.bands[0],1)
        XCTAssertNil(h.values[1].used)
        XCTAssertEqual(h.values[3].used,0)
    }
}

extension TelemetryTests {
    func testUnknownStartsKeepRunningAndCompletedCounts() {
        let p = InputProgress(total:2,done:0,failed:0,withdrawn:0,job_id:1)
        let g = Group(label:"build",jobs:1,live:1,queued:1,progress:p)
        XCTAssertNil(p.startedCount(live:g.live))
        XCTAssertEqual(g.live,1)
        XCTAssertEqual(g.taskSummary,"0 of 2 done · 1 running · 1 waiting")
        XCTAssertEqual(p.fraction,0)
    }

    func testDistinctStartsMustNotCountRetryAttempts() throws {
        let data = Data(#"{"total":44,"done":1,"failed":0,"withdrawn":0,"job_id":2,"started":4}"#.utf8)
        var p = try JSONDecoder().decode(InputProgress.self,from:data)
        XCTAssertTrue(p.valid(jobs:1,live:2,waiting:41))
        XCTAssertEqual(p.startedCount(live:2),4) // one waiting input is a retry
        p.started = nil
        XCTAssertNil(p.startedCount(live:2))
        XCTAssertEqual(p.startedCount(live:43),44)
        p.started = 100
        XCTAssertNil(p.startedCount(live:2))
    }

    func testSlowTaskPaceShowsRateNeverSecondsPerTask() throws {
        let r = try JSONDecoder().decode(WatchFrame.self,from:Data(overview.utf8)).overview()
        var h = History()
        for t in 0...12 {
            let progress = InputProgress(total:14,done:t/4,failed:0,withdrawn:0,job_id:1,first_start_ms:1000)
            let g = Group(label:"batch",jobs:1,live:1,queued:13-t/4,progress:progress)
            _ = h.add(Reading(stream:"p",seq:t,stamp:1000+t*1000,pool:r.pool,groups:[g],system:r.system),uptime:Double(t))
            if t == 12 {
                XCTAssertEqual(h.timing(for:g)?.text,"12s elapsed · ~4.0s average · ~44s left")
            }
        }
    }
}

extension TelemetryTests {
    func testSummarySwitchesFromStartsToFinishesWithoutFillingEarly() {
        var g = Group(label:"batch",jobs:1,live:0,queued:5,
                      progress:InputProgress(total:5,done:0,failed:0,withdrawn:0,job_id:1,started:0))
        XCTAssertEqual(g.taskSummary,"0 of 5 done · 5 waiting")
        g.live = 1
        g.queued = 4
        g.progress?.started = 1
        XCTAssertEqual(g.taskSummary,"0 of 5 done · 1 running · 4 waiting")
        XCTAssertEqual(g.progress?.fraction,0)
        g.live = 0
        g.queued = 5
        XCTAssertEqual(g.taskSummary,"0 of 5 done · 5 waiting") // waiting for a retry
        g.live = 4
        g.queued = 0
        g.progress = InputProgress(total:5,done:1,failed:0,withdrawn:0,job_id:1,started:5)
        XCTAssertEqual(g.taskSummary,"1 of 5 done · 4 running")
        XCTAssertEqual(g.progress?.percent,20)
        g.progress = InputProgress(total:5,done:1,failed:1,withdrawn:0,job_id:1,started:4)
        g.live = 3
        XCTAssertEqual(g.taskSummary,"2 of 5 done (1 failed) · 3 running")
        XCTAssertEqual(g.progress?.percent,40)
    }

    func testFullyRunningGroupsWithoutStartFieldShowStarts() {
        for n in [1,2,5] {
            let g = Group(label:"suite:review",jobs:n,live:n,queued:0,cpus:0,
                          progress:InputProgress(total:n,done:0,failed:0,withdrawn:0,job_id:nil))
            XCTAssertEqual(g.taskSummary,n == 1 ? "Running" : "\(n) running")
            if n > 1 { XCTAssertNil(g.runCount) } // each run is one task: no need to say it twice
            XCTAssertEqual(g.progress?.fraction,0)
        }
    }

    func testTaskSummaryAndFillExcludeRunningTasks() {
        var p = InputProgress(total:7,done:2,failed:0,withdrawn:0,job_id:1,started:5)
        var g = Group(label:"batch",jobs:1,live:3,queued:2,progress:p)
        XCTAssertEqual(g.taskSummary,"2 of 7 done · 3 running · 2 waiting")
        XCTAssertEqual(p.percent,29)
        XCTAssertEqual(p.fraction,2.0/7.0,accuracy:0.0001)
        g.live = 5
        g.queued = 0
        XCTAssertEqual(g.taskSummary,"2 of 7 done · 5 running")
        XCTAssertEqual(g.progress?.percent,29)
        p = InputProgress(total:7,done:6,failed:1,withdrawn:0,job_id:1)
        XCTAssertEqual(p.percent,100)
        XCTAssertEqual(p.fraction,1)
        let running = InputProgress(total:1,done:0,failed:0,withdrawn:0,job_id:1,started:1)
        XCTAssertEqual(running.fraction,0)
    }

    func testLegacyTaskSummaryDoesNotInventTotalsOrIncludeEmptyWaits() {
        var g = Group(label:"older",jobs:1,live:2)
        XCTAssertEqual(g.taskSummary,"2 running")
        g.queued = 5
        XCTAssertEqual(g.taskSummary,"2 running · 5 waiting")
        g.live = 0
        XCTAssertEqual(g.taskSummary,"5 waiting")
        g.queued = 0
        g.live = 1
        XCTAssertEqual(g.taskSummary,"1 running")
    }
}

extension TelemetryTests {
    func testTimeScaleDragFollowsPointerAcrossReversals() {
        let track = TimeScaleTrack(width:265)
        let start = track.center(29)+7
        let grab = track.grabOffset(at:start,percent:29)
        XCTAssertEqual(grab,7,accuracy:1e-10)
        for x in [start,245,41,155.25,155.0,155.1,36,223,start] {
            let percent = track.percent(at:x,offset:grab)
            XCTAssertEqual(track.center(percent)+grab,x,accuracy:1e-10)
            XCTAssertEqual(1-ChartTimeScale(percent:percent).x(age:60),percent/100,accuracy:1e-10)
        }
        XCTAssertEqual(track.grabOffset(at:240,percent:29),0)
        XCTAssertEqual(track.percent(at:-50,offset:grab),20)
        XCTAssertEqual(track.percent(at:350,offset:grab),80)
    }

    func testChartTimeScaleIsSmoothInvertibleAndDecelerates() {
        for percent in [0.0,20,25,35,40,48,48.1,50,60,70,79.9,80,100] {
            let scale = ChartTimeScale(percent:percent)
            XCTAssertEqual(scale.x(age:0),1)
            XCTAssertEqual(scale.x(age:900),0)
            XCTAssertEqual(1-scale.x(age:60),min(80,max(20,percent))/100,accuracy:1e-10)
            XCTAssertEqual((1-scale.x(age:0.001))/0.001,1/60.0,accuracy:0.000002)
            XCTAssertEqual(scale.x(age:-0.25),1+0.25/60.0,accuracy:1e-10)
            var speed = Double.infinity
            for i in 0..<3600 {
                let t = Double(i)/4
                let x = scale.x(age:t)
                let delta = x-scale.x(age:t+0.25)
                XCTAssertGreaterThan(delta,0)
                XCTAssertLessThan(delta,speed)
                XCTAssertEqual(scale.age(x:x),t,accuracy:0.000001)
                speed = delta
            }
        }
        // The default gives the latest minute half the chart and 5 minutes about 81%.
        XCTAssertEqual(ChartTimeScale().x(age:300),0.185,accuracy:0.002)
        XCTAssertEqual(ChartTimeScale().x(age:60),0.5,accuracy:0.0001)
    }

    func testExpandedMinuteKeepsHistoryAndContinuousMotion() {
        XCTAssertEqual(ChartTimeScale(percent:80).x(age:300),0.1,accuracy:1e-10)
        let track = TimeScaleTrack(width:265)
        for percent in stride(from:20.0,through:80,by:0.5) {
            let scale = ChartTimeScale(percent:percent)
            XCTAssertEqual(track.percent(at:track.center(percent),offset:0),percent,accuracy:1e-10)
            XCTAssertEqual(1-scale.x(age:60),percent/100,accuracy:1e-10)
            let step = 0.001
            let before = (scale.x(age:60-step)-scale.x(age:60))/step
            let after = (scale.x(age:60)-scale.x(age:60+step))/step
            XCTAssertEqual(before,after,accuracy:1e-6)
        }
    }

    func testAxisTicksFollowCurveWithoutCollisions() {
        for percent in stride(from:20.0,through:80,by:1) {
            let scale = ChartTimeScale(percent:percent)
            for width in [520.0,675,760,1100] {
                let ticks = scale.ticks(width:width)
                XCTAssertEqual(ticks.first,900)
                XCTAssertEqual(ticks.last,0)
                XCTAssertTrue(ticks.contains(300) && ticks.contains(60))
                for (a,b) in zip(ticks,ticks.dropFirst()) {
                    XCTAssertGreaterThanOrEqual((scale.x(age:Double(b))-scale.x(age:Double(a)))*width,49)
                }
            }
        }
    }
}

final class PlotRasterTests: XCTestCase {
    private let scale = ChartTimeScale()
    private func at(_ x:Double,_ top:Float,_ base:Float = 0) -> SIMD4<Float> {
        SIMD4(Float(scale.age(x:x/100)),top,base,0)
    }
    private func path(_ p:[SIMD4<Float>]) -> [PlotSegment] {
        zip(p,p.dropFirst()).map { PlotSegment(a:$0,b:$1) }
    }

    func testRatesRoundStepsWithoutMovingSamplesOrOvershoot() {
        let points = (0...24).map { i in
            SIMD4<Float>(Float(24-i)/4, i < 12 ? 0 : 1, 0, 0)
        }
        let smooth = path(points).smoothedRates()
        XCTAssertEqual(smooth.count, points.count-1)
        XCTAssertEqual(smooth.first?.a.y, 0)
        XCTAssertEqual(smooth.last?.b.y, 1)
        XCTAssertGreaterThan(smooth[11].a.y, 0)
        XCTAssertLessThan(smooth[11].b.y, 1)
        for (i, segment) in smooth.enumerated() {
            XCTAssertEqual(segment.a.x, points[i].x)
            XCTAssertEqual(segment.a.w, points[i].y)
            XCTAssertLessThanOrEqual(segment.a.y, segment.b.y)
            if i > 0 { XCTAssertEqual(smooth[i-1].b, segment.a) }
        }
    }

    func testRateSmoothingKeepsMissingIntervalsSeparateFromIdle() {
        let busy = path([SIMD4(1,1,0,0), SIMD4(0.75,1,0,0)])
        let idle = path([SIMD4(0.25,0,0,0), SIMD4(0,0,0,0)])
        let smooth = (busy + idle).smoothedRates()
        XCTAssertEqual(smooth.count, 2)
        XCTAssertEqual(smooth[0].b, SIMD4(0.75,1,0,1))
        XCTAssertEqual(smooth[1].a, SIMD4(0.25,0,0,0))
        XCTAssertTrue([PlotSegment]().smoothedRates().isEmpty)
    }

    func testRateShadingPreservesMeasuredPeaksAtBothDensities() {
        for age: Float in [1,600] {
            let points = path([SIMD4(age+0.25,0,0,0),SIMD4(age,1,0,0),SIMD4(age-0.25,0,0,0)])
            let smoothed = points.smoothedRates()
            XCTAssertLessThan(smoothed[0].b.y, 1)
            for percent in [20.0,80.0] {
                let r = PlotRaster(smoothed,pixels:590,scale:ChartTimeScale(percent:percent),delay:0.35)
                XCTAssertEqual(r.ranges.map { max($0.a.y,$0.b.y) }.max(), 1)
            }
        }
    }

    func testWeightedMeanKeepsBriefPeakAndStackBoundary() throws {
        // A triangular pulse spans only a quarter of a pixel, with several
        // extra samples near the peak. The average should remain 1/8.
        let p = [at(20.1,0),at(20.2,1),at(20.21,0.9),at(20.3,0),at(20.9,0)]
        let r = PlotRaster(path(p),pixels:100,scale:scale,delay:0)
        XCTAssertEqual(r.lines.count,2)
        let center = try XCTUnwrap(r.lines.first?.b)
        XCTAssertEqual(center.x,20.5,accuracy:0.0001)
        XCTAssertEqual(center.y,0.125,accuracy:0.0001)
        XCTAssertEqual(r.ranges.first?.a.y,1)
        XCTAssertEqual(r.ranges.first?.a.z,0)
        let next = p.map { SIMD4($0.x,1,$0.y,0) }
        let stacked = PlotRaster(path(next),pixels:100,scale:scale,delay:0)
        XCTAssertEqual(stacked.lines.map { $0.b.z },r.lines.map { $0.b.y })
    }

    func testBreaksAndChangesOfCoverageWithinOnePixel() {
        let a = path([at(20.1,1),at(20.3,1)])
        let b = path([at(20.5,0),at(20.7,0)])
        let c = path([at(20.7,0.8),at(20.9,0.8)])
        let raster = PlotRaster(a+b+c,pixels:100,scale:scale,delay:0)
        XCTAssertFalse(raster.lines.isEmpty)
        for segment in raster.lines {
            XCTAssertEqual(segment.a.y,segment.b.y,accuracy:0.0001)
            XCTAssertTrue(segment.b.x < 20.4 || segment.a.x > 20.4)
        }
        XCTAssertTrue(raster.ranges.isEmpty)
    }

    func testHostFillStopsAtTheStackEvenWhenPoolExceedsHost() throws {
        var bands = SIMD8<Double>.zero
        bands[0] = 4
        let point = CPUTrend.Point(age:2,host:3,bands:bands,startsRun:false)
        XCTAssertEqual(point.hostVertex(ceiling:10),SIMD4(2,0.3,0.3,0))
    }

    func testHostFillRemainsContinuousAsPartialReadingsAge() throws {
        let pool = Pool(pid:1,budget:10,balance:0,charge:0,max_live:40,sample_ms:100,jobs:2,live:2,queued:0,starts:nil)
        var history = History()
        let system = Metrics(host:Host(cpus:10,busy:8,idle:2))
        for i in 0...384 {
            // One incomplete measurement every three seconds used to leave
            // white strips between shaded windows until the axis compressed.
            let groups = [Group(label:"a",cpus:4),Group(label:"b",cpus:i % 12 == 0 ? nil : 1)]
            _ = history.add(Reading(stream:"test",seq:i,stamp:i*250,pool:pool,groups:groups,system:system),uptime:Double(i)/4)
            guard i == 192 || i == 384 else { continue }
            for percent in [20.0,46.4,80.0] {
                let trend = CPUTrend(history:history,width:700,scale:ChartTimeScale(percent:percent))
                XCTAssertGreaterThan(trend.points.count,10)
                for point in trend.points {
                    let vertex = try XCTUnwrap(point.hostVertex(ceiling:10))
                    XCTAssertEqual(vertex.y,0.8,accuracy:1e-6)
                    XCTAssertEqual(vertex.z,0.5,accuracy:1e-6)
                }
            }
            XCTAssertNil(history.values.last?.used)
            XCTAssertEqual(history.values[i-1].used,5)
        }
    }

    func testFilterUsesBackingPixelsAndKeepsLiveMotion() throws {
        let points = path([at(10.1,0),at(10.8,1),at(11.5,0)])
        let retina = PlotRaster(points,pixels:200,scale:scale,delay:0)
        XCTAssertEqual(retina.lines.count,2)
        XCTAssertTrue(retina.ranges.isEmpty)
        let normal = PlotRaster(points,pixels:100,scale:scale,delay:0)
        XCTAssertEqual(normal.ranges.count,2)
        XCTAssertEqual(normal.ranges.first?.b.x,11)
        let live = path([at(96,0.7),at(100,0.8)])
        let buffered = PlotRaster(live,pixels:200,scale:scale,delay:0.35)
        let end = try XCTUnwrap(buffered.lines.last?.b.x)
        XCTAssertEqual(end,200 * Float(scale.x(age:-0.35)),accuracy:0.0001)
    }
}

final class ProcessorHistoryTests: XCTestCase {
    func testProcessorDeltasDistinguishIdleUnavailableResetAndBusy() throws {
        let a = CPUTicks(stamp:1000,busy:[1,2,3,4,5],idle:[1,1,2,2,2])
        let b = CPUTicks(stamp:1250,busy:[1,7,3,3,6],idle:[7,1,2,8,5])
        let row = try XCTUnwrap(b.interval(since:a))
        XCTAssertEqual(row.loads[0],0)
        XCTAssertEqual(row.loads[1],1)
        XCTAssertTrue(row.loads[2].isNaN)
        XCTAssertTrue(row.loads[3].isNaN)
        XCTAssertEqual(row.loads[4],0.25)
        XCTAssertNil(a.interval(since:b))
        XCTAssertNil(CPUTicks(stamp:3000,busy:b.busy,idle:b.idle).interval(since:a))
        XCTAssertNil(CPUTicks(stamp:1250,busy:[1],idle:[0]).interval(since:a))
    }

    func testHeatmapRowsPutTheFastestCoresAtTheBottom() {
        // An M5 Pro in small: macOS numbers its Super cores last.
        let mac = CoreRows([CoreClass(name:"Super",cpus:[4,5]),CoreClass(name:"Performance",cpus:[0,1,2,3])],count:6)
        XCTAssertEqual(mac.cpus,[4,5,0,1,2,3])
        XCTAssertEqual(mac.cuts,[2])
        XCTAssertEqual(mac.label(0),"CPU 5 · Super")
        XCTAssertEqual(mac.label(2),"CPU 1 · Performance")
        XCTAssertEqual(mac.kinds.map(\.rows),[0..<2,2..<6])

        let intel = CoreRows([CoreClass(name:"Performance",cpus:[0,1,2]),CoreClass(name:"Efficiency",cpus:[3,4]),
                              CoreClass(name:"Low-power",cpus:[6])],count:7)
        XCTAssertEqual(intel.cpus,[0,1,2,3,4,6,5])
        XCTAssertEqual(intel.cuts,[3,5,6])
        XCTAssertEqual(intel.label(6),"CPU 6","offline when the pool started")

        // Older pools, one kind of core, and lists that do not fit the
        // readings all keep OS order.
        for classes in [[],[CoreClass(name:"Performance",cpus:[0,1,2])],
                        [CoreClass(name:"Super",cpus:nil),CoreClass(name:"Performance",cpus:nil)],
                        [CoreClass(name:"Super",cpus:[3]),CoreClass(name:"Performance",cpus:[0,1])],
                        [CoreClass(name:"Super",cpus:[1]),CoreClass(name:"Performance",cpus:[0,1])]] {
            let plain = CoreRows(classes,count:3)
            XCTAssertEqual(plain.cpus,[0,1,2])
            XCTAssertTrue(plain.cuts.isEmpty && plain.kinds.isEmpty)
            XCTAssertEqual(plain.label(2),"CPU 3")
        }
        XCTAssertEqual(CoreRows([],count:0).cpus,[])
    }

    func testHeatmapKeepsRowsAndGapsAcrossCompressedColumns() throws {
        let rows = [CPUInterval(start:32000,end:32250,loads:[1,0,0]),
                    CPUInterval(start:32250,end:33000,loads:[0,1,.nan]),
                    CPUInterval(start:33100,end:33350,loads:[0,0,1])]
        let bins = CPUInterval.columns(rows,latest:900000,ages:CPUInterval.gridAges(width:700,scale:ChartTimeScale()))
        XCTAssertEqual(bins.count,2)
        let first = try XCTUnwrap(bins.first)
        XCTAssertEqual(first.loads[0],0.25)
        XCTAssertEqual(first.loads[1],0.75)
        XCTAssertTrue(first.loads[2].isNaN)
        XCTAssertEqual(first.end,33000)
        XCTAssertEqual(bins.last?.start,33100)
        XCTAssertEqual(bins.last?.loads,[0,0,1])
    }

    func testMovingHeatmapAveragesUnderFixedDividers() {
        let rows = [CPUInterval(start:1000000,end:1899500,loads:[0]),
                    CPUInterval(start:1899500,end:1901000,loads:[1])]
        for percent in [20.0,46.4,80.0] {
            let ages = CPUInterval.gridAges(width:762,scale:ChartTimeScale(percent:percent))
            let a = CPUInterval.columns(rows,latest:1900000,ages:ages)
            let b = CPUInterval.columns(rows,latest:1900017,ages:ages)
            XCTAssertEqual(a.count,ages.count-1)
            XCTAssertEqual(a.map { $0.start+17 },b.map { $0.start })
            XCTAssertEqual(a.map { $0.end+17 },b.map { $0.end })
            guard let last = b.last else { return XCTFail("Missing live cell") }
            XCTAssertEqual(last.loads[0],517/Float(last.end-last.start),accuracy:0.00001)
        }
    }

    // Without scrolling (Reduce Motion) the edge steps with each reading. The
    // feed's ticks are level with the overview or one or two readings behind.
    func testSteppedHeatmapKeepsItsLastCellWhenTicksTrail() throws {
        let ages = CPUInterval.gridAges(width:762,scale:ChartTimeScale())
        var clock = ChartClock()
        var short = 0
        for i in 0..<40 {
            let stamp = 1_900_000+250*i
            clock.receive(stamp:stamp,uptime:Double(i)/4)
            let rows = [CPUInterval(start:1_000_000,end:stamp-250*(i%3),loads:[0.5])]
            let edge = Int(clock.settled)
            let cells = CPUInterval.columns(rows,latest:edge,ages:ages)
            XCTAssertEqual(cells.count,ages.count-1)
            XCTAssertEqual(cells.last?.end,edge)
            if CPUInterval.columns(rows,latest:stamp,ages:ages).last?.end != stamp { short += 1 }
        }
        XCTAssertGreaterThan(short,0,"an edge at the newest reading would cut the cell")
        clock.stop()
        XCTAssertEqual(clock.settled,Double(clock.latest))
    }

    func testHeatmapWidthAndTimeCoverageAcrossWarp() throws {
        let loads = [Float](repeating:0.25,count:96)
        let samples = (0..<3600).map { i in CPUInterval(start:1000000+250*i,end:1000250+250*i,loads:loads) }
        for percent in [20.0,46.4,80.0] {
            let scale = ChartTimeScale(percent:percent)
            let bins = CPUInterval.columns(samples,latest:1900000,ages:CPUInterval.gridAges(width:762,scale:scale))
            var cursor = 1000000
            for c in bins {
                XCTAssertEqual(c.start,cursor)
                XCTAssertGreaterThan(c.end,c.start)
                XCTAssertEqual(c.loads,loads)
                let dx = scale.x(age:Double(1900000-c.end)/1000)-scale.x(age:Double(1900000-c.start)/1000)
                XCTAssertLessThanOrEqual(dx*762,14.01)
                cursor = c.end
            }
            XCTAssertEqual(cursor,1900000)
            XCTAssertLessThan(bins.count,140)
        }
    }
}


extension TelemetryTests {
    /// Each reading drawn lays out the whole window, so one that only moves
    /// the figures waits for the half second where they change.
    func testReadingsRedrawTwiceASecondAndAtOnceForNews() throws {
        func reading(_ seq: Int,_ stamp: Int, solo: Solo? = nil, stream: String = "p") -> Update {
            var pool = Pool(pid:1,budget:10,balance:0,charge:0,max_live:40,sample_ms:100,jobs:1,live:1,queued:0,starts:nil)
            pool.solo = solo
            return .reading(Reading(stream:stream,seq:seq,stamp:stamp,pool:pool,groups:[Group(label:"a",cpus:Double(seq))],
                                    system:Metrics(host:Host(cpus:10,busy:Double(seq),idle:0))))
        }
        var s = Session(), drawn = [Int]()
        func take(_ u: Update) -> Bool {
            let old = s
            s.accept(u,uptime:Double(s.current?.stamp ?? 0)/1000)
            return s.redraws(after:old)
        }
        XCTAssertTrue(take(reading(1,1_000_100)),"the first reading")
        for i in 1...16 where take(reading(1+i,1_000_100+250*i)) { drawn.append(i) }
        XCTAssertEqual(drawn,[2,4,6,8,10,12,14,16])
        // News doesn't wait: a solo run, a lost feed, and its return.
        let solo = try JSONDecoder().decode(Solo.self,from:Data(#"{"id":7,"label":"a","state":"exclusive"}"#.utf8))
        XCTAssertTrue(take(reading(18,1_004_200,solo:solo)))
        XCTAssertFalse(take(reading(19,1_004_300,solo:solo)))
        s.disconnect("lost")
        XCTAssertTrue(take(reading(20,1_004_400,solo:solo)))
        XCTAssertTrue(take(reading(21,1_004_450,stream:"q")))
    }

    func testNewReadingDoesNotMoveVisibleCPUCurveAtPacketBoundary() throws {
        let pool = Pool(pid:1,budget:10,balance:0,charge:0,max_live:40,sample_ms:100,jobs:1,live:1,queued:0,starts:nil)
        var history = History()
        // The window redraws every other reading, so compare with two back.
        var drawn = [History]()
        for i in 0...19 {
            let v = i < 15 ? 1.0 : 9.0
            let system = Metrics(host:Host(cpus:10,busy:v,idle:10-v))
            let row = Reading(stream:"test",seq:i,stamp:1000000+i*250,pool:pool,
                              groups:[Group(label:"a",cpus:v)],system:system)
            drawn.append(history)
            _ = history.add(row,uptime:Double(i)/4)
            guard i >= 15 else { continue }
            let previous = drawn[i-1]
            for percent in [20.0,46.4,80.0] {
                let scale = ChartTimeScale(percent:percent)
                let old = CPUTrend(history:previous,width:490,scale:scale)
                let new = CPUTrend(history:history,width:490,scale:scale)
                // The same two knots straddle the dot on both frames.
                for offset in [0.0,50.0] {
                    let ms = ChartClock.bufferMS - offset
                    let p = try XCTUnwrap(old.points.first { abs(Double($0.age)*1000-(ms-Double(History.textMS))) < 0.01 })
                    let q = try XCTUnwrap(new.points.first { abs(Double($0.age)*1000-ms) < 0.01 })
                    XCTAssertEqual(try XCTUnwrap(p.host),try XCTUnwrap(q.host),accuracy:0.001)
                    XCTAssertEqual(p.bands[0],q.bands[0],accuracy:0.001)
                }
            }
        }
    }

    func testCPUTrendSmoothsAlternatingLoadWithoutChangingRawSamples() throws {
        let pool = Pool(pid:1,budget:10,balance:0,charge:0,max_live:40,sample_ms:100,jobs:2,live:2,queued:0,starts:nil)
        var history = History()
        for i in 0...1200 {
            let value = i.isMultiple(of:2) ? 8.0 : 2.0
            let groups = [Group(label:"a",cpus:value/2),Group(label:"b",cpus:1)]
            let system = Metrics(host:Host(cpus:10,busy:value,idle:10-value))
            _ = history.add(Reading(stream:"test",seq:i,stamp:i*250,pool:pool,groups:groups,system:system),uptime:Double(i)/4)
        }
        for percent in [20.0,46.4,80.0] {
            let trend = CPUTrend(history:history,width:765,scale:ChartTimeScale(percent:percent))
            // Knots every 1.5 points, plus the knots at fixed times behind
            // Now, an eighth of the radius apart: well under a thousand.
            XCTAssertLessThanOrEqual(trend.points.count,800)
            XCTAssertEqual(trend.points.last?.age,0)
            let interior = trend.points.filter { $0.age > 2 && $0.age < 8 }
            XCTAssertGreaterThan(interior.count,10)
            for p in interior {
                let busy = try XCTUnwrap(p.host)
                XCTAssertEqual(busy,5,accuracy:0.15)
                XCTAssertEqual(p.bands[0]*2,busy,accuracy:1e-6)
                XCTAssertEqual(p.bands[1],1,accuracy:1e-6)
                XCTAssertEqual(try XCTUnwrap(p.hostVertex(ceiling:10)).z,Float((busy/2+1)/10),accuracy:1e-6)
            }
        }
        XCTAssertEqual(history.values.count,1201)
        XCTAssertEqual(history.values.last?.system.host?.busy,8)
        XCTAssertEqual(history.values[1199].system.host?.busy,2)
    }

    // A busy label whose newest task is not measured yet keeps its height:
    // no hole at the live end that a wider kernel fills in later.
    func testCPUTrendKeepsALabelWhileItsNewestTaskIsUnmeasured() throws {
        let pool = Pool(pid:1,budget:96,balance:0,charge:0,max_live:96,sample_ms:100,jobs:1,live:32,queued:0,starts:nil)
        func run(_ partial: Bool) -> [CPUTrend.Point] {
            var history = History()
            for i in 0..<40 {
                var g = Group(label:"views",jobs:1,live:32,cpus:i >= 33 ? nil : 32)
                if partial && g.cpus == nil { g.cpus_measured = 31 }
                _ = history.add(Reading(stream:"t",seq:i,stamp:i*250,pool:pool,groups:[g],
                                        system:Metrics(host:Host(cpus:96,busy:33,idle:63))),uptime:Double(i)/4)
            }
            return CPUTrend(history:history,width:765,scale:ChartTimeScale()).points
        }
        for p in run(false) { XCTAssertEqual(p.bands.sum(),32,accuracy:1e-6) }
        for p in run(true) { XCTAssertGreaterThan(p.bands.sum(),30.9) }
    }

    func testCPUTrendRespectsHostLossAndMixedOverflowBand() throws {
        let pool = Pool(pid:1,budget:10,balance:0,charge:0,max_live:40,sample_ms:100,jobs:8,live:8,queued:0,starts:nil)
        var history = History()
        let groups = (0..<8).map { Group(label:String($0),cpus:$0 == 7 ? nil : 1) }
        for i in 0..<12 {
            let host = (4...7).contains(i) ? nil : Host(cpus:10,busy:9,idle:1)
            _ = history.add(Reading(stream:"test",seq:i,stamp:i*250,pool:pool,groups:groups,system:Metrics(host:host)),uptime:Double(i)/4)
        }
        let trend = CPUTrend(history:history,width:765,scale:ChartTimeScale())
        XCTAssertEqual(trend.points.filter { $0.startsRun }.count,3)
        XCTAssertTrue(trend.points.contains { $0.host == nil })
        for p in trend.points {
            let vertex = p.hostVertex(ceiling:10)
            if p.host == nil { XCTAssertNil(vertex) }
            else { XCTAssertEqual(try XCTUnwrap(vertex).z,0.7,accuracy:1e-6) }
            XCTAssertEqual(p.bands.sum(),7,accuracy:1e-6)
        }
    }
}

extension TelemetryTests {
    func testDurationsAndEstimatesReadAsWords() {
        XCTAssertEqual(duration(12),"12s")
        XCTAssertEqual(duration(263),"4m 23s")
        XCTAssertEqual(duration(1260),"21m 00s")
        XCTAssertEqual(duration(4020),"1h 07m")
        XCTAssertEqual(etaText(1070),"~17m 50s left")
        XCTAssertEqual(taskTime(34.2),"34s")
        XCTAssertEqual(taskTime(4.04),"4.0s")
        XCTAssertEqual(rateText(2.36),"2.4 tasks/s")
        XCTAssertEqual(rateText(0.01),"0.6 tasks/min")
        XCTAssertEqual(rateText(0.33),"0.3 tasks/s")
        XCTAssertEqual(taskCount(1,"running task"),"1 running task")
        XCTAssertEqual(taskCount(2,"running task"),"2 running tasks")
        XCTAssertEqual(waitWords("cpu"),"waiting for CPU")
        XCTAssertEqual(waitWords("solo job 583"),"blocked by solo run 583")
        XCTAssertEqual(waitWords("after job 245"),"waiting for run 245 to end")
    }

    func testServerStoryFieldsDecodeAndDrivePlainWords() throws {
        let data = Data(#"{"total":1000,"done":300,"failed":0,"withdrawn":0,"job_id":9,"max":30,"finished_n":300,"finished_wall_ms":3810000,"finished_cpu_ms":1257300,"eta_lo_ms":290000,"eta_hi_ms":300000,"eta_reason":"ok"}"#.utf8)
        let p = try JSONDecoder().decode(InputProgress.self,from:data)
        XCTAssertEqual(p.max,30)
        XCTAssertEqual(try XCTUnwrap(p.averageTask),12.7,accuracy:0.01)
        XCTAssertEqual(try XCTUnwrap(p.cpuEach),0.33,accuracy:0.001)
        XCTAssertEqual(p.serverETA,"~4m 55s left")
        var q = p
        q.eta_reason = "waiting_for_cpu"
        XCTAssertEqual(q.serverETA,"waiting for CPU")
        q.eta_reason = nil
        XCTAssertNil(q.serverETA)
    }

    // 30 running that finish 1.0 tasks/s take about 30s each, not 1s.
    func testAverageTaskUsesLittlesLawNotTheGapBetweenFinishes() throws {
        let r = try JSONDecoder().decode(WatchFrame.self,from:Data(overview.utf8)).overview()
        var h = History()
        var g = Group(label:"one",jobs:1)
        for t in 0...10 {
            g = Group(label:"one",jobs:1,live:30,queued:500-t,progress:InputProgress(total:600,done:70+t,failed:0,withdrawn:0,job_id:3))
            _ = h.add(Reading(stream:"p",seq:t+2,stamp:1000+t*1000,pool:r.pool,groups:[g],system:r.system),uptime:Double(t))
        }
        let avg = try XCTUnwrap(h.averageTask(for:g))
        XCTAssertEqual(avg.seconds,30,accuracy:0.01)
        XCTAssertTrue(avg.estimated)
    }

    func testBlockerNamesTheSoloOwnerAndWhatItWaitsFor() throws {
        let r = try JSONDecoder().decode(WatchFrame.self,from:Data(overview.utf8)).overview()
        var pool = r.pool
        pool.solo = Solo(id:583,label:"rig:timing",state:"draining",draining:1)
        pool.solo?.oldest_job = 525
        pool.solo?.oldest_start_ms = 1000
        let busy = Group(label:"emdb:test",jobs:1,live:1,progress:InputProgress(total:1,done:0,failed:0,withdrawn:0,job_id:525,first_start_ms:1000))
        let held = Group(label:"emdb:model",jobs:4,queued:704,holds:["solo job 583":704])
        var h = History()
        _ = h.add(Reading(stream:"p",seq:2,stamp:1000+5_220_000,pool:pool,groups:[busy,held],system:r.system),uptime:0)
        XCTAssertEqual(h.blocker(for:held,host:"pup"),
            "Blocked: rig:timing (run 583) is waiting for emdb:test (run 525, running 1h 27m) to finish, then runs alone on pup.")
        XCTAssertNil(h.blocker(for:busy,host:"pup"))
    }
}

extension TelemetryTests {
    // The server lists each job of a multi-job label under progress.jobs.
    func testLabelWithSeveralJobsYieldsOneRowPerJob() throws {
        let field = #""progress":{"total":30,"done":5,"failed":1,"withdrawn":0,"retried":2,"jobs":[{"job_id":587,"total":10,"done":5,"failed":1,"withdrawn":0,"running":2,"waiting":2,"held":"cpu","max":2,"eta_reason":"too_few"},{"job_id":590,"total":20,"done":0,"failed":0,"withdrawn":0,"running":0,"waiting":20,"held":"cpu"}],"omitted_jobs":1},"holds":{"cpu":22}"#
        let json = overview.replacingOccurrences(of:#""jobs":1,"running":1,"waiting":0,"cpus":null,"holds":{}"#,with:#""jobs":2,"running":2,"waiting":22,"cpus":1.5,"# + field)
            .replacingOccurrences(of:#""counts":{"jobs":5,"running":1,"waiting":4}"#,with:#""counts":{"jobs":6,"running":2,"waiting":26},"available":0.4,"cpu_limit":"host idle","host_idle":0.4,"done_total":12,"failed_total":1"#)
        let frame = try JSONDecoder().decode(WatchFrame.self,from:Data(json.utf8))
        let r = try frame.overview()
        XCTAssertEqual(r.pool.cpu_limit,"host idle")
        XCTAssertEqual(r.pool.spare,0.4)
        XCTAssertEqual(r.pool.done_total,12)
        let rows = r.groups[0].members
        XCTAssertEqual(rows.map { $0.progress?.job_id },[587,590])
        XCTAssertEqual(rows[0].taskSummary,"6 of 10 done (1 failed) · 2 running · 2 waiting")
        XCTAssertEqual(rows[1].waitText,"waiting for CPU")
        XCTAssertEqual(r.groups[0].progress?.omitted_jobs,1)
        XCTAssertNotEqual(rows[0].id,r.groups[0].id)
        var h = History()
        _ = h.add(r,uptime:0)
        XCTAssertEqual(h.outlook(for:rows[0]),"estimate after 5 finish")
        var solo = rows[1]
        solo.holds = ["solo job 8":20]
        solo.progress?.eta_reason = "waiting_for_cpu"
        XCTAssertEqual(h.outlook(for:solo),"blocked by solo run 8")
    }
}

extension TelemetryTests {
    // Text figures hold between half-second boundaries and average ~2 s.
    func testSteadyFiguresChangeTwiceASecondAndAverage() throws {
        let r = try JSONDecoder().decode(WatchFrame.self,from:Data(overview.utf8)).overview()
        var h = History()
        func push(_ stamp:Int,_ cpu:Double) {
            let g = Group(label:"one",jobs:1,live:1,cpus:cpu)
            _ = h.add(Reading(stream:"p",seq:stamp,stamp:stamp,pool:r.pool,groups:[g],system:r.system),uptime:Double(stamp)/1000)
        }
        for (i,stamp) in stride(from:1000,through:3000,by:250).enumerated() { push(stamp,Double(i % 2 == 0 ? 2 : 4)) }
        let g = Group(label:"one",jobs:1,live:1,cpus:4)
        let at3000 = try XCTUnwrap(h.steadyCPUs(g))
        XCTAssertEqual(at3000,3,accuracy:0.3)
        push(3250,100)
        XCTAssertEqual(h.steadyCPUs(g),at3000) // same half-second: unchanged
        push(3500,100)
        XCTAssertNotEqual(h.steadyCPUs(g),at3000)
    }
}

extension TelemetryTests {
    func testEachShowsOnlyWithTwoOrMoreRunning() {
        var g = Group(label:"one",jobs:1,live:0,cpus:0)
        XCTAssertNil(g.each(0))
        g.live = 1
        XCTAssertNil(g.each(0.9))
        g.live = 2
        XCTAssertEqual(g.each(1.5),"0.8 each")
        g.live = 30
        XCTAssertEqual(g.each(10),"0.3 each")
        XCTAssertNil(g.each(nil))
    }
}

extension TelemetryTests {
    func testOpenJobRowShowsCommandLimitsSlowestTasksAndFailures() throws {
        let json = """
        {"id":7,"label":"emdb:crashlab-inv","total":40,"running":10,"waiting":20,"done":3,"failed":7,
         "max":10,"timeout_ms":300000,"retries":1,"finished_n":12,
         "command":["/usr/bin/env","sh","-c","echo it's $RIPSAW_INDEX"],"command_more":2,
         "failures":[{"index":1,"code":2},{"index":2,"code":3},{"index":4,"code":1},{"index":5,"code":124},{"index":9,"code":137,"error":"host out of memory"}]}
        """
        let job = try JSONDecoder().decode(Job.self,from:Data(json.utf8))
        let tasks = (0..<10).map { Attempt(job:7,index:20+$0,pid:100+$0,try:1+$0%2,seconds:Double($0*30),cpus:0.5,pending:false) }
        let g = Group(label:"emdb:crashlab-inv",jobs:1,live:10,queued:20,
                      progress:InputProgress(total:40,done:3,failed:7,withdrawn:0,job_id:7))
        let d = JobDetail(group:g,job:job,tasks:tasks)
        XCTAssertEqual(d.id,7)
        XCTAssertEqual(d.command,"/usr/bin/env sh -c 'echo it'\\''s $RIPSAW_INDEX' … 2 more arguments")
        XCTAssertEqual(d.limits,"Time limit 5m 00s per task · at most 10 at a time · 1 retry per task")
        XCTAssertEqual(d.running.map(\.task),[29,28,27,26,25,24,23,22])
        XCTAssertEqual(d.moreRunning,2)
        XCTAssertEqual(d.failures.first,"Task 9 · exit 137 · host out of memory")
        XCTAssertEqual(d.failures[1],"Task 5 · exit 124")
        XCTAssertEqual(d.failures.count,5)
        XCTAssertEqual(d.moreFailures,2)
    }

    func testOpenJobRowOmitsWhatTheServerDidNotSend() {
        // Watch feed only (a remote host): limits from the story, nothing else.
        var p = InputProgress(total:1,done:0,failed:0,withdrawn:0,job_id:3)
        p.finished_n = 0
        let one = Group(label:"a:b",jobs:1,live:1,progress:p)
        var d = JobDetail(group:one,job:nil,tasks:[])
        XCTAssertNil(d.command)
        XCTAssertEqual(d.limits,"No time limit")
        XCTAssertTrue(d.running.isEmpty && d.failures.isEmpty)
        // An older server sends no story: no limits line rather than a guess.
        d = JobDetail(group:Group(label:"a:b",jobs:1,live:1,progress:InputProgress(total:1,done:0,failed:0,withdrawn:0,job_id:3)),job:nil,tasks:[])
        XCTAssertNil(d.limits)
        // A one-task job lists no running-task table.
        let t = [Attempt(job:3,index:0,pid:9,try:1,seconds:5,cpus:1,pending:false)]
        XCTAssertTrue(JobDetail(group:one,job:nil,tasks:t).running.isEmpty)
    }

    func testStatusJobForARowMatchesIDAndLabel() {
        let r = Reading(stream:"p",seq:1,stamp:0,pool:Pool(pid:1,budget:4,balance:4,charge:0,max_live:4,sample_ms:100,jobs:2,live:0,queued:0,starts:nil),
                        groups:[],system:Metrics(memory_state:"normal"))
        let jobs = [Job(id:5,label:"x:one",total:2,running:1,waiting:1,done:0,failed:0),
                    Job(id:6,label:"x:two",total:2,running:1,waiting:1,done:0,failed:0)]
        let s = Snapshot(reading:r,detail:Status(pid:1,budget:4,max_live:4,sample_ms:100,balance:4,starts:nil,now_ms:0,host:nil,solo:nil,
                         disk:nil,memory:nil,memory_pressure:nil,automatic:true,budget_automatic:nil,idle:nil,warning:nil,
                         pool_version:nil,accounting:nil,jobs:jobs,tasks:[]))
        XCTAssertEqual(s.job(for:Group(label:"x:two",jobs:1))?.id,6)
        XCTAssertEqual(s.job(for:Group(label:"x:one",jobs:1,progress:InputProgress(total:2,done:0,failed:0,withdrawn:0,job_id:5)))?.id,5)
        XCTAssertNil(s.job(for:Group(label:"x:two",jobs:1,progress:InputProgress(total:2,done:0,failed:0,withdrawn:0,job_id:5))))
        XCTAssertNil(s.job(for:Group(label:"x:one",jobs:2)))
    }
}

extension TelemetryTests {
    func testHeldRowsNameTheirHold() throws {
        XCTAssertEqual(Group(label:"emdb:disk",jobs:1,queued:5,holds:["label limit":5]).holdLine(),"job limit")
        var disk = Group(label:"emdb:disk",jobs:3,live:1,queued:5,holds:["label limit":5])
        disk.max_label = 1
        XCTAssertEqual(disk.holdLine(),"1 at a time (--max-job 1)")
        XCTAssertEqual(disk.waitText,"waiting: runs 1 at a time (--max-job 1)")
        XCTAssertEqual(Group(label:"rig:build",jobs:3,queued:9,holds:["cpu":3,"job limit":6]).holdLine(),"run limit (6) · waiting for CPU (3)")
        XCTAssertNil(Group(label:"a:b",jobs:1,live:2).holdLine())
        // The owner's example: job 1878 waits behind job 8059 under --max-job 1.
        let member = Group(label:"emdb:disk",jobs:1,queued:90,holds:["label limit":90],member:true,max_label:1)
        XCTAssertEqual(member.holdWords(label:disk,running:[8059]).map(\.text),
                       ["Runs 1 at a time — --max-job 1 is set for emdb:disk. 1 running now (run 8059)."])
        var four = member
        four.max_label = 4
        XCTAssertEqual(four.holdWords(label:Group(label:"emdb:disk",jobs:2,live:4),running:[1,2]).first?.text,
                       "Runs up to 4 at a time — --max-job 4 is set for emdb:disk. 4 running now (runs 1, 2).")
        let max2 = Group(label:"a:b",jobs:1,live:2,queued:7,holds:["job limit":7],progress:InputProgress(total:9,done:0,failed:0,withdrawn:0,job_id:3,max:2))
        XCTAssertEqual(max2.holdWords().first?.text,"Runs up to 2 at a time — its submitter set --max 2. 2 running now.")
        var pool = Pool(pid:1,budget:8,balance:0.4,charge:7.6,max_live:48,sample_ms:100,jobs:1,live:7,queued:3,starts:nil)
        let cpu = Group(label:"a:c",jobs:1,live:7,queued:3,holds:["cpu":3])
        XCTAssertEqual(cpu.holdWords(pool:pool).first?.setting,"Budget 8 CPUs (ripsaw set --cpus).")
        pool.cpu_limit = "host idle"; pool.available = 0.2
        XCTAssertTrue(cpu.holdWords(pool:pool).first?.why.contains("other programs") == true)
        let mixed = Group(label:"a:d",jobs:1,queued:5,holds:["memory pressure":3,"disk I/O":2]).holdWords()
        XCTAssertEqual(mixed.map(\.setting),[nil,"Disk pacing (ripsaw set --disk auto)."])
        XCTAssertEqual(mixed.first?.after,"(3 waiting)")
        let need = Group(label:"a:e",jobs:1,live:2,queued:4,holds:["memory need":4]).holdWords().first
        XCTAssertEqual(need?.setting,"Its submitter set --memory-need or --memory-max.")
        XCTAssertEqual(waitWords("memory need"),"waiting for room in memory")
        XCTAssertEqual(waitWords("memory turn"),"waiting while a larger task gets room in memory")
        let space = Group(label:"rig:build",jobs:1,live:2,queued:3,holds:["disk space":3]).holdWords().first
        XCTAssertEqual(space?.setting,"Its submitter set --disk-need.")
        XCTAssertEqual(waitWords("disk space"),"waiting for disk space")
        XCTAssertEqual(waitWords("disk turn"),"waiting while an earlier task gets disk space")
        // The feed's max_label reaches the group and its job rows.
        let row = try JSONDecoder().decode(WatchFrame.Row.self,from:Data(#"{"label":"emdb:disk","jobs":2,"running":1,"waiting":2,"cpus":1,"holds":{"label limit":2},"max_label":1,"progress":{"total":4,"done":1,"failed":0,"withdrawn":0,"jobs":[{"total":2,"done":1,"failed":0,"withdrawn":0,"job_id":4,"running":1,"waiting":0},{"total":2,"done":0,"failed":0,"withdrawn":0,"job_id":5,"running":0,"waiting":2,"held":"label limit"}]}}"#.utf8)).group()
        XCTAssertEqual(row.members.last?.holdWords(label:row,running:[4]).first?.text,
                       "Runs 1 at a time — --max-job 1 is set for emdb:disk. 1 running now (run 4).")
    }

    func testFeedCommandIsKeptAfterItsFirstFrame() throws {
        func frame(_ seq: Int, command: Bool) -> String {
            let detail = command ? #","command":["/bin/sh","-c","make -j4"],"failures":[{"index":2,"code":1}],"failed_more":3"# : ""
            return """
            {"v":1,"pool_id":"p","seq":\(seq),"type":"overview","ts_ms":\(1000*seq),"pid":1,"budget":4,"balance":4,"max_live":4,"sample_ms":100,
             "starts":0,"accounting":"x","host":null,"memory":{"state":"normal"},"memory_pressure":false,"disk":null,
             "counts":{"jobs":1,"running":1,"waiting":0},"omitted":{"groups":0,"jobs":0,"running":0,"waiting":0},
             "groups":[{"label":"a:b","jobs":1,"running":1,"waiting":0,"cpus":1,"holds":{},
               "progress":{"total":9,"done":4,"failed":4,"withdrawn":0,"job_id":7,"finished_n":8\(detail)}}]}
            """
        }
        var s = Session()
        s.accept(.hello("p","host",250,detail:true),uptime:0)
        for (i,c) in [true,false].enumerated() {
            let r = try JSONDecoder().decode(WatchFrame.self,from:Data(frame(i+2,command:c).utf8)).overview()
            s.accept(.reading(r),uptime:Double(i))
        }
        XCTAssertTrue(s.supportsDetail)
        XCTAssertEqual(s.commands[7],"/bin/sh -c 'make -j4'")
        let g = try XCTUnwrap(s.current?.groups.first)
        XCTAssertNil(g.progress?.command)
        let d = JobDetail(group:g,job:nil,tasks:[],sent:s.commands[7])
        XCTAssertEqual(d.command,"/bin/sh -c 'make -j4'")
        let first = try JSONDecoder().decode(WatchFrame.self,from:Data(frame(2,command:true).utf8)).overview().groups[0]
        let f = JobDetail(group:first,job:nil,tasks:[])
        XCTAssertEqual(f.failures,["Task 2 · exit 1"])
        XCTAssertEqual(f.moreFailures,3)
        s.accept(.finished(Completion(id:7,label:"a:b",total:9,done:5,failed:4,result:"failure",code:1)),uptime:3)
        XCTAssertNil(s.commands[7])
    }
}

extension TelemetryTests {
    func testLabelJobsComeFromStatusWhenTheFeedDoesNotListThem() {
        let r = Reading(stream:"p",seq:1,stamp:0,pool:Pool(pid:1,budget:4,balance:4,charge:0,max_live:4,sample_ms:100,jobs:2,live:1,queued:2,starts:nil),
                        groups:[],system:Metrics(memory_state:"normal"))
        var held = Job(id:9,label:"emdb:disk",total:3,running:0,waiting:2,done:0,failed:1,held:"label limit")
        held.max_label = 1
        let jobs = [Job(id:8,label:"emdb:disk",total:2,running:1,waiting:0,done:1,failed:0), held,
                    Job(id:3,label:"other",total:1,running:0,waiting:1,done:0,failed:0)]
        let s = Snapshot(reading:r,detail:Status(pid:1,budget:4,max_live:4,sample_ms:100,balance:4,starts:nil,now_ms:0,host:nil,solo:nil,
                         disk:nil,memory:nil,memory_pressure:nil,automatic:true,budget_automatic:nil,idle:nil,warning:nil,
                         pool_version:nil,accounting:nil,jobs:jobs,tasks:[]))
        let label = Group(label:"emdb:disk",jobs:2,live:1,queued:2,holds:["label limit":2])
        let rows = s.members(of:label)
        XCTAssertEqual(rows.map { $0.progress?.job_id },[8,9])
        XCTAssertEqual(rows[1].holdLine(labelLive:label.live),"1 at a time (--max-job 1)")
        XCTAssertEqual(rows[1].progress?.failed,1)
        XCTAssertEqual(s.job(for:rows[1])?.id,9)
        XCTAssertTrue(s.members(of:Group(label:"other",jobs:1)).isEmpty)
    }
}

extension TelemetryTests {
    func testCountLineDropsZerosThatSayNothing() {
        func g(_ total: Int,_ done: Int,_ failed: Int,live: Int,queued: Int,jobs: Int = 3) -> Group {
            Group(label:"x",jobs:jobs,live:live,queued:queued,progress:InputProgress(total:total,done:done,failed:failed,withdrawn:0,job_id:jobs == 1 ? 5 : nil))
        }
        // emdb:gate: three one-task jobs, all running.
        XCTAssertEqual(g(3,0,0,live:3,queued:0).taskSummary,"3 running")
        XCTAssertNil(g(3,0,0,live:3,queued:0).runCount)
        XCTAssertEqual(g(30,29,0,live:1,queued:0).runCount,"3 runs")
        XCTAssertEqual(g(2000,0,0,live:0,queued:2000,jobs:1).taskSummary,"0 of 2,000 done · 2,000 waiting")
        XCTAssertEqual(g(10,4,0,live:6,queued:0).taskSummary,"4 done · 6 running")
        XCTAssertEqual(g(10,0,2,live:8,queued:0).taskSummary,"2 done (2 failed) · 8 running")
        XCTAssertFalse(g(10,4,0,live:6,queued:0).taskSummary.contains("0 waiting"))
    }

    func testJobLinesInAnOpenLabelSayWhatEachJobIs() {
        var p = InputProgress(total:1,done:0,failed:0,withdrawn:0,job_id:9332)
        p.first_start_ms = 1_000
        let one = Group(label:"emdb:gate",jobs:1,live:1,progress:p,member:true)
        XCTAssertEqual(runLine(one,now:1_000+724_000,cpus:1.2,hold:nil),"Run 9332 · running 12m 04s · 1.2 CPUs")
        let many = Group(label:"emdb:gate",jobs:1,live:1,queued:5,
                         progress:InputProgress(total:9,done:3,failed:0,withdrawn:0,job_id:9334),member:true)
        XCTAssertEqual(runLine(many,now:0,cpus:1.4,hold:nil),"Run 9334 · 3 finished · 1 running · 5 waiting · 1.4 CPUs")
        let held = Group(label:"emdb:disk",jobs:1,queued:90,progress:InputProgress(total:90,done:0,failed:0,withdrawn:0,job_id:1878),member:true)
        XCTAssertEqual(runLine(held,now:0,cpus:nil,hold:"1 at a time (--max-job 1)"),"Run 1878 · 0 finished · 90 waiting · 1 at a time (--max-job 1)")
    }
}

extension TelemetryTests {
    func testFairShareSaysWhoseTurnItIs() throws {
        let json = #"{"total":7000,"done":0,"failed":0,"withdrawn":0,"job_id":3,"share":{"project":"emdb","cpus":70,"weight":1,"share_project":"rig","share_cpus":25,"share_weight":1}}"#
        let p = try JSONDecoder().decode(InputProgress.self,from:Data(json.utf8))
        let g = Group(label:"emdb:inject",jobs:1,queued:6867,holds:["fair share":6867],progress:p)
        let pool = Pool(pid:1,budget:96,balance:0.5,charge:95.5,max_live:200,sample_ms:100,jobs:2,live:128,queued:6888,starts:nil)
        XCTAssertEqual(g.holdWords(pool:pool).first?.text,"Waiting its turn: emdb is using 70.0 of 96 CPUs, rig 25.0. Equal shares, so rig starts next.")
        XCTAssertEqual(g.holdWords(pool:pool).first?.setting,"Equal shares, so rig starts next.")
        XCTAssertEqual(g.waitText,"waiting its turn: rig starts next")
        XCTAssertEqual(g.holdLine(),"waiting its turn (rig next)")
        var heavy = g
        heavy.progress?.share = Share(project:"emdb",cpus:70,weight:3,share_project:"rig",share_cpus:25,share_weight:1)
        XCTAssertEqual(heavy.holdWords(pool:pool).first?.setting,"Shares emdb 3 : rig 1 (--weight), so rig starts next.")
    }
}

extension TelemetryTests {
    func testFeedGapsAreSpansWithNamedTimes() throws {
        let r = try JSONDecoder().decode(WatchFrame.self,from:Data(overview.utf8)).overview()
        var h = History()
        func at(_ seq: Int,_ stamp: Int) -> Reading {
            Reading(stream:"p",seq:seq,stamp:stamp,pool:r.pool,groups:r.groups,system:r.system)
        }
        _ = h.add(at(2,1_000),uptime:0)
        _ = h.add(at(3,1_250),uptime:0.25)
        h.gap()                                  // the feed dropped
        _ = h.add(at(4,61_250),uptime:60.25)
        _ = h.add(at(5,61_500),uptime:60.5)
        _ = h.add(at(6,70_000),uptime:69)        // readings stopped for 8.5 s
        XCTAssertEqual(h.dataGaps.map(\.start),[1_250,61_500])
        XCTAssertEqual(h.dataGaps.map(\.end),[61_250,70_000])
        let label = gapLabel(host:"pup",start:1_250,end:61_250)
        XCTAssertTrue(label.hasPrefix("no data from pup "))
        XCTAssertTrue(label.contains("–"))
        XCTAssertTrue(gapLabel(host:"",start:0,end:1).hasPrefix("no data from this host "))
    }
}

extension TelemetryTests {
    func testTallyCountsTasksOncePerJob() {
        var s = Session()
        s.accept(.hello("p","host",250),uptime:0)
        let job = Completion(id:7,label:"emdb:seeds",total:40,done:37,failed:3,result:"failure",code:1)
        s.accept(.finished(job),uptime:1)
        s.accept(.completions([job]),uptime:2)    // a repeat never counts twice
        s.accept(.finished(Completion(id:8,label:"rig:unit",total:1,done:1,failed:0,result:"success",code:0)),uptime:3)
        XCTAssertEqual(s.tasksFinished,38)
        XCTAssertEqual(s.tasksFailed,3)
    }
}

extension TelemetryTests {
    func testRunningLabelKeepsItsLastMeasuredCPUs() throws {
        let r = try JSONDecoder().decode(WatchFrame.self,from:Data(overview.utf8)).overview()
        var h = History()
        func at(_ seq: Int,_ stamp: Int,_ cpus: Double?) -> Group {
            let g = Group(label:"emdb:inject",jobs:1,live:14,queued:6000,cpus:cpus)
            _ = h.add(Reading(stream:"p",seq:seq,stamp:stamp,pool:r.pool,groups:[g],system:r.system),uptime:Double(stamp)/1000)
            return g
        }
        _ = at(2,1_000,9.6)
        _ = at(3,1_250,9.8)
        // New tasks keep the feed's figure null from here on.
        var g = at(4,4_000,nil)
        for i in 0..<20 { g = at(5+i,4_250+250*i,nil) }
        XCTAssertEqual(h.steadyCPUs(g),9.8)
        XCTAssertTrue(h.cpusEstimated(g))
        // A newer pool sends what the measured tasks use; that wins over an old reading.
        var partial = Group(label:"emdb:inject",jobs:1,live:14,queued:6000,cpus:nil)
        partial.cpus_measured = 12.5
        _ = h.add(Reading(stream:"p",seq:26,stamp:9_250,pool:r.pool,groups:[partial],system:r.system),uptime:9.25)
        XCTAssertEqual(h.steadyCPUs(partial),12.5)
        XCTAssertTrue(h.cpusEstimated(partial))
        let fresh = at(30,9_500,10.0)
        XCTAssertEqual(h.steadyCPUs(fresh),10.0)
        XCTAssertFalse(h.cpusEstimated(fresh))
    }
}

extension TelemetryTests {
    func testTimeScaleSnapsToFivePercentSteps() {
        XCTAssertEqual(ChartTimeScale.snapped(51.1),50)
        XCTAssertEqual(ChartTimeScale.snapped(47.6),50)
        XCTAssertEqual(ChartTimeScale.snapped(46.4),45)
        XCTAssertEqual(ChartTimeScale.snapped(3),ChartTimeScale.range.lowerBound)
        XCTAssertEqual(ChartTimeScale.snapped(99),ChartTimeScale.range.upperBound)
        XCTAssertEqual(ChartTimeScale.snapped(ChartTimeScale.defaultPercent),ChartTimeScale.defaultPercent)
    }

    func testConnectionLineNamesReleaseAndUptime() {
        let now = 1_000_000_000
        XCTAssertEqual(connectionText(stale:false,quiet:0,release:"v0.2.12",started:now - (3*86_400 + 4*3600 + 59)*1000,now:now),
                       "Connected · Ripsaw 0.2.12 · running 3d 4h")
        XCTAssertEqual(connectionText(stale:false,quiet:0,release:nil,started:nil,now:now),"Connected")
        XCTAssertEqual(connectionText(stale:false,quiet:0,release:"v0.2.12",started:now - 45_000,now:now),"Connected · Ripsaw 0.2.12 · running 45s")
        XCTAssertEqual(connectionText(stale:true,quiet:12,release:"v0.2.12",started:0,now:now),"No data for 12s")
        XCTAssertEqual(connectionText(stale:true,quiet:nil,release:nil,started:nil,now:nil),"Waiting for data")
        XCTAssertEqual(uptimeText(2*3600 + 15*60),"2h 15m")
        XCTAssertEqual(uptimeText(3600),"1h")
        XCTAssertEqual(uptimeText(12*60 + 5),"12m")
    }

    func testWatchHelloCarriesReleaseAndStartIntoReadings() {
        var s = Session()
        s.accept(.hello("p","host",250,release:"v0.2.12",started:42),uptime:0)
        let p = Pool(pid:1,budget:10,balance:10,charge:0,max_live:0,sample_ms:100,jobs:0,live:0,queued:0,starts:nil)
        s.accept(.reading(Reading(stream:"p",seq:2,stamp:1000,pool:p,groups:[],system:Metrics())),uptime:1)
        XCTAssertEqual(s.current?.pool.release,"v0.2.12")
        XCTAssertEqual(s.current?.pool.started_ms,42)
    }

    func testHeaderCountsLabelsAndDropsZeros() {
        var p = Pool(pid:1,budget:10,balance:2,charge:8,max_live:0,sample_ms:100,jobs:9,live:7,queued:91,starts:nil)
        p.labels = 4
        XCTAssertEqual(headerText(p,labels:3),"4 jobs · 9 runs · 7 running · 91 waiting")
        let idle = Pool(pid:1,budget:10,balance:10,charge:0,max_live:0,sample_ms:100,jobs:1,live:0,queued:3,starts:nil)
        XCTAssertEqual(headerText(p,labels:3,single:true),"4 jobs · 7 running · 91 waiting")
        XCTAssertEqual(headerText(idle,labels:1),"1 job · 3 waiting")
        let empty = Pool(pid:1,budget:10,balance:10,charge:0,max_live:0,sample_ms:100,jobs:0,live:0,queued:0,starts:nil)
        XCTAssertEqual(headerText(empty,labels:0),"No jobs")
    }
}

extension TelemetryTests {
    /// The height drawn for one moment should barely change as it ages by a
    /// reading. Smoothing that widened quickly just behind Now, and knots
    /// that slid past the readings, made bumps rise and fall as they scrolled.
    func testCPUTrendHoldsAMomentsHeightAsItScrolls() throws {
        let pool = Pool(pid:1,budget:10,balance:0,charge:0,max_live:40,sample_ms:100,jobs:1,live:1,queued:0,starts:nil)
        var history = History()
        var seed: UInt64 = 7
        func noise() -> Double {
            seed = seed &* 6364136223846793005 &+ 1442695040888963407
            return Double(seed >> 33) / Double(1 << 31)
        }
        var frames: [History] = []
        for i in 0...3604 {
            let v = 2 + 6*noise()
            let system = Metrics(host:Host(cpus:10,busy:v,idle:10-v))
            _ = history.add(Reading(stream:"test",seq:i,stamp:i*250,pool:pool,groups:[Group(label:"a",cpus:v/2)],system:system),
                            uptime:Double(i)/4)
            if i >= 3600 { frames.append(history) }
        }
        for percent in [20.0,50.0,80.0] {
            let scale = ChartTimeScale(percent:percent)
            // The curve as heights at absolute times, in milliseconds.
            func curve(_ h: History) -> [(Double,Double)] {
                let latest = Double(h.values.last!.stamp)
                return CPUTrend(history:h,width:760,scale:scale).points
                    .map { (latest - Double($0.age)*1000, $0.host ?? 0) }.sorted { $0.0 < $1.0 }
            }
            func height(_ c: [(Double,Double)], at t: Double) -> Double {
                guard let j = c.firstIndex(where:{ $0.0 >= t }), j > 0 else { return c.first?.1 ?? 0 }
                let (t0,v0) = c[j-1], (t1,v1) = c[j]
                return t1 > t0 ? v0 + (v1-v0)*(t-t0)/(t1-t0) : v1
            }
            var worst = 0.0
            for (low,high) in [(1.5,3.0),(3.0,10.0),(10.0,30.0),(30.0,60.0),(60.0,840.0)] {
                var band = 0.0
                for (old,new) in zip(frames,frames.dropFirst()) {
                    let a = curve(old), b = curve(new)
                    let latest = Double(new.values.last!.stamp)
                    for age in stride(from:low,through:high,by:0.037) {
                        band = max(band,abs(height(a,at:latest-age*1000) - height(b,at:latest-age*1000)))
                    }
                }
                worst = max(worst,band)
            }
            // The earlier blend changed heights by up to 0.3 CPUs per reading.
            XCTAssertLessThan(worst,0.06,"percent \(percent)")
        }
    }

    // Readings share their figures by reference; a copy must still be a copy.
    func testReadingCopiesAreIndependent() {
        let pool = Pool(pid:1,budget:10,balance:0,charge:0,max_live:40,sample_ms:100,jobs:1,live:1,queued:0,starts:nil)
        let a = Reading(stream:"t",seq:1,stamp:1,pool:pool,groups:[Group(label:"a",cpus:1)],system:Metrics())
        var b = a
        b.groups[0].progress = InputProgress(total:4,done:1,failed:0,withdrawn:0,job_id:7)
        b.pool.release = "x"
        b.system.memory_available = 5
        XCTAssertNil(a.groups[0].progress)
        XCTAssertNil(a.pool.release)
        XCTAssertNil(a.system.memory_available)
        var g = b.groups[0]
        g.progress?.name = "n"
        XCTAssertNil(b.groups[0].progress?.name)
        XCTAssertEqual(g.progress?.name,"n")
        b.slim()
        XCTAssertNil(b.groups[0].progress)
        XCTAssertEqual(g.progress?.name,"n")
    }

    func testGroupProgressKeepsItsJSON() throws {
        var g = Group(label:"a",cpus:1)
        func json(_ g: Group) throws -> [String:Any] {
            try XCTUnwrap(JSONSerialization.jsonObject(with:JSONEncoder().encode(g)) as? [String:Any])
        }
        XCTAssertNil(try json(g)["progress"])
        XCTAssertNil(try JSONDecoder().decode(Group.self,from:JSONEncoder().encode(g)).progress)
        g.progress = InputProgress(total:4,done:1,failed:0,withdrawn:0,job_id:7)
        XCTAssertEqual((try json(g)["progress"] as? [String:Any])?["done"] as? Int,1)
        XCTAssertEqual(try JSONDecoder().decode(Group.self,from:JSONEncoder().encode(g)).progress?.job_id,7)
        let null = #"{"label":"a","jobs":1,"live":1,"queued":0,"holds":{},"progress":null}"#
        XCTAssertNil(try JSONDecoder().decode(Group.self,from:Data(null.utf8)).progress)
    }

    // Older readings drop each job's progress and runs. The last minute keeps
    // them for the ETA, and the chart draws the same as from full readings.
    func testHistorySlimsOldReadings() throws {
        let pool = Pool(pid:1,budget:10,balance:0,charge:0,max_live:40,sample_ms:100,jobs:1,live:1,queued:5,starts:nil)
        var history = History()
        var last: Group?
        for i in 0...4000 {
            var p = InputProgress(total:9000,done:i,failed:0,withdrawn:0,job_id:7)
            p.jobs = [InputProgress(total:4,done:1,failed:0,withdrawn:0,job_id:8)]
            var g = Group(label:"a",jobs:1,live:1,queued:5,cpus:Double(i%7))
            g.progress = p
            last = g
            let r = history.add(Reading(stream:"t",seq:i,stamp:1000+i*250,pool:pool,groups:[g],
                                        system:Metrics(host:Host(cpus:10,busy:7,idle:3))),uptime:Double(i)/4)
            XCTAssertNotNil(r.groups[0].progress?.jobs)
        }
        let end = try XCTUnwrap(history.values.last?.stamp)
        XCTAssertGreaterThan(history.values.count,3500)
        for r in history.values {
            let age = end - r.stamp
            if age <= 60_000 { XCTAssertNotNil(r.groups[0].progress?.jobs,"age \(age)") }
            if age > 65_000 { XCTAssertNil(r.groups[0].progress,"age \(age)") }
            XCTAssertEqual(r.groups[0].cpus,Double(r.seq%7))
            XCTAssertEqual(r.pool.queued,5)
            XCTAssertEqual(r.system.host?.busy,7)
        }
        XCTAssertEqual(try XCTUnwrap(history.pace(for:XCTUnwrap(last))).rate,4,accuracy:0.1)
    }
}

extension TelemetryTests {
    private func gate(_ tally: JobTally?, live: Int, queued: Int = 0) -> Group {
        let n = live + queued
        return Group(label:"neo:gate",jobs:n,live:live,queued:queued,
                     progress:InputProgress(total:n,done:0,failed:0,withdrawn:0,job_id:n == 1 ? 7 : nil),tally:tally)
    }

    /// Whatever the row shows with a total, its parts add up to that total.
    func testRowCountsAddUpToTheTotal() {
        func parts(_ g: Group) -> Int {
            let t = g.tasks
            return t.done + t.rest().filter { $0.part != .expected }.reduce(0) { sum, item in
                sum + Int(item.text.split(separator:" ")[0].replacingOccurrences(of:",",with:""))!
            }
        }
        for done in 0...4 { for failed in 0...2 { for cancelled in 0...2 { for live in 0...3 { for queued in 0...3 where live + queued > 0 {
            let used = done + failed + cancelled + live + queued
            for total in [used,used+1,used+2000] {
                let g = gate(JobTally(total:total,done:done,failed:failed,withdrawn:cancelled),live:live,queued:queued)
                XCTAssertEqual(parts(g),total,g.taskSummary)
                XCTAssertEqual(g.tasks.done,done+failed)
                // The bar's green, red and yellow never pass its end.
                let bar = g.tasks.lengths(400,least:5)
                XCTAssertLessThanOrEqual(bar.done + bar.failed + bar.running,400.001,g.taskSummary)
                XCTAssertTrue(failed == 0 ? bar.failed == 0 : bar.failed >= 4.999,g.taskSummary)
                XCTAssertGreaterThanOrEqual(min(bar.done,bar.running),0)
            }
            // One run's own count adds up the same way.
            let own = Group(label:"a:b",jobs:1,live:live,queued:queued,
                            progress:InputProgress(total:used,done:done,failed:failed,withdrawn:cancelled,job_id:3))
            if used > 1 { XCTAssertEqual(parts(own),used,own.taskSummary) }
        }}}}}
    }

    func testJobTotalDrivesTheBarAcrossRuns() {
        var g = gate(JobTally(total:23,done:5,failed:2,withdrawn:0),live:14,queued:2)
        XCTAssertEqual(g.taskSummary,"7 of 23 done (2 failed) · 14 running · 2 waiting")
        XCTAssertEqual(g.tasks.percent,30)
        XCTAssertEqual(g.tasks.rest(without:[.waiting]).map(\.text),["14 running"])
        g = gate(JobTally(total:23,done:7,failed:0,withdrawn:0),live:4)
        XCTAssertEqual(g.taskSummary,"7 of 23 done · 4 running · 12 to come")
        // Past the total it was no total: no bar, and the count says why.
        g = gate(JobTally(total:23,done:25,failed:0,withdrawn:0),live:2)
        XCTAssertEqual(g.taskSummary,"25 done · 23 expected · 2 running")
        XCTAssertNil(g.tasks.percent)
        // No total: the ended runs still count, and nothing is guessed.
        g = gate(JobTally(done:7,failed:0,withdrawn:0),live:21)
        XCTAssertEqual(g.taskSummary,"7 done · 21 running")
        XCTAssertNil(g.tasks.percent)
        XCTAssertEqual(gate(JobTally(done:7,failed:0,withdrawn:0),live:1).taskSummary,"7 done · 1 running")
        // One batch run keeps its own total, whatever ran before it.
        g = Group(label:"a:b",jobs:1,live:1,queued:98,
                  progress:InputProgress(total:100,done:1,failed:0,withdrawn:0,job_id:3),tally:JobTally(done:101,failed:0,withdrawn:0))
        XCTAssertEqual(g.taskSummary,"1 of 100 done · 1 running · 98 waiting")
        // Never 0% with something done, nor 100% with something left.
        XCTAssertEqual(gate(JobTally(total:1000,done:1,failed:0,withdrawn:0),live:1).tasks.percent,1)
        XCTAssertEqual(gate(JobTally(total:1000,done:999,failed:0,withdrawn:0),live:1).tasks.percent,99)
        XCTAssertFalse(JobTally(total:-1,done:0,failed:0,withdrawn:0).valid)
        XCTAssertFalse(JobTally(done:Int.max,failed:0,withdrawn:0).valid)
    }

    func testJobTotalTimingAndFinish() throws {
        let frame = overview.replacingOccurrences(of:#""jobs":1,"running":1,"waiting":0,"cpus":null,"holds":{}"#,
            with:#""jobs":1,"running":1,"waiting":0,"cpus":1,"holds":{},"progress":{"total":1,"done":0,"failed":0,"withdrawn":0,"job_id":7,"first_start_ms":40000},"tally":{"total":10,"done":5,"failed":0,"withdrawn":0,"first_start_ms":1000}"#)
        let r = try JSONDecoder().decode(WatchFrame.self,from:Data(frame.utf8)).overview()
        XCTAssertEqual(r.groups[0].taskSummary,"5 of 10 done · 1 running · 4 to come")
        func session(_ tally: JobTally?) -> Session {
            var s = Session()
            s.accept(.hello("p","host",250),uptime:0)
            var g = r.groups[0]
            g.tally = tally
            s.accept(.reading(Reading(stream:"p",seq:2,stamp:51_000,pool:r.pool,groups:[g],system:r.system)),uptime:1)
            return s
        }
        let end = Completion(id:7,label:r.groups[0].label,total:1,done:1,failed:0,result:"success",code:0)
        // 5 tasks in 50 seconds, 5 more to go. The times are the job's, not the run's.
        var s = session(r.groups[0].tally)
        XCTAssertEqual(s.history.timing(for:s.current!.groups[0]),RowTiming(facts:["50s elapsed"],left:"~50s left"))
        // The run ends, the job does not.
        s.accept(.finished(end),uptime:2)
        XCTAssertTrue(s.finishing.isEmpty)
        s = session(JobTally(total:10,done:9,failed:0,withdrawn:0,first_start_ms:1000))
        s.accept(.finished(end),uptime:2)
        XCTAssertEqual(s.finishing.first?.group.taskSummary,"10 of 10 done")
        XCTAssertEqual(s.finishing.first?.group.tasks.percent,100)
        XCTAssertEqual(s.finishing.first?.elapsed,"50s elapsed")
        s = session(nil)
        s.accept(.finished(end),uptime:2)
        XCTAssertEqual(s.finishing.first?.group.taskSummary,"Finished")
        XCTAssertEqual(s.finishing.first?.elapsed,"11s elapsed")
    }

    func testSeveralRunsSayTheLongestAndAHoldComesFirst() throws {
        let r = try JSONDecoder().decode(WatchFrame.self,from:Data(overview.utf8)).overview()
        func timing(_ g: Group) -> RowTiming? {
            var h = History()
            _ = h.add(Reading(stream:"p",seq:2,stamp:408_000,pool:r.pool,groups:[g],system:r.system),uptime:0)
            return h.timing(for:g)
        }
        var g = gate(nil,live:3)
        g.progress?.oldest_start_ms = 1000
        XCTAssertEqual(timing(g),RowTiming(facts:["longest running 6m 47s"]))
        g = Group(label:"a:b",jobs:1,live:0,queued:5,holds:["cpu":5],
                  progress:InputProgress(total:9,done:4,failed:0,withdrawn:0,job_id:3,first_start_ms:1000))
        XCTAssertEqual(timing(g),RowTiming(facts:["waiting for CPU","6m 47s elapsed"],held:true))
    }
}
