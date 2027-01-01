#if DEBUG
import SwiftUI

// Reads the separately supplied design data only when explicitly requested.
// No live subprocess, local action or remote connection is used for a replay.
extension Monitor {
    func sizePreviewWindow() {
        guard previewing else { return }
        DispatchQueue.main.async {
            guard let window = NSApp.windows.first(where:{ $0.canBecomeMain }) else { return }
            let scene = UserDefaults.standard.integer(forKey:"scene")
            window.setFrameAutosaveName("")
            let width = UserDefaults.standard.double(forKey:"previewWidth")
            window.setFrame(NSRect(x:0,y:0,width:width > 0 ? width : scene == 23 ? 890 : 1240,height:792),display:true)
            window.center()
            window.makeKeyAndOrderFront(nil)
            window.orderFrontRegardless()
            if scene == 35, let tray = self.previewTray {
                tray.orderFrontRegardless()
                window.orderOut(nil)
            }
            DispatchQueue.main.asyncAfter(deadline:.now()+0.15) {
                switch scene {
                case 6,7: self.sheet = .pool
                case 8...10: self.sheet = .submit
                case 22: self.sheet = .settings
                case 24...26: self.sheet = .help
                default: break
                }
            }
        }
    }
    func loadPreview() throws {
        let defaults = UserDefaults.standard
        let dir = URL(fileURLWithPath:defaults.string(forKey:"fixture")!)
        let scene = defaults.integer(forKey:"scene")
        if scene == 36 || scene == 37 { progressExample(scrolling:scene == 37); return }
        if scene == 38 || scene == 39 { overviewExample(trouble:scene == 39); return }
        if (40...42).contains(scene) { siteExample(scene); return }
        if scene == 19 {
            let pool = Pool(pid:6842,budget:12,balance:12,charge:0,max_live:48,sample_ms:100,jobs:0,live:0,queued:0,starts:"0")
            session.accept(.reading(Reading(stream:"idle",seq:2,stamp:1797439308000,pool:pool,groups:[],system:Metrics())),uptime:0)
            return
        }
        if scene == 20 { session.disconnect("No running pool"); return }
        let data = try Data(contentsOf:dir.appendingPathComponent("overview.json"))
        guard let root = try JSONSerialization.jsonObject(with:data) as? [String:Any],
              let labels = root["labels"] as? [[Any]], let samples = root["samples"] as? [[Double]] else {
            throw MonitorError.failure("Invalid overview fixture")
        }
        let locked = [34,35].contains(scene)
        let end = Calendar.current.date(from:DateComponents(year:2026,month:12,day:16,hour:9,minute:41,second:48))!
        session.accept(.hello("preview","This Mac",250),uptime:0)
        if [1,2,3,4,5,13,14,17,23].contains(scene) {
            try activity(dir,scene:scene,end:end)
            return
        }
        let base: [Group] = labels.map { row in
            let jobs = row[3] as! Int, live = row[4] as! Int
            return Group(label:row[0] as! String,jobs:jobs,live:live,queued:jobs-live,cpus:row[5] as? Double,holds:["cpu":jobs-live])
        }
        let timeline = locked ? (0..<100).map { i -> [Double] in
            var sample = samples[i]
            sample[0] = Double(i-99)*0.375
            if i >= 68 { sample[1] = (42+4*sin(Double(i)*3)+cos(Double(i)*1.3)*5)/6 }
            else if i >= 55 { sample[1] = Double(68-i)*5.2/6 }
            if i == 99 { sample[1] = 7.1 }
            return sample
        } : samples
        for (i,v) in timeline.enumerated() {
            let offset = v[0]
            let last = i == timeline.count-1
            let stamp = Int(end.timeIntervalSince1970*1000 + offset*1000)
            let phase = offset + (locked ? (last ? 0 : -0.375) : 12)
            let solo = phase >= -17 && phase < 0.01 && (locked || phase < 0)
                ? Solo(id:8421,label:"demo:bench",state:phase < -12 ? "draining":"active",why:"Compare compiler timings") : nil
            let use = v[1]
            var groups = base
            for j in groups.indices {
                groups[j].cpus = (groups[j].cpus ?? 0) * use / 11.8
                if solo?.exclusive == true {
                    groups[j].jobs = groups[j].queued
                    groups[j].live = 0
                    groups[j].cpus = 0
                    groups[j].holds = ["solo job 8421":groups[j].queued]
                }
            }
            if solo?.exclusive == true { groups.insert(Group(label:"demo:bench",jobs:1,live:1,cpus:use),at:0) }
            let p = Pool(pid:6842,budget:12,balance:12-use,charge:use,max_live:48,sample_ms:100,
                         jobs:groups.reduce(0){ $0+$1.jobs },live:groups.reduce(0){ $0+$1.live },queued:groups.reduce(0){ $0+$1.queued },
                         starts:String(1000 + 43*i),solo:solo)
            let system = Metrics(host:Host(cpus:16,busy:v[2],idle:16-v[2]),alignedCPU:true,memory_state:"normal",
                                 disk_mode:"observe",read_bytes_per_sec:last ? 184e6 : v[3]*300e6,
                                 write_bytes_per_sec:last ? 62e6 : v[4]*144e6,rx_bytes_per_sec:last ? 38e6 : v[5]*90e6,
                                 tx_bytes_per_sec:last ? 4.2e6 : v[6]*43.2e6)
            if locked && i == 68 { session.accept(.solo(solo,stamp-375),uptime:Double(i)/2) }
            var r = Reading(stream:"preview",seq:i+2,stamp:stamp,pool:p,groups:groups,system:system)
            if !locked && !last {
                r.system.read_bytes_per_sec = v[3]*268435456
                r.system.write_bytes_per_sec = v[4]*268435456
                r.system.rx_bytes_per_sec = v[5]*134217728
                r.system.tx_bytes_per_sec = v[6]*134217728
            }
            session.accept(.reading(r),uptime:Double(i)/2)
        }
        if scene == 35 {
            DispatchQueue.main.async {
                let controller = NSHostingController(rootView:Tray(m:self))
                let tray = NSWindow(contentViewController:controller)
                tray.styleMask = [.borderless]
                tray.appearance = NSAppearance(named:self.appearance == "Dark" ? .darkAqua : .aqua)
                tray.setContentSize(controller.view.fittingSize)
                tray.center()
                tray.isReleasedWhenClosed = false
                tray.orderFrontRegardless()
                self.previewTray = tray
            }
        }
        if scene == 32, let r = current {
            if let id = base.first?.id { setOpen(id,true) }
            var jobs: [Job] = []
            for group in base {
                for n in 0..<group.jobs {
                    jobs.append(Job(id:9000+jobs.count,label:group.label,total:1,running:n < group.live ? 1 : 0,
                                    waiting:n < group.live ? 0 : 1,done:0,failed:0,held:n < group.live ? nil:"cpu"))
                }
            }
            attachJobs(jobs,attempts:[],reading:r)
        }
    }

