import XCTest
@testable import RipsawCore

final class FleetTests: XCTestCase {
    let end = 1_800_000_000_000

    func reading(_ stamp: Int, cpus: Int = 10, busy: Double = 4, jobs: Double? = 1, queued: Int = 0,
                 holds: [String:Int] = [:], failed: Int? = nil, system: (inout Metrics) -> Void = { _ in }) -> Reading {
        // nil: a running task too new to measure.
        let groups = [Group(label:"a",jobs:1,live:1,queued:queued,cpus:jobs,holds:holds)]
        let balance = Double(cpus) - (jobs ?? 0)
        let pool = Pool(pid:1,budget:cpus,balance:balance,charge:jobs ?? 0,max_live:40,sample_ms:250,jobs:groups.count,
                        live:groups.count,queued:queued,starts:"0",available:balance,host_idle:Double(cpus)-busy,failed_total:failed)
        var m = Metrics(host:Host(cpus:cpus,busy:busy,idle:Double(cpus)-busy),memory_state:"normal")
        system(&m)
        return Reading(stream:"s",seq:stamp,stamp:stamp,pool:pool,groups:groups,system:m)
    }

    func session(_ readings: [Reading]) -> Session {
        var s = Session()
        s.accept(.hello("s","h",250),uptime:0)
        for (i,r) in readings.enumerated() { s.accept(.reading(r),uptime:Double(i)) }
        return s
    }

    func testFormats() {
        XCTAssertEqual(compactCount(0),"0")
        XCTAssertEqual(compactCount(8232),8232.formatted())
        XCTAssertEqual(compactCount(99_999),99_999.formatted())
        XCTAssertEqual(compactCount(142_400),"142K")
        XCTAssertEqual(compactCount(1_234_567),"1.2M")
        XCTAssertEqual(compactCount(42_000_000),"42M")
        XCTAssertEqual(ago(2),"just now")
        XCTAssertEqual(ago(40),"40s ago")
        XCTAssertEqual(ago(250),"4 min ago")
        XCTAssertEqual(ago(7200),"2 h ago")
        XCTAssertEqual(balance(2.6),"+2.6")
        XCTAssertEqual(balance(0.97),"<1")
        XCTAssertEqual(balance(-1.4),"−1.4")
        XCTAssertEqual(bytes(612),"612 B/s")
        XCTAssertEqual(bytes(38e6),"38 MB/s")
    }

    func testDiskChipFollowsServer() {
        var m = Metrics()
        XCTAssertEqual(HostChip.disk(m),HostChip(text:"Disk —",tone:.quiet))
        m.disk_state = "warming"
        XCTAssertEqual(HostChip.disk(m).tone,.quiet)
        m.disk_state = "idle"
        XCTAssertEqual(HostChip.disk(m),HostChip(text:"Disk ok",tone:.calm))
        // Load and stall alone never turn the chip amber: only the server's state does.
        m.disk_state = "normal"; m.disk_load = [9,9,9]; m.disk_stall = [40,40,40]
        XCTAssertEqual(HostChip.disk(m).text,"Disk ok")
        m.disk_state = "pressure"
        XCTAssertEqual(HostChip.disk(m),HostChip(text:"Disk busy",tone:.warn))
        m.disk_mode = "auto"; m.disk_waiting = 14
        XCTAssertEqual(HostChip.disk(m).text,"Disk busy · 14 wait")
    }

    func testMemoryChip() {
        var m = Metrics(memory_state:"normal")
        XCTAssertEqual(HostChip.memory(m),HostChip(text:"Memory ok",tone:.calm))
        for state in ["warning","high","critical"] {
            m.memory_state = state
            XCTAssertEqual(HostChip.memory(m),HostChip(text:"Memory tight",tone:.warn))
        }
        m.memory_guard = true
        XCTAssertEqual(HostChip.memory(m),HostChip(text:"Memory · work held",tone:.bad))
        m.memory_cause = "out-of-memory kill"
        XCTAssertEqual(HostChip.memory(m),HostChip(text:"Out of memory",tone:.bad))
        XCTAssertEqual(HostChip.memory(Metrics()).tone,.quiet)
        XCTAssertNil(HostChip.failures(0))
        XCTAssertEqual(HostChip.failures(3)?.text,"3 failed in 15 min")
    }

