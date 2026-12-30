import XCTest
@testable import RipsawCore

/// The v0.5.0 Overview: open rows, run lists, the details popover's facts
/// and the solo interlude.
final class OverviewTests: XCTestCase {
    func testJobRowsStartClosedAndSeveralStayOpen() {
        var rows = OpenRows()
        XCTAssertFalse(rows.isOpen("label:rig:views",host:""))
        rows.toggle("label:rig:views",host:"")
        rows.toggle("label:emdb:disk",host:"")
        XCTAssertTrue(rows.isOpen("label:rig:views",host:""))
        XCTAssertTrue(rows.isOpen("label:emdb:disk",host:""))
        // Each host keeps its own.
        XCTAssertFalse(rows.isOpen("label:rig:views",host:"pup"))
        rows.toggle("label:rig:views",host:"")
        XCTAssertFalse(rows.isOpen("label:rig:views",host:""))
        XCTAssertTrue(rows.isOpen("label:emdb:disk",host:""))
    }

    func testOpenJobsSurviveARelaunchButRunsDoNot() {
        var rows = OpenRows()
        rows.set("label:rig:views",open:true,host:"")
        rows.setRun("job:42",open:true,host:"")
        let again = OpenRows(saved:rows.saved)
        XCTAssertTrue(again.isOpen("label:rig:views",host:""))
        XCTAssertFalse(again.isRunOpen("job:42",host:""))
        XCTAssertTrue(rows.isRunOpen("job:42",host:""))
        XCTAssertEqual(OpenRows(saved:nil),OpenRows())
    }

    func testOptionClickGivesEveryJobTheClickedRowsNewState() {
        var rows = OpenRows()
        let all = ["label:a","label:b","label:c"]
        rows.set("label:b",open:true,host:"")
        // a was closed, so everything opens.
        rows.toggleAll("label:a",visible:all,host:"")
        XCTAssertTrue(all.allSatisfy { rows.isOpen($0,host:"") })
        rows.toggleAll("label:c",visible:all,host:"")
        XCTAssertFalse(all.contains { rows.isOpen($0,host:"") })
        XCTAssertFalse(rows.anyOpen(host:""))
    }

    func testOpenSetIsBounded() {
        var rows = OpenRows()
        for i in 0..<(OpenRows.kept + 10) { rows.set("label:\(i)",open:true,host:"") }
        XCTAssertEqual(rows.saved[""]?.count,OpenRows.kept)
        XCTAssertFalse(rows.isOpen("label:0",host:""))
        XCTAssertTrue(rows.isOpen("label:\(OpenRows.kept + 9)",host:""))
    }

    private func run(_ id: Int, running: Int = 0, waiting: Int = 0, submitted: Int? = nil, started: Int? = nil) -> Group {
        var p = InputProgress(total:running + waiting + 1,done:1,failed:0,withdrawn:0,job_id:id)
        p.submitted_ms = submitted
        p.first_start_ms = started
        return Group(label:"rig:views",jobs:1,live:running,queued:waiting,cpus:nil,progress:p,member:true)
    }

    func testRunsListRunningFirstThenLongestWaiting() {
        let runs = [run(1),
                    run(2,waiting:3,submitted:500),
                    run(3,running:1,started:900),
                    run(4,waiting:1,submitted:100),
                    run(5,running:2,waiting:1,started:300),
                    run(6,waiting:2)]
        let order = RunList.ordered(runs).compactMap { $0.progress?.job_id }
        XCTAssertEqual(order,[5,3,4,2,6,1])
    }

    func testBigJobsShowTwentyRunsThenMore() {
        let runs = (1...57).map { run($0,waiting:1,submitted:$0) }
        let list = RunList(feed:runs)
        XCTAssertEqual(list.shown.count,20)
        XCTAssertEqual(list.shown.first?.progress?.job_id,1)
        XCTAssertEqual(list.more,37)
        XCTAssertEqual(list.next,37)
        XCTAssertEqual(RunList(feed:runs,limit:list.shown.count + list.next).more,0)
        XCTAssertEqual(RunList(feed:(1...500).map { run($0) },limit:20).next,RunList.step)
    }