    private func attachJobs(_ jobs:[Job],attempts:[Attempt],reading r:Reading) {
        let details = Status(pid:r.pool.pid,budget:12,max_live:48,sample_ms:100,balance:r.pool.balance,starts:nil,
                             now_ms:r.stamp,host:nil,solo:nil,disk:nil,memory:nil,memory_pressure:nil,automatic:true,
                             budget_automatic:nil,idle:nil,warning:nil,pool_version:nil,accounting:nil,jobs:jobs,tasks:attempts)
        session.detail = Snapshot(reading:r,detail:details,byJob:Dictionary(grouping:attempts,by:\.job))
        if let j = jobs.first { setOpen("label:" + j.label,true) }
    }

    private func activity(_ dir:URL, scene:Int, end:Date) throws {
        struct Fixture: Decodable {
            struct Example: Decodable {
                struct Entry: Decodable {
                    var id,live,q,done,total:Int
                    var name,held:String
                    var cpu:Double
                }
                var jobs:[Entry]
            }
            struct Task: Decodable { var job,n,pid:Int; var age:String; var cpu:Double }
            var example:Example
            var attempts:[Task]
            var chart_keys:[String]
            var latest_minute:[[Double]]
        }
        let f = try JSONDecoder().decode(Fixture.self,from:Data(contentsOf:dir.appendingPathComponent("activity.json")))
        let attempts = f.attempts.map { a in
            Attempt(job:a.job,index:a.n,pid:a.pid,try:1,seconds:Double(a.age.split(separator:":").reduce(0){ $0*60+(Int($1) ?? 0) }),
                    cpus:a.cpu,pending:false,missed_samples:scene == 5 && a.job == 418 ? 3 : nil)
        }
        let jobs = f.example.jobs.map { j in
            Job(id:j.id,label:j.name,total:j.total,running:j.live,waiting:j.q,done:j.done,failed:0,weight:1,
                held:j.held.isEmpty ? nil : scene == 13 ? "disk I/O" : scene == 14 ? "memory pressure" : j.held)
        }
        for (i,values) in f.latest_minute.enumerated() {
            let groups = zip(f.chart_keys,values).map { Group(label:$0.0,cpus:$0.1) }
            let use = values.reduce(0,+)
            let p = Pool(pid:6842,budget:12,balance:12-use,charge:use,max_live:48,sample_ms:100,jobs:7,live:13,queued:26,starts:nil)
            let stamp = Int(1000*end.timeIntervalSince1970) - (f.latest_minute.count-1-i)*60000/(f.latest_minute.count-1)
            let r = Reading(stream:"preview",seq:i+2,stamp:stamp,pool:p,groups:groups,system:Metrics(memory_state:"normal"))
            session.accept(.reading(r),uptime:Double(i))
        }
        if let r = current { attachJobs(jobs,attempts:attempts,reading:r) }
        if scene == 2, let j = jobs.first(where:{ $0.id == 399 }) { setOpen("label:" + j.label,true) }
        if scene == 17 { session.disconnect("Connection lost") }
    }
}
#endif