    func testHoldLine() {
        let r = reading(end,queued:8232,holds:["job limit":8000,"cpu":232])
        XCTAssertEqual(HoldLine.make(r,free:12.1),HoldLine(text:"Waiting: run limit reached",severe:false))
        // No free CPU: the wait explains itself.
        XCTAssertNil(HoldLine.make(r,free:0.4))
        XCTAssertNil(HoldLine.make(reading(end),free:5))
        let unknown = reading(end,queued:5,holds:["unreported":4,"label limit":1])
        XCTAssertEqual(HoldLine.make(unknown,free:3)?.text,"Waiting: job limit reached")
        let guarded = reading(end,queued:3,holds:["memory pressure":3]) { $0.memory_guard = true; $0.memory_cause = "out-of-memory kill" }
        XCTAssertEqual(HoldLine.make(guarded,free:-1.4),HoldLine(text:"Work held: out-of-memory kill",severe:true))
    }

    func testLayout() {
        XCTAssertEqual((1...7).map(FleetLayout.columns),[1,2,3,2,3,3,3])
        XCTAssertEqual(FleetLayout.width(1),268)
        XCTAssertEqual(FleetLayout.width(2),516)
        XCTAssertEqual(FleetLayout.width(3),764)
        XCTAssertEqual(FleetLayout.width(4),516)
        XCTAssertEqual(FleetLayout.width(5),764)
        XCTAssertEqual(FleetLayout.rows(4),[[0,1],[2,3]])
        XCTAssertEqual(FleetLayout.rows(5),[[0,1,2],[3,4]])
        XCTAssertEqual(FleetLayout.rows(9),[[0,1,2],[3,4,5]])
        XCTAssertEqual(FleetLayout.hidden(5),0)
        XCTAssertEqual(FleetLayout.hidden(9),3)
    }

    func testSparkLinearTimeAndGaps() {
        // Ten minutes of readings, a three-minute gap, then two minutes up to now.
        var values = stride(from:900,to:300,by:-1).map { reading(end - $0*1000,busy:4,jobs:1) }
        values += stride(from:120,through:0,by:-1).map { reading(end - $0*1000,busy:6,jobs:2) }
        let s = session(values)
        let spark = Spark.cpu(s.history,end:end,buckets:90)
        XCTAssertEqual(spark.runs.count,2)
        XCTAssertEqual(spark.last?.x ?? 0,1,accuracy:0.01)
        XCTAssertEqual(spark.last?.a ?? 0,2,accuracy:0.01)
        XCTAssertEqual(spark.last?.b ?? 0,4,accuracy:0.01)
        XCTAssertEqual(spark.runs[0].first?.x ?? 1,0,accuracy:0.01)
        XCTAssertEqual(spark.peak,6,accuracy:0.01)
        // A host connected two minutes ago fills only the right side.
        let short = Spark.cpu(session(Array(values.suffix(121))).history,end:end,buckets:90)
        XCTAssertEqual(short.runs.count,1)
        XCTAssertGreaterThan(short.runs[0].first?.x ?? 0,0.85)
    }

    func testSparkKeepsJobsThroughUnmeasuredReadings() {
        let values = [reading(end-2000,busy:5,jobs:3),reading(end-1000,busy:5,jobs:nil),reading(end,busy:5,jobs:nil)]
        let spark = Spark.make(values,end:end,buckets:900) { _ in nil }
        XCTAssertTrue(spark.isEmpty)
        let cpu = Spark.cpu(session(values).history,end:end,buckets:900)
        XCTAssertEqual(cpu.last?.a,3)
        XCTAssertEqual(cpu.last?.b,2)
    }