    func testLocalStatusListsRunsTheFeedLeftOut() {
        // The feed lists 16 and omits 4; local status knows all 20.
        let feed = (1...16).map { run($0,running:1,started:$0) }
        let local = (1...20).map { run($0,waiting:1,submitted:$0) }
        let list = RunList(feed:feed,local:local,omitted:4)
        XCTAssertEqual(list.shown.count,20)
        XCTAssertEqual(list.unlisted,0)
        // The feed's own entries win: run 1 stays running.
        XCTAssertEqual(list.shown.first?.live,1)
        // A remote host can only say how many more there are.
        XCTAssertEqual(RunList(feed:feed,omitted:4).unlisted,4)
    }

    func testRunTimingNamesWaitAndRun() {
        let clock: (Int) -> String = { "t\($0/1000)" }
        XCTAssertEqual(runTiming(submitted:10_000,started:133_000,now:857_000,running:true,clock:clock),
                       "Submitted t10 · waited 2m 03s · running 12m 04s")
        XCTAssertEqual(runTiming(submitted:10_000,started:nil,now:70_000,running:false,clock:clock),
                       "Submitted t10 · waiting 1m 00s")
        XCTAssertNil(runTiming(submitted:nil,started:nil,now:1,running:false))
    }

    let status = #"""
    {"pid":1,"budget":8,"balance":4,"max_live":48,"sample_ms":100,
     "label_limits":{"emdb:disk":2},"project_weights":{"emdb":3},"max_weight":4,"solo_gap_pct":25,
     "jobs":[
      {"id":7,"label":"emdb:disk","weight":3,"requested_weight":60,"total":10,"running":2,"waiting":8,"done":0,"failed":0,
       "max_label":2,"memory_need_bytes":268435456,"memory_need_source":"learned","memory_p90_bytes":214748365,"memory_samples":140},
      {"id":8,"label":"rig:views","weight":4,"requested_weight":9,"total":3,"running":1,"waiting":2,"done":0,"failed":0,
       "memory_need_bytes":1073741824,"memory_need_source":"declared"},
      {"id":9,"label":"rig:unit","weight":1,"total":3,"running":1,"waiting":2,"done":0,"failed":0}],
     "tasks":[
      {"pid":11,"job":7,"index":1,"try":1,"seconds":2,"pending":false,"cpus":1,"memory_bytes":104857600},
      {"pid":12,"job":7,"index":2,"try":1,"seconds":2,"pending":false,"cpus":1,"memory_bytes":104857600}]}
    """#

    func testDetailsNameEachFigureAndItsSource() throws {
        let s = try JSONDecoder().decode(Status.self,from:Data(status.utf8))
        XCTAssertEqual(s.project_weights?["emdb"],3)
        XCTAssertEqual(s.jobs[0].memory_need_source,"learned")
        let tasks = Dictionary(grouping:s.tasks,by:\.job)
        let pool = Pool(pid:1,budget:8,balance:4,charge:4,max_live:48,sample_ms:100,jobs:3,live:4,queued:12,starts:nil)

        var disk = Group(label:"emdb:disk",jobs:1,live:2,queued:8,progress:InputProgress(total:10,done:0,failed:0,withdrawn:0,job_id:7))
        disk.max_label = 2
        disk.progress?.max = 4
        let f = JobFacts(group:disk,runs:[],status:s,tasks:tasks,pool:pool)
        XCTAssertEqual(f.limits.map(\.name),["Job limit","Run limit","Host limit"])
        XCTAssertEqual(f.limits[0],.init(name:"Job limit",value:"up to 2 at a time",source:"standing: ripsaw set --job emdb:disk --max-job 2"))
        XCTAssertEqual(f.limits[1].value,"up to 4 at a time")
        XCTAssertEqual(f.weight,.init(name:"Weight",value:"3 for emdb",source:"standing for emdb: ripsaw set --project emdb --weight 3"))
        XCTAssertEqual(f.memory,.init(name:"Memory need",value:"256 MB per task",source:"learned: p90 205 MB × 1.25 from 140 tasks"))
        XCTAssertEqual(f.memoryInUse?.value,"200 MB")
        XCTAssertNil(f.localOnly)

        let views = JobFacts(group:Group(label:"rig:views",jobs:1,live:1,queued:2),runs:[],status:s,pool:nil)
        XCTAssertEqual(views.weight?.source,"asked 9, capped by --max-weight 4")
        XCTAssertEqual(views.memory?.value,"1.0 GB per task")
        XCTAssertEqual(views.limits,[])
        let unit = JobFacts(group:Group(label:"rig:unit",jobs:1,live:1,queued:2),runs:[],status:s,pool:nil)
        XCTAssertEqual(unit.weight?.source,"its project's run --weight")
        XCTAssertEqual(unit.memory?.value,"none")
    }

    func testRemoteDetailsSayWhatTheFeedLacks() {
        var g = Group(label:"emdb:disk",jobs:2,live:1,queued:3)
        g.max_label = 1
        var a = run(1,running:1), b = run(2,waiting:3)
        a.progress?.max = 2; b.progress?.max = 6
        let f = JobFacts(group:g,runs:[a,b],status:nil,pool:nil)
        XCTAssertEqual(f.limits.map(\.value),["1 at a time","2–6 at a time, by run"])
        XCTAssertEqual(f.limits[0].source,"shared by all its runs (--max-job)")
        XCTAssertNil(f.weight)
        XCTAssertNil(f.memory)
        XCTAssertNotNil(f.localOnly)
    }

    /// A v0.5 feed carries weight, memory need, memory in use, standing job
    /// limits, project weights and each run's directory, so a remote host's
    /// popover and run details show them without local status.
    func testRemoteDetailsReadTheFeedsFacts() throws {
        let frame = #"{"v":1,"seq":2,"type":"overview","pool_id":"p","ts_ms":101,"pid":3,"budget":4,"balance":4,"max_live":4,"sample_ms":100,"starts":0,"host":null,"memory":{"state":"normal"},"memory_pressure":false,"disk":null,"solo":null,"#
            + #""label_limits":{"emdb:disk":2},"project_weights":{"emdb":3},"max_weight":4,"solo_gap_pct":25,"#
            + #""counts":{"jobs":2,"running":2,"waiting":3},"groups":["#
            + #"{"label":"emdb:disk","jobs":1,"running":2,"waiting":3,"cpus":2,"holds":{"label limit":3},"max_label":2,"weight":3,"weight_source":"standing","memory_need_bytes":268435456,"memory_need_source":"learned","memory_p90_bytes":214748365,"memory_samples":140,"memory_bytes":209715200,"memory_tasks":2,"#
            + #""progress":{"total":5,"done":0,"failed":0,"withdrawn":0,"job_id":7,"command":["make","check"],"dir":"/home/x/emdb"}},"#
            + #"{"label":"rig:views","jobs":1,"running":0,"waiting":0,"cpus":0,"holds":{},"weight":4,"requested_weight":60,"weight_source":"capped","progress":{"total":1,"done":0,"failed":0,"withdrawn":0,"job_id":8}}],"#
            + #""omitted":{"groups":0,"jobs":0,"running":0,"waiting":0}}"#
        var f = Framer()
        var reading: Reading?
        try f.append(Data((hello + "\n" + frame + "\n").utf8)) { e in
            if case .reading(let r) = e { reading = r }
        }
        let r = try XCTUnwrap(reading)
        XCTAssertEqual(r.pool.label_limits?["emdb:disk"],2)
        let disk = JobFacts(group:r.groups[0],runs:[],status:nil,pool:r.pool)
        XCTAssertNil(disk.localOnly)
        XCTAssertEqual(disk.limits[0].source,"standing: ripsaw set --job emdb:disk --max-job 2")
        XCTAssertEqual(disk.weight,.init(name:"Weight",value:"3 for emdb",source:"standing for emdb: ripsaw set --project emdb --weight 3"))
        XCTAssertEqual(disk.memory,.init(name:"Memory need",value:"256 MB per task",source:"learned: p90 205 MB × 1.25 from 140 tasks"))
        XCTAssertEqual(disk.memoryInUse,.init(name:"Memory in use",value:"200 MB",source:"across 2 running tasks"))
        let views = JobFacts(group:r.groups[1],runs:[],status:nil,pool:r.pool)
        XCTAssertEqual(views.weight?.source,"asked 60, capped by --max-weight 4")
        XCTAssertEqual(views.memory?.value,"none")
        XCTAssertNil(views.memoryInUse)

        var session = Session()
        session.accept(.reading(r),uptime:0)
        XCTAssertEqual(session.dirs[7],"/home/x/emdb")
        let d = JobDetail(group:r.groups[0],job:nil,tasks:[],sentDir:session.dirs[7])
        XCTAssertEqual(d.dir,"/home/x/emdb")
    }

    /// From v0.5.1 the feed carries every host's per-CPU ticks and, on macOS
    /// too, its disk and network rates: the heatmap and the network panel
    /// read them there, for local and remote hosts alike. Run names arrive
    /// once and stay on the run's row.
    func testHeatmapAndRatesComeFromTheFeed() throws {
        let hello = #"{"v":1,"seq":1,"type":"hello","pool_id":"p","ts_ms":1,"interval_ms":250,"os":"darwin","capabilities":["overview","rates","cpu_ticks","run_name"],"core_classes":[{"name":"Super","physical":1,"logical":1,"cpus":[1]},{"name":"Performance","physical":1,"logical":1,"cpus":[0]}]}"#
        func frame(_ seq: Int, _ ts: Int, _ busy: String, _ idle: String, name: Bool) -> String {
            #"{"v":1,"seq":"# + String(seq) + #","type":"overview","pool_id":"p","ts_ms":"# + String(ts)
                + #","pid":3,"budget":4,"balance":4,"max_live":4,"sample_ms":100,"starts":0,"host":null,"memory":{"state":"normal"},"memory_pressure":false,"disk":null,"solo":null,"#
                + #""rates":{"disk_read_bps":1024,"disk_write_bps":2048,"net_rx_bps":300,"net_tx_bps":400,"disk_load":[0.5,0.25,0.1]},"#
                + #""cpu_ticks":{"stamp":"# + String(ts) + #","busy":"# + busy + #","idle":"# + idle + #"},"#
                + #""counts":{"jobs":1,"running":1,"waiting":0},"groups":[{"label":"rig:unit","jobs":1,"running":1,"waiting":0,"cpus":1,"holds":{},"#
                + #""progress":{"total":1,"done":0,"failed":0,"withdrawn":0,"job_id":9"# + (name ? #","name":"probes 27.057""# : "") + "}}],"
                + #""omitted":{"groups":0,"jobs":0,"running":0,"waiting":0}}"#
        }
        var f = Framer()
        var session = Session()
        var ticks = FeedTicks()
        var intervals: [CPUInterval] = []
        try f.append(Data([hello, frame(2,1000,"[10,20]","[90,80]",name:true), frame(3,1250,"[60,20]","[90,130]",name:false)]
            .joined(separator:"\n").utf8 + [10])) { e in
            session.accept(e,uptime:0)
            if case .reading(let r) = e, let i = ticks.add(r.cpuTicks) { intervals.append(i) }
        }
        XCTAssertTrue(session.supportsTicks)
        XCTAssertTrue(session.supportsRates)
        XCTAssertEqual(CoreRows(session.cores,count:2).cpus,[1,0])
        let i = try XCTUnwrap(intervals.first)
        XCTAssertEqual(intervals.count,1)
        XCTAssertEqual(i.start,1000)
        XCTAssertEqual(i.end,1250)
        XCTAssertEqual(i.loads,[1,0])
        let r = try XCTUnwrap(session.current)
        XCTAssertEqual(r.system.rx_bytes_per_sec,300)
        XCTAssertEqual(r.system.tx_bytes_per_sec,400)
        XCTAssertEqual(r.system.read_bytes_per_sec,1024)
        XCTAssertEqual(r.system.disk_load,[0.5,0.25,0.1])
        XCTAssertEqual(r.groups[0].progress?.name,"probes 27.057")
        XCTAssertEqual(session.names[9],"probes 27.057")

        // An older pool: no capability, no ticks, so the app keeps its own fallback.
        var old = Session()
        old.accept(.hello("q","h",250),uptime:0)
        XCTAssertFalse(old.supportsTicks)
        XCTAssertTrue(old.cores.isEmpty)
        var none = FeedTicks()
        XCTAssertNil(none.add(nil))
        // A pool that never sends ticks: after two seconds, the old sampler.
        for _ in 0..<7 { _ = none.add(nil) }
        XCTAssertTrue(none.absent)
        none.reset()
        XCTAssertFalse(none.absent)
        // An offline CPU reads 0 and 0: a gap, not a load.
        let a = try JSONDecoder().decode(CPUTicks.self, from: Data(#"{"stamp":1000,"busy":[10,0],"idle":[90,0]}"#.utf8))
        let b = try JSONDecoder().decode(CPUTicks.self, from: Data(#"{"stamp":1250,"busy":[20,500],"idle":[100,900]}"#.utf8))
        let gap = try XCTUnwrap(b.interval(since:a))
        XCTAssertEqual(gap.loads[0],0.5)
        XCTAssertTrue(gap.loads[1].isNaN)
    }

    let hello = #"{"v":1,"seq":1,"type":"hello","pool_id":"p","ts_ms":1,"interval_ms":250}"#
    func overview(_ solo: String) -> String {
        #"{"v":1,"seq":2,"type":"overview","pool_id":"p","ts_ms":101,"pid":3,"budget":4,"balance":4,"max_live":4,"sample_ms":100,"starts":0,"host":null,"memory":{"state":"normal"},"memory_pressure":false,"disk":null,"solo":"#
            + solo + #","counts":{"jobs":2,"running":0,"waiting":2},"groups":[{"label":"emdb:bench","jobs":1,"running":0,"waiting":1,"cpus":0,"holds":{"interlude":1}},{"label":"rig:unit","jobs":1,"running":0,"waiting":1,"cpus":0,"holds":{"solo job 5":1}}],"omitted":{"groups":0,"jobs":0,"running":0,"waiting":0}}"#
    }

    /// The pool sends an interlude as phase "waiting" with interlude_ms, which a v0.4.11 app
    /// also reads; a v0.5.0 pool before the review sent phase "interlude". Both read the same.
    func testInterludeFramesAreRead() throws {
        for solo in [#"{"id":5,"label":"emdb:bench","state":"waiting","interlude_ms":134000}"#,
                     #"{"id":5,"label":"emdb:bench","state":"interlude","interlude_ms":134000}"#] {
            try checkInterlude(solo)
        }
        var f = Framer()
        var reading: Reading?
        try f.append(Data((hello + "\n" + overview(#"{"id":5,"label":"emdb:bench","state":"waiting","ordinary_turns":2}"#) + "\n").utf8)) { e in
            if case .reading(let r) = e { reading = r }
        }
        XCTAssertEqual(try XCTUnwrap(reading).pool.solo?.state,"waiting")
        let status = try JSONDecoder().decode(Solo.self, from: Data(#"{"id":5,"label":"x:y","state":"waiting","interlude_ms":2000}"#.utf8))
        XCTAssertEqual(status.state,"interlude")
        XCTAssertEqual(status.interludeLeft,"2s left")
    }

    func checkInterlude(_ solo: String) throws {
        var f = Framer()
        var reading: Reading?
        try f.append(Data((hello + "\n" + overview(solo) + "\n").utf8)) { e in
            if case .reading(let r) = e { reading = r }
        }
        let r = try XCTUnwrap(reading)
        XCTAssertEqual(r.pool.solo?.state,"interlude")
        XCTAssertEqual(r.pool.solo?.interludeLeft,"2m 14s left")
        var h = History()
        _ = h.add(r,uptime:0)
        XCTAssertEqual(h.blocker(for:r.groups[0],host:"pup"),
                       "It waits for the interlude (2m 14s left) so other work can run, then wants pup to itself.")
        XCTAssertEqual(h.blocker(for:r.groups[1],host:"pup"),
                       "Blocked: emdb:bench (run 5) waits for the interlude (2m 14s left) so other work can run, then wants pup to itself.")
        XCTAssertTrue(r.groups[0].holdWords(pool:r.pool)[0].why.contains("interlude (2m 14s left)"))
        let facts = JobFacts(group:r.groups[0],runs:[],status:nil,pool:r.pool)
        XCTAssertEqual(facts.solo?.value,"Run 5 waits for the interlude (2m 14s left) so other work can run")

        var bad = Framer()
        XCTAssertThrowsError(try bad.append(Data((hello + "\n" + overview(#"{"id":5,"label":"emdb:bench","state":"bogus"}"#) + "\n").utf8)) { _ in })
    }

    func testSoloHoldsReadEitherName() {
        XCTAssertEqual(soloHoldRun("solo job 12"),"12")
        XCTAssertEqual(soloHoldRun("solo run 12"),"12")
        XCTAssertNil(soloHoldRun("cpu"))
        XCTAssertEqual(waitWords("solo run 12"),"blocked by solo run 12")
    }
}