#if DEBUG
extension Monitor {
    // Deterministic design specimen. Never substitutes data on a live feed.
    private func progressExample(scrolling:Bool) {
        let end = 1_797_419_900_000
        let now = ProcessInfo.processInfo.systemUptime
        var replay = Session()
        let first = scrolling ? -3360 : 0
        replay.accept(.hello("example","Example",250,rates:true),uptime:now-900)
        func append(_ i:Int, to session:inout Session) {
            let age = 240-i
            let stamp = end - age*250
            let t = Double(i)
            let busy = (i > 47 && i < 95) || i > 143
            let wave = 0.71 + 0.17*sin(t/102) + 0.09*cos(t/33)
            let high = scrolling ? (i < 100 ? wave : 0.88 + 0.09*cos(t/12)) : (busy ? 1.0 : 0.58)
            let a = high * (41 + 4*sin(t/11) + 1.5*sin(t/1.8))
            let b = high * (24 + 3*sin(t/5) + sin(t/2))
            let c = i > 102 ? high * (12 + 2*sin(t/8)) : 0
            var groups = [Group]()
            func add(_ label:String,_ id:Int,_ total:Int,_ done:Int,_ live:Int,_ cores:Double,_ duration:Int) {
                let wait = total - done - live
                groups.append(Group(label:label,jobs:1,live:live,queued:wait,cpus:cores,holds:["cpu":wait],
                    progress:InputProgress(total:total,done:done,failed:0,withdrawn:0,job_id:id,first_start_ms:end-duration*1000,started:done+live)))
            }
            if scrolling {
                add("suite:reviews",31,600,310-age/12,40,a,1010)
                add("database",27,844,485-age/8,26,b,970)
            } else {
                add("database",27,844,317-age*3/8,45,a,216)
                add("suite",28,512,366-age/2,26,b,183)
            }
            if i > 102 { add("sync",29,240,64-age/3,14,c,35) }
            let used = a+b+c
            let host = used + 3 + sin(t/3)
            let pool = Pool(pid:1234,budget:96,balance:96-used,charge:used,max_live:96,sample_ms:250,
                            jobs:groups.count,live:groups.map(\.live).reduce(0,+),queued:groups.map(\.queued).reduce(0,+),starts:String(scrolling ? 4000+i/5 : 10+i))
            var system = Metrics(host:Host(cpus:96,busy:host,idle:96-host),memory_state:"normal",disk_mode:"observe")
            system.read_bytes_per_sec = high*(224+60*sin(t/5)+25*cos(t/2))*1e6
            system.write_bytes_per_sec = (80+22*sin(t/3))*1e6
            system.rx_bytes_per_sec = (35+9*cos(t/6)+4*sin(t/3))*1e6
            system.tx_bytes_per_sec = (6+2*sin(t/4))*1e6
            system.disk_load = [2.6+0.3*sin(t/5),2.4,2.1]
            system.disk_stall = [46+6*sin(t/4),38,30]
            system.write_iops = 850+60*sin(t/3)
            system.flush_iops = 60+5*cos(t/3)
            session.accept(.reading(Reading(stream:"example",seq:i-first+2,stamp:stamp,pool:pool,groups:groups,system:system)),uptime:now-Double(age)/4)
        }
        for i in first...240 { append(i,to:&replay) }
        session = replay
        guard scrolling else { return }
        Task { @MainActor [weak self] in
            for i in 241...560 {
                do { try await Task.sleep(for:.milliseconds(250)) } catch { return }
                guard let self else { return }
                append(i,to:&self.session)
            }
        }
    }
}
#endif