    func testCardPhases() {
        let now = Date(timeIntervalSince1970:Double(end)/1000)
        let target = SystemTarget(name:"pup",alias:"pup")
        XCTAssertEqual(HostCard(target,session:Session(),viewing:false,now:now).phase,.connecting)
        var paused = target; paused.paused = true
        XCTAssertEqual(HostCard(paused,session:Session(),viewing:false,now:now).phase,.paused)

        var s = session([reading(end-1000),reading(end)])
        let live = HostCard(target,session:s,viewing:true,now:now)
        XCTAssertEqual(live.phase,.live)
        XCTAssertEqual(live.cpuText,"10 CPUs")
        XCTAssertEqual(live.free ?? 0,6,accuracy:0.001)
        XCTAssertEqual(live.chips.map(\.text),["Disk —","Memory ok"])

        s.disconnect("Timed out")
        let stale = HostCard(target,session:s,viewing:false,now:now.addingTimeInterval(40))
        XCTAssertEqual(stale.phase,.stale(seconds:40))
        XCTAssertNotNil(stale.free)

        let lost = HostCard(target,session:s,viewing:false,now:now.addingTimeInterval(240))
        XCTAssertEqual(lost.phase,.offline(reason:"Timed out",seen:240))
        // No stale numbers that look live.
        XCTAssertNil(lost.free)
        XCTAssertTrue(lost.chips.isEmpty)
        XCTAssertFalse(lost.cpuSpark.isEmpty)
        XCTAssertLessThan(lost.cpuSpark.last?.x ?? 1,0.8)

        var never = Session()
        never.disconnect("Host key verification failed")
        XCTAssertEqual(HostCard(target,session:never,viewing:false,now:now).phase,.offline(reason:"Host key verification failed",seen:nil))

        // No pool is the normal idle state, not an outage, with or without
        // earlier readings, and shows no stale figures.
        var none = Session()
        none.disconnect("No running pool")
        XCTAssertEqual(HostCard(target,session:none,viewing:false,now:now).phase,.idle)
        s.disconnect("No running pool")
        let idle = HostCard(target,session:s,viewing:false,now:now.addingTimeInterval(5))
        XCTAssertEqual(idle.phase,.idle)
        XCTAssertNil(idle.free)
        XCTAssertTrue(idle.accessibility.contains("idle"))
    }

    func testCardFiguresAndFailures() {
        let now = Date(timeIntervalSince1970:Double(end)/1000)
        // pup from the design: 22 CPUs, Jobs 8.7, Other 1.2, Idle 12.1, failures rising inside the window.
        let rows = (0...8).map { i in
            reading(end - (8-i)*1000,cpus:22,busy:9.9,jobs:8.7,queued:8232,holds:["job limit":8232],failed:i < 4 ? 7 : 10) {
                $0.disk_state = "pressure"; $0.read_bytes_per_sec = 30e6; $0.write_bytes_per_sec = 8e6
            }
        }
        let card = HostCard(SystemTarget(name:"pup",alias:"pup"),session:session(rows),viewing:true,now:now)
        XCTAssertEqual(card.free ?? 0,12.1,accuracy:0.001)
        XCTAssertEqual(card.cpu?.jobs,8.7)
        XCTAssertEqual(card.cpu?.idle,12.1)
        XCTAssertEqual(card.cpu?.other ?? 0,1.2,accuracy:0.001)
        XCTAssertEqual(card.cpu?.busy ?? 0,0.45,accuracy:0.001)
        XCTAssertEqual(card.disk ?? 0,38e6,accuracy:1)
        XCTAssertNil(card.network)
        XCTAssertEqual(card.hold?.text,"Waiting: run limit reached")
        XCTAssertEqual(card.chips.map(\.text),["Disk busy","Memory ok","3 failed in 15 min"])
        XCTAssertEqual(card.freeTone,.calm)
        XCTAssertTrue(card.accessibility.hasPrefix("pup, 22 CPUs, 12.1 free, 45 percent busy, 1 job"))
        XCTAssertTrue(card.detail.contains("Jobs 8.7 · Other 1.2 · Idle 12.1 CPUs"))

        let total = FleetTotal([card,HostCard(SystemTarget(name:"x",alias:"x"),session:Session(),viewing:false,now:now)])
        XCTAssertEqual(total.cpus,22)
        XCTAssertEqual(total.free ?? 0,12.1,accuracy:0.001)

        // A since-start total that never moves shows no chip.
        let steady = (0...3).map { reading(end - (3-$0)*1000,failed:50) }
        XCTAssertEqual(HostCard.recentFailures(session(steady).history),0)
    }