#if DEBUG
extension Monitor {
    // Overview popover specimen: scene 38 is three healthy hosts, scene 39 the
    // other card states (offline, paused, exclusive with an OOM kill, connecting).
    fileprivate struct HostSpec {
        var cpus = 10, budget = 10
        var jobsCPU = 0.0, other = 0.0
        var jobs = 0, running = 0, waiting = 0
        var holds: [String:Int] = [:]
        var disk = 200.0, net = 300.0
        var diskState = "normal", diskMode = "observe"
        var load: [Double]? = nil, stall: [Double]? = nil
        var memoryGuard = false, cause: String? = nil
        var solo: Solo? = nil
        var failedFrom = 0, failedTo = 0
        var minutes = 15.0
        var endAgo = 0.0
        /// The CPU trace, by fraction of the 15 minutes (0 oldest, 1 now): (jobs, other).
        var shape: (Double) -> (Double,Double) = { _ in (0,0) }
    }

    fileprivate func hostSession(_ name: String,_ h: HostSpec) -> Session {
        var s = Session()
        let now = Date().timeIntervalSince1970
        let uptime = ProcessInfo.processInfo.systemUptime
        s.accept(.hello(name,name,1000,rates:true),uptime:uptime-900)
        let count = Int(h.minutes*60)
        for i in 0...count {
            let age = h.endAgo + Double(count-i)
            let f = 1 - age/900
            let last = i >= count - 3
            var (jobs,other) = last ? (h.jobsCPU,h.other) : h.shape(f)
            if !last { jobs += 0.12*sin(Double(i)/7); other += 0.1*cos(Double(i)/5) }
            let busy = min(Double(h.cpus),max(0,jobs+other))
            let groups = h.jobs == 0 ? [] : [Group(label:name+":work",jobs:h.jobs,live:h.running,queued:h.waiting,cpus:max(0,jobs),holds:h.holds)]
            let balance = Double(h.budget) - jobs - (busy >= Double(h.cpus) ? other : 0)
            let pool = Pool(pid:4000,budget:h.budget,balance:balance,charge:Double(h.budget)-balance,max_live:h.cpus*4,sample_ms:250,
                            jobs:h.jobs,live:h.running,queued:h.waiting,starts:"0",solo:h.solo,available:balance,host_idle:Double(h.cpus)-busy,
                            failed_total:i < count/2 ? h.failedFrom : h.failedTo)
            let wobble = 1 + 0.25*sin(Double(i)/9)
            var m = Metrics(host:Host(cpus:h.cpus,busy:busy,idle:Double(h.cpus)-busy),alignedCPU:true,memory_state:"normal",
                            memory_guard:h.memoryGuard,memory_cause:h.cause,disk_mode:h.diskMode,disk_state:h.diskState,disk_waiting:0)
            m.read_bytes_per_sec = h.disk*0.7*(last ? 1 : wobble*(f > 0.6 ? 1 : 0.05))
            m.write_bytes_per_sec = h.disk*0.3*(last ? 1 : wobble*(f > 0.6 ? 1 : 0.05))
            m.rx_bytes_per_sec = h.net*0.1*(last ? 1 : wobble)
            m.tx_bytes_per_sec = h.net*0.9*(last ? 1 : wobble)
            m.disk_load = h.load
            m.disk_stall = h.stall
            let stamp = Int((now - age)*1000)
            s.accept(.reading(Reading(stream:name,seq:i+2,stamp:stamp,pool:pool,groups:groups,system:m)),uptime:uptime-age)
        }
        return s
    }

    fileprivate func overviewExample(trouble: Bool) {
        let pop = HostSpec(cpus:10,budget:10,jobsCPU:0,other:7.4,disk:200,net:300) { f in
            (0,6.8 + 0.9*sin(f*11) + (f > 0.62 && f < 0.85 ? 1.2 : 0)) }
        var pup = HostSpec(cpus:22,budget:22,jobsCPU:8.7,other:1.2,jobs:1,running:12,waiting:8232,holds:["job limit":8232],
                           disk:38e6,net:2100,diskState:"pressure",load:[2.7,2.5,2.0],stall:[3,2,2]) { f in
            f < 0.35 ? (0,1.1) : (min(8.7,(f-0.35)*90),1.2) }
        let burst = HostSpec(cpus:96,budget:96,jobsCPU:22,other:2,jobs:11,running:22,waiting:42,holds:["label limit":42],
                             disk:400,net:16000) { f in (21 + 1.5*sin(f*9),2) }
        var hosts: [(SystemTarget,Session?)] = []
        if trouble {
            UserDefaults.standard.register(defaults:["viewing":"pup"])
            var offline = HostSpec(cpus:16,budget:16,jobsCPU:3,other:2,jobs:2,running:3,waiting:0) { f in (3+sin(f*20),2) }
            offline.minutes = 10; offline.endAgo = 240
            var lost = hostSession("build-02",offline)
            lost.disconnect("SSH timed out")
            var paused = Session()
            paused.disconnect("Telemetry paused")
            pup.jobsCPU = 22; pup.other = 1.4; pup.running = 22; pup.waiting = 310; pup.holds = ["solo job 8421":310]
            pup.memoryGuard = true; pup.cause = "out-of-memory kill"; pup.failedFrom = 10; pup.failedTo = 13
            pup.solo = Solo(id:8421,label:"bench:compile",state:"active",why:"Compare compiler timings")
            pup.shape = { f in f < 0.3 ? (8,1.2) : (22,1.4) }
            hosts = [(SystemTarget(name:"pop",alias:""),hostSession("pop",pop)),
                     (SystemTarget(name:"build-02",alias:"build-02"),lost),
                     (SystemTarget(name:"lab",alias:"lab",paused:true),paused),
                     (SystemTarget(name:"pup",alias:"pup"),hostSession("pup",pup)),
                     (SystemTarget(name:"burst",alias:"burst"),nil)]
        } else {
            hosts = [(SystemTarget(name:"pop",alias:""),hostSession("pop",pop)),
                     (SystemTarget(name:"pup",alias:"pup"),hostSession("pup",pup)),
                     (SystemTarget(name:"burst",alias:"burst"),hostSession("burst",burst))]
        }
        previewTargets = hosts.map(\.0)
        for (t,s) in hosts { if let s { previewSessions[t.alias] = s } }
        overviewAtLaunch = true
    }
}
#endif