    func testBudgetBelowCPUs() {
        var r = reading(end,cpus:96,busy:24,jobs:22)
        r.pool = Pool(pid:1,budget:64,balance:42,charge:22,max_live:40,sample_ms:250,jobs:1,live:1,queued:0,starts:"0")
        let card = HostCard(SystemTarget(name:"burst",alias:"burst"),session:session([r]),viewing:false,
                            now:Date(timeIntervalSince1970:Double(end)/1000))
        XCTAssertEqual(card.cpuText,"96 CPUs · 64 budget")
    }

    /// dude, 2026-12-21: dozens of one-task runs, one always too new to
    /// measure, and 59 more in the overflow row. Every group still counts.
    func testJobsCountPendingAndOverflowGroups() throws {
        let frame = #"{"v":1,"seq":2,"type":"overview","pool_id":"p","ts_ms":\#(end),"pid":3,"budget":18,"balance":2,"max_live":90,"sample_ms":100,"starts":9,"host":{"cpus":18,"busy":15.6,"idle":2.4},"memory":{"state":"normal"},"memory_pressure":false,"solo":null,"counts":{"jobs":62,"running":62,"waiting":0},"groups":[{"label":"a","jobs":1,"running":1,"waiting":0,"cpus":0.5,"holds":{}},{"label":"b","jobs":1,"running":1,"waiting":0,"cpus":null,"cpus_measured":0.3,"holds":{}},{"label":"c","jobs":1,"running":1,"waiting":0,"cpus":null,"holds":{}}],"omitted":{"groups":59,"jobs":59,"running":59,"waiting":0,"cpus_measured":11}}"#
        let r = try JSONDecoder().decode(WatchFrame.self,from:Data(frame.utf8)).overview()
        let more = try XCTUnwrap(r.groups.last)
        XCTAssertEqual(more.other,true)
        XCTAssertNil(more.cpus)
        XCTAssertEqual(more.cpus_measured,11)
        XCTAssertNil(r.used)
        XCTAssertEqual(r.usedAtLeast,11.8,accuracy:1e-9)

        let now = try XCTUnwrap(CPUNow.make(session([r]).history,r))
        XCTAssertEqual(now.jobs ?? 0,11.8,accuracy:1e-9)
        XCTAssertTrue(now.estimated)
        XCTAssertEqual(now.idle,2.4,accuracy:1e-9)
        XCTAssertEqual(now.other,3.8,accuracy:1e-9)
        XCTAssertEqual((now.jobs ?? 0) + now.other + now.idle,18,accuracy:1e-9)
        let card = HostCard(SystemTarget(name:"dude",alias:"dude"),session:session([r]),viewing:true,
                            now:Date(timeIntervalSince1970:Double(end)/1000))
        XCTAssertTrue(card.detail.contains("Jobs ~11.8 · Other 3.8 · Idle 2.4 CPUs"),card.detail)

        // A lower bound never takes more than the host's busy CPUs.
        var over = r
        over.groups[3].cpus_measured = 40
        let capped = try XCTUnwrap(CPUNow.make(session([over]).history,over))
        XCTAssertEqual(capped.jobs ?? 0,15.6,accuracy:1e-9)
        XCTAssertEqual(capped.other,0)

        // The tray and chart tooltip read one reading by the same rule.
        let one = CPUNow.jobs(over)
        XCTAssertEqual(one.cpus,15.6,accuracy:1e-9)
        XCTAssertTrue(one.estimated)
        XCTAssertEqual(jobsCPUText(one.cpus,estimated:one.estimated),"~15.6")
        XCTAssertEqual(jobsCPUText(2,estimated:false),"2.0")
        XCTAssertEqual(jobsCPUText(nil,estimated:true),"—")

        // Bands: measured parts stack; a group with nothing measured has no band.
        var banded = r
        for (i,band) in [0,1,2,6].enumerated() { banded.groups[i].band = band }
        XCTAssertEqual(banded.cpuBand(1)?.lowerBound,0.5)
        XCTAssertEqual(banded.cpuBand(1)?.upperBound ?? 0,0.8,accuracy:1e-9)
        XCTAssertNil(banded.cpuBand(2))
        XCTAssertEqual(banded.cpuBand(6)?.upperBound ?? 0,11.8,accuracy:1e-9)

        // Once every task is measured, Jobs is exact again.
        var full = r
        for i in full.groups.indices { full.groups[i].cpus = full.groups[i].cpus_measured ?? 0.5 }
        let exact = try XCTUnwrap(CPUNow.make(session([full]).history,full))
        XCTAssertFalse(exact.estimated)
        XCTAssertEqual(exact.jobs ?? 0,12.3,accuracy:1e-9)
    }