#if DEBUG
extension Monitor {
    // The website's pictures: scene 40 is a Mac, a Linux builder and a bigger
    // one at work, 41 a solo run on the Mac, 42 the hosts overview. Pick the
    // host with -viewing builder. Every name and number is made up.
    fileprivate struct SiteJob {
        var label: String, run: Int
        var total = 1, done = 0, failed = 0, live = 1, waiting = 0
        var cpus = 0.0
        /// Seconds since its first task started, and a finished task's average.
        var elapsed = 0, average = 0
        /// Runs of one task each, and the job's size from --job-total.
        var runs = 1, declared: Int?
        /// Waiting tasks wait for the run's own --max, which is what runs now.
        var held = "job limit"
        var command: String?
        /// What it used until a solo run stopped it.
        var before: Double?
        /// Its CPU use against `cpus`, by seconds ago.
        var shape: (Double) -> Double = { _ in 1 }
    }

    fileprivate func siteSession(cpus: Int, cores: [CoreClass], other: Double, memory: (total: Double, free: Double, jobs: Double),
                                 jobs: [SiteJob], solo: Solo? = nil, done: Int, failed: Int, linux: Bool) -> (Session,[CPUInterval]) {
        var s = Session(), intervals = [CPUInterval]()
        let now = Int(Date().timeIntervalSince1970*1000), uptime = ProcessInfo.processInfo.systemUptime
        s.accept(.hello("site","site",500,rates:true,detail:true,started:now-277_000_000,memory:true,cores:cores),uptime:uptime-900)
        for i in 0...1800 {
            let age = Double(1800-i)/2, stamp = now - Int(age*1000)
            // The last seconds settle on the numbers the rows give.
            let settle = min(1,age/5)
            func ease(_ v: Double,_ t: Double) -> Double { v*(1 + (t-1)*settle) }
            var groups = [Group](), used = 0.0
            for j in jobs where age < Double(max(1,j.elapsed)) {
                let use = max(0.05,ease(j.cpus,j.shape(age)))
                used += j.live > 0 ? use : 0
                let started = now - j.elapsed*1000
                if let before = j.before, solo != nil, age > Double(jobs[0].elapsed) {
                    let left = min(1,(age - Double(jobs[0].elapsed))/9)
                    groups.append(Group(label:j.label,jobs:j.runs,live:j.waiting,cpus:before*left*j.shape(age)))
                    used += before*left*j.shape(age)
                    continue
                }
                var g = Group(label:j.label,jobs:j.runs,live:j.live,queued:j.waiting,cpus:j.live > 0 ? use : 0,
                              holds:j.waiting > 0 ? [j.held:j.waiting] : [:])
                let finished = max(0,j.done - (j.average > 0 ? Int(age)*max(1,j.live)/j.average : 0))
                var p = InputProgress(total:j.runs > 1 ? j.live + j.waiting : j.total,done:j.runs > 1 ? 0 : finished,
                                      failed:j.runs > 1 ? 0 : j.failed,withdrawn:0,job_id:j.runs > 1 ? nil : j.run)
                p.first_start_ms = started
                p.max = j.held == "job limit" && j.waiting > 0 ? j.live : nil
                p.command = j.command.map { ["sh","-c",$0] }
                if j.average > 0, j.runs == 1 {
                    p.finished_n = finished + j.failed
                    p.finished_wall_ms = (finished + j.failed)*j.average*1000
                    let left = (j.waiting + j.live/2)*j.average*1000/max(1,j.live)
                    (p.eta_lo_ms,p.eta_hi_ms,p.eta_reason) = (left,left,"ok")
                }
                g.progress = p
                g.tally = JobTally(total:j.declared,done:finished,failed:j.failed,withdrawn:0,first_start_ms:started)
                groups.append(g)
            }
            let rest = ease(other,1 + 0.3*sin(age/9) + 0.2*sin(age/2.3))
            let busy = min(Double(cpus),used + rest), idle = Double(cpus) - busy
            var pool = Pool(pid:4000,budget:cpus,balance:Double(cpus)-used,charge:used,max_live:cpus*5,sample_ms:100,
                            jobs:jobs.reduce(0) { $0 + $1.runs },live:jobs.reduce(0) { $0 + $1.live },
                            queued:jobs.reduce(0) { $0 + $1.waiting },starts:String(4000+i),solo:solo,available:idle,host_idle:idle)
            (pool.done_total,pool.failed_total,pool.labels) = (done - Int(age)/6,failed,jobs.count)
            // A solo run waits for the running tasks to end before it starts.
            let soloAge = Double(solo == nil ? 0 : jobs[0].elapsed)
            if let now = pool.solo { pool.solo = age < soloAge ? now : age < soloAge+9 ? Solo(id:now.id,label:now.label,state:"draining",why:now.why) : nil }
            var m = Metrics(host:Host(cpus:cpus,busy:busy,idle:idle),alignedCPU:true,memory_state:"normal",disk_mode:"auto",disk_state:"normal")
            let load = busy/Double(cpus)
            m.read_bytes_per_sec = load*(84 + 40*sin(age/7) + 20*sin(age/1.7))*1e6
            m.write_bytes_per_sec = load*(38 + 15*sin(age/5))*1e6
            let net = Double(cpus)/22
            m.rx_bytes_per_sec = net*(12 + 5*sin(age/11) + 2*sin(age/2))*1e6
            m.tx_bytes_per_sec = net*(3 + sin(age/6))*1e6
            (m.disk_load,m.write_iops) = ([0.6 + 0.2*sin(age/7),0.5,0.4],load*900)
            m.cpu_load = [busy*1.12,busy*1.05,busy*0.94]
            if linux { (m.disk_stall,m.flush_iops) = ([1,1,0],load*40) }
            m.memory_total = memory.total*1_073_741_824
            m.memory_available = (memory.free + 1.5*sin(age/60)*settle)*1_073_741_824
            m.memory_jobs = memory.jobs*1_073_741_824
            s.accept(.reading(Reading(stream:"site",seq:i+2,stamp:stamp,pool:pool,groups:groups,system:m)),uptime:uptime-age)
            // As many CPUs as the host line says are busy. Which ones they
            // are drifts, slower further back, where a column covers more time.
            let pace = 6 + age/12
            let order = (0..<cpus).map { c in sin(age/pace + Double(c*c)*1.7) + 0.7*sin(age/pace/2.6 + Double(c)*2.9) }
            var loads = [Float](repeating:0,count:cpus)
            for (rank,c) in order.indices.sorted(by:{ order[$0] > order[$1] }).enumerated() {
                loads[c] = Float(min(0.98,max(0.03,busy - Double(rank))))
            }
            intervals.append(CPUInterval(start:stamp-500,end:stamp,loads:loads))
        }
        return (s,intervals)
    }