    /// An older pool sends no overflow CPUs: the row adds nothing, as before.
    func testOverflowFromOlderPool() throws {
        let frame = #"{"v":1,"seq":2,"type":"overview","pool_id":"p","ts_ms":1,"pid":3,"budget":4,"balance":3,"max_live":20,"sample_ms":100,"starts":1,"solo":null,"counts":{"jobs":2,"running":2,"waiting":0},"groups":[{"label":"a","jobs":1,"running":1,"waiting":0,"cpus":1,"holds":{}}],"omitted":{"groups":1,"jobs":1,"running":1,"waiting":0}}"#
        let r = try JSONDecoder().decode(WatchFrame.self,from:Data(frame.utf8)).overview()
        XCTAssertNil(r.used)
        XCTAssertEqual(r.usedAtLeast,1)
    }

    /// The local overflow row adds its groups' measured parts.
    func testCombineKeepsMeasuredParts() {
        var more = Group(label:"More jobs",other:true)
        more.combine(Group(label:"x",jobs:1,live:1,cpus:1))
        var partial = Group(label:"y",jobs:1,live:2,cpus:nil)
        partial.cpus_measured = 0.5
        more.combine(partial)
        more.combine(Group(label:"z",jobs:1,live:1,cpus:nil))
        XCTAssertNil(more.cpus)
        XCTAssertEqual(more.cpus_measured,1.5)
        more.combine(Group(label:"w",jobs:1,live:1,cpus:2))
        XCTAssertEqual(more.cpus_measured,3.5)
    }