    fileprivate func siteExample(_ scene: Int) {
        let bursts: (Double) -> Double = { 1 + 0.45*sin($0/8) + 0.25*sin($0/3.1) }
        let steady: (Double) -> Double = { 0.92 + 0.1*sin($0/14) + 0.05*sin($0/4) }
        var mac = [
            SiteJob(label:"web:tests",run:214,total:64,done:38,failed:2,live:7,waiting:17,cpus:7.8,elapsed:760,average:121,
                    command:"npm test -- --shard $RIPSAW_INDEX/64",shape:steady),
            SiteJob(label:"agents:review",run:219,done:12,live:5,cpus:2.6,elapsed:395,average:70,runs:5,declared:30,shape:steady),
            SiteJob(label:"api:build",run:226,cpus:4.1,elapsed:scene == 41 ? 81 : 48,command:"make build",shape:bursts),
        ]
        var solo: Solo?
        if scene == 41 {
            solo = Solo(id:231,label:"api:bench",state:"active",why:"Compare parser timings")
            for i in mac.indices {
                (mac[i].waiting,mac[i].live) = (mac[i].waiting + mac[i].live,0)
                (mac[i].held,mac[i].before,mac[i].cpus) = ("solo job 231",mac[i].cpus,0)
            }
            mac.insert(SiteJob(label:"api:bench",run:231,cpus:7.9,elapsed:34,command:"go test -bench Parse ./parser",shape:steady),at:0)
        }
        let linux = [
            SiteJob(label:"db:suite",run:87,total:480,done:301,failed:3,live:11,waiting:165,cpus:10.8,elapsed:1490,average:52,
                    command:"cargo nextest run --partition count:$RIPSAW_INDEX/480",shape:{ 0.85 + 0.2*sin($0/40) + 0.08*sin($0/6) }),
            SiteJob(label:"parser:fuzz",run:91,total:24,done:9,live:4,waiting:11,cpus:3.9,elapsed:610,average:205,
                    command:"cargo fuzz run parse -- -max_total_time=200",shape:steady),
            SiteJob(label:"image:build",run:94,cpus:2.2,elapsed:71,command:"docker build .",shape:bursts),
        ]
        let big = [SiteJob(label:"nightly:replay",run:12,total:900,done:410,live:52,waiting:438,cpus:50.4,elapsed:2400,average:290,shape:steady)]
        let hosts = [
            (SystemTarget(name:"This Mac",alias:""),
             siteSession(cpus:18,cores:[CoreClass(name:"Super",cpus:Array(12...17)),CoreClass(name:"Performance",cpus:Array(0...11))],
                         other:1.4,memory:(64,31.2,9.6),jobs:mac,solo:solo,done:2418,failed:31,linux:false)),
            (SystemTarget(name:"builder",alias:"builder"),
             siteSession(cpus:22,cores:[CoreClass(name:"Performance",cpus:Array(0...11)),CoreClass(name:"Efficiency",cpus:Array(12...19)),
                                        CoreClass(name:"Low-power",cpus:[20,21])],
                         other:0.4,memory:(64,38.5,14.2),jobs:linux,done:18_204,failed:112,linux:true)),
            (SystemTarget(name:"compute",alias:"compute"),
             siteSession(cpus:96,cores:[],other:0.8,memory:(384,291,61),jobs:big,done:96_310,failed:87,linux:true)),
        ]
        previewTargets = hosts.map(\.0)
        UserDefaults.standard.register(defaults:["viewing":""])
        let viewing = UserDefaults.standard.string(forKey:"viewing") ?? ""
        for (target,(session,intervals)) in hosts {
            var session = session
            if target.local, let r = session.current {
                let j = mac[0], ages = [118.0,104,97,81,63,42,15], live = Double(max(1,j.live))
                let tasks = (0..<min(j.live,ages.count)).map { n in
                    Attempt(job:j.run,index:j.done + j.failed + n + 1,pid:5000+n,try:1,seconds:ages[n],
                            cpus:j.cpus/live + [0.2,-0.1,0.1,-0.2,0.15,-0.05,-0.1][n],pending:false,memory_bytes:UInt64(620 + 45*n)*1_048_576)
                }
                var job = Job(id:j.run,label:j.label,total:j.total,running:j.live,waiting:j.waiting,done:j.done,failed:j.failed)
                job.held = j.waiting > 0 ? j.held : nil
                job.max = j.waiting > 0 ? j.live : nil
                job.command = j.command.map { $0.split(separator:" ").map(String.init) }
                job.first_start_ms = r.stamp - j.elapsed*1000
                job.failures = j.failed > 0 ? [Failure(index:19,code:1,error:nil),Failure(index:7,code:1,error:nil)] : nil
                let status = Status(pid:4000,budget:18,max_live:90,sample_ms:100,balance:r.pool.balance,starts:nil,now_ms:r.stamp,host:nil,solo:solo,
                                    disk:nil,memory:nil,memory_pressure:nil,automatic:true,budget_automatic:nil,idle:nil,warning:nil,
                                    pool_version:nil,accounting:nil,jobs:[job],tasks:tasks)
                session.detail = Snapshot(reading:r,detail:status,byJob:[j.run:tasks])
            }
            previewSessions[target.alias] = session
            if target.alias == viewing { previewIntervals = intervals }
        }
        overviewAtLaunch = scene == 42
    }
}
#endif