    /// v0.5.2 feeds send the host's memory: Jobs + Other + Free = physical.
    func testMemorySplitFromFeed() throws {
        let gib = 1 << 30
        let frame = #"{"v":1,"seq":2,"type":"overview","pool_id":"p","ts_ms":\#(end),"pid":3,"budget":4,"balance":4,"max_live":20,"sample_ms":100,"starts":1,"solo":null,"memory":{"state":"normal"},"counts":{"jobs":0,"running":0,"waiting":0},"groups":[],"omitted":{"groups":0,"jobs":0,"running":0,"waiting":0},"host_memory":{"total_bytes":\#(64*gib),"available_bytes":\#(41*gib),"jobs_bytes":\#(9*gib),"reserved_bytes":\#(4*gib)}}"#
        let r = try JSONDecoder().decode(WatchFrame.self,from:Data(frame.utf8)).overview()
        XCTAssertEqual(r.system.memory_total,Double(64*gib))
        XCTAssertEqual(r.system.memory_state,"normal")
        let m = try XCTUnwrap(MemoryNow.make(session([r]).history,r))
        XCTAssertEqual(m.free,Double(41*gib))
        XCTAssertEqual(m.jobs,Double(9*gib))
        XCTAssertEqual(m.other,Double(14*gib))
        XCTAssertEqual(m.reserved,Double(4*gib))
        XCTAssertEqual(m.jobs + m.other + m.free,m.total)
        XCTAssertEqual(sizeText(UInt64(m.free)),"41.0 GB")
        XCTAssertEqual([438,999,1023,1536].map { sizeText($0<<20) },["438 MB","999 MB","1.0 GB","1.5 GB"])

        // Tasks' shared pages can sum past what is in use: Jobs takes at most that.
        var big = r
        big.system.memory_jobs = Double(60*gib)
        let capped = try XCTUnwrap(MemoryNow.make(session([big]).history,big))
        XCTAssertEqual(capped.jobs,Double(23*gib))
        XCTAssertEqual(capped.other,0)

        // An older pool sends none: no split, the status line stays.
        let old = frame.replacingOccurrences(of:#","host_memory":{"total_bytes":\#(64*gib),"available_bytes":\#(41*gib),"jobs_bytes":\#(9*gib),"reserved_bytes":\#(4*gib)}"#,with:"")
        let o = try JSONDecoder().decode(WatchFrame.self,from:Data(old.utf8)).overview()
        XCTAssertNil(o.system.memory_total)
        XCTAssertNil(MemoryNow.make(session([o]).history,o))

        // A partial block: missing jobs and set-aside are unavailable, not a
        // failed frame; missing available means no split.
        let partial = old.replacingOccurrences(of:#""groups":[],"#,with:#""groups":[],"host_memory":{"total_bytes":\#(64*gib),"available_bytes":\#(41*gib)},"#)
        let p = try JSONDecoder().decode(WatchFrame.self,from:Data(partial.utf8)).overview()
        XCTAssertNil(p.system.memory_jobs)
        let pm = try XCTUnwrap(MemoryNow.make(session([p]).history,p))
        XCTAssertFalse(pm.jobsKnown)
        XCTAssertEqual(pm.jobs,0)
        XCTAssertEqual(pm.other,Double(23*gib))
        XCTAssertEqual(pm.reserved,0)
        let noFree = old.replacingOccurrences(of:#""groups":[],"#,with:#""groups":[],"host_memory":{"total_bytes":\#(64*gib)},"#)
        let n = try JSONDecoder().decode(WatchFrame.self,from:Data(noFree.utf8)).overview()
        XCTAssertNil(MemoryNow.make(session([n]).history,n))

        // Set aside past free memory stays whole and shows as a shortfall.
        var tight = r
        tight.system.memory_reserved = Double(50*gib)
        let t = try XCTUnwrap(MemoryNow.make(session([tight]).history,tight))
        XCTAssertEqual(t.reserved,Double(50*gib))
        XCTAssertEqual(t.short,Double(9*gib))
        XCTAssertEqual(m.short,0)
    }

    /// v0.5.3 feeds name the run at the front of the memory queue and any
    /// filesystem below the warning level; older feeds send neither.
    func testMemoryTurnAndLowDiskFromFeed() throws {
        let gib = 1 << 30
        let base = #"{"v":1,"seq":2,"type":"overview","pool_id":"p","ts_ms":\#(end),"pid":3,"budget":4,"balance":4,"max_live":20,"sample_ms":100,"starts":1,"solo":null,"memory":{"state":"normal"},"counts":{"jobs":0,"running":0,"waiting":0},"groups":[],"omitted":{"groups":0,"jobs":0,"running":0,"waiting":0}"#
        let frame = base + #","memory_turn":{"run":812,"label":"emdb:soak","name":"soak","need_bytes":\#(3*gib),"source":"pinned","fits_bytes":\#(gib)},"disk_low":[{"mount":"/System/Volumes/Data","free_bytes":\#(3*gib),"threshold_bytes":\#(15*gib)}]}"#
        let r = try JSONDecoder().decode(WatchFrame.self,from:Data(frame.utf8)).overview()
        XCTAssertEqual(r.system.memory_turn?.text,"Waiting: emdb:soak needs 3.0 GB (pinned)")
        XCTAssertEqual(r.system.memory_turn?.fits_bytes,UInt64(gib))
        XCTAssertEqual(r.system.disk_low?.map(\.text),["Low disk: /System/Volumes/Data has 3.0 GB free"])
        let held = base + #","memory_turn":{"run":9,"label":"a:b","need_bytes":\#(gib),"source":"declared","held":"disk space"}}"#
        let h = try JSONDecoder().decode(WatchFrame.self,from:Data(held.utf8)).overview()
        XCTAssertEqual(h.system.memory_turn?.text,"Waiting: a:b needs 1.0 GB (declared) · itself waits for disk space")
        let old = try JSONDecoder().decode(WatchFrame.self,from:Data((base + "}").utf8)).overview()
        XCTAssertNil(old.system.memory_turn)
        XCTAssertNil(old.system.disk_low)
    }

    /// Free memory is smoothed like the other panel figures.
    func testMemorySmoothing() {
        let gib = Double(1 << 30)
        let rows = (0...4).map { i -> Reading in
            var r = reading(end - (4-i)*500)
            r.system.memory_total = 16*gib
            r.system.memory_available = (i % 2 == 0 ? 6 : 8)*gib
            r.system.memory_jobs = 2*gib
            return r
        }
        let m = MemoryNow.make(session(rows).history,rows.last!)!
        XCTAssertGreaterThan(m.free,6*gib)
        XCTAssertLessThan(m.free,8*gib)
        XCTAssertEqual(m.jobs + m.other + m.free,16*gib,accuracy:1)
    }
}
