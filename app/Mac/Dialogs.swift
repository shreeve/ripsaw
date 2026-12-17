import SwiftUI
import AppKit

struct SheetContent: View {
    @Bindable var m: Monitor
    let sheet: Sheet
    var body: some View {
        VStack(alignment:.leading,spacing:0) {
            switch sheet {
            case .submit: NewJob(m:m)
            case .pool: PoolSettings(m:m)
            case .settings: Preferences(m:m,embedded:true)
            case .help: Numbers(m:m)
            case .output: OutputPanel(m:m)
            case .jobs:
                if let r = m.current {
                    let width = min(m.windowWidth - 36, 1170)
                    HStack(spacing:0) {
                        JobsPanel(m:m,r:r,narrow:width < 1150)
                    }.frame(width:width,height:500).buttonStyle(.plain)
                    Divider()
                    HStack {
                        Text(m.endpoint.name).bold()
                        if m.session.stale { Text("Last known state").foregroundStyle(Ink.warn) }
                        Spacer()
                        Button("Done") { m.sheet = nil }.keyboardShortcut(.cancelAction)
                    }.padding(.horizontal,22).frame(height:52)
                }
            case .inspector:
                VStack {
                    if let r = m.current { Machine(m:m,r:r,showOwner:true) }
                    Button("Done") { m.sheet = nil }.keyboardShortcut(.cancelAction)
                }.frame(width:365,height:490).padding()
            }
        }.background(Ink.paper).foregroundStyle(Ink.main).monospacedDigit().interactiveDismissDisabled(m.busy)
    }
}

struct NewJob: View {
    @Bindable var m: Monitor
    @State private var job = Submission()
    @State private var mode = 0
    @State private var error: String?
    var body: some View {
        VStack(alignment:.leading,spacing:16) {
            Text("New job").font(.title2.bold())
            Picker("Mode",selection:$mode) {
                Text("Shared").tag(0); Text("Batch").tag(1); Text("Solo").tag(2)
            }.labelsHidden().pickerStyle(.segmented)
            Grid(alignment:.leading,horizontalSpacing:16,verticalSpacing:11) {
                GridRow { Text("Label"); TextField("project:job · optional",text:$job.label) }
                GridRow { Text("Executable"); TextField("/usr/bin/make",text:$job.executable) }
                GridRow {
                    Text("Arguments")
                    TextEditor(text:$job.arguments).font(.system(.body,design:.monospaced)).frame(height:60)
                        .overlay(RoundedRectangle(cornerRadius:5).stroke(Ink.line))
                }
                GridRow { Text(""); Text("One argument per line. No shell expansion.").font(.caption).foregroundStyle(Ink.muted) }
                GridRow {
                    Text("Work folder")
                    HStack {
                        TextField("Absolute path",text:$job.directory)
                        Button("Choose…") {
                            let panel = NSOpenPanel()
                            panel.canChooseFiles = false; panel.canChooseDirectories = true
                            if panel.runModal() == .OK, let url = panel.url { job.directory = url.path }
                        }
                    }
                }
                if mode != 0 {
                    GridRow { Text("Tasks"); TextField("Count",value:$job.count,format:.number.grouping(.never)) }
                    GridRow { Text("At a time"); TextField("0 = no limit",value:$job.maxLive,format:.number.grouping(.never)) }
                }
                GridRow { Text("Retries"); Stepper("\(job.retries)",value:$job.retries,in:0...1000) }
                GridRow { Text("Timeout"); TextField("Per task try · e.g. 30s",text:$job.timeout) }
                if mode == 2 { GridRow { Text("Reason"); TextField("Why does this job need the host to itself?",text:$job.why) } }
            }.textFieldStyle(.roundedBorder)
            Text(mode == 2 ? "Running tasks of other jobs finish first. This job then has the host to itself." :
                "This detached job continues after you close the app. The CLI starts Ripsaw if needed.")
                .foregroundStyle(mode == 2 ? Ink.warn : Ink.muted).fixedSize(horizontal:false,vertical:true)
            if let error { Text(error).foregroundStyle(Ink.bad) }
            HStack {
                Button("Cancel") { m.sheet = nil }.keyboardShortcut(.cancelAction)
                Spacer()
                if m.busy { ProgressView().controlSize(.small) }
                Button(mode == 2 ? "Request Solo" : "Submit Job") {
                    job.solo = mode == 2
                    if mode == 0 { job.count = 1; job.maxLive = 0 }
                    do { m.perform(try job.command(),directory:job.directory) }
                    catch { self.error = error.localizedDescription }
                }.buttonStyle(Pill(primary:true)).disabled(!m.canSubmit || job.executable.isEmpty)
            }
        }.padding(24).frame(width:540).disabled(m.busy)
    }
}

struct PoolSettings: View {
    @Bindable var m: Monitor
    var body: some View {
        VStack(alignment:.leading,spacing:18) {
            Text("Host settings").font(.title2.bold())
            if let r = m.current {
                Text("\(m.endpoint.name) · Ripsaw process \(String(r.pool.pid))").foregroundStyle(Ink.muted)
                Divider()
                Pair("Budget","\(r.pool.budget.formatted()) CPUs")
                Pair("Most tasks running at once",r.pool.max_live.formatted())
                Pair("Sample period","\(r.pool.sample_ms) ms")
                Pair("Disk pacing",r.system.disk_mode == "observe" ? "Watching only" : r.system.disk_mode?.capitalized ?? "Unavailable")
                Text(m.endpoint.remote ? "Remote hosts are read-only." : "Read-only until Ripsaw can apply changes safely.")
                    .foregroundStyle(Ink.muted).fixedSize(horizontal:false,vertical:true)
            } else { Text("Connect to Ripsaw to see its settings.") }
            HStack {
                Button("Connection Settings…") { m.sheet = .settings }
                Spacer()
                Button("Close") { m.sheet = nil }.keyboardShortcut(.cancelAction)
            }
        }.padding(26).frame(width:460)
    }
}

struct Preferences: View {
    @Bindable var m: Monitor
    var embedded = false
    @State private var source = Endpoint(executable:"",home:"",alias:"")
    @State private var remote = false
    var body: some View {
        VStack(alignment:.leading,spacing:16) {
            Text("Ripsaw Settings").font(.title2.bold())
            Picker("Appearance",selection:$m.appearance) {
                ForEach(["System","Light","Dark"],id:\.self) { Text($0).tag($0) }
            }.pickerStyle(.segmented)
            Picker("View Size",selection:$m.viewSize) {
                Text("Small").tag(0); Text("Medium").tag(1); Text("Large").tag(2)
            }.pickerStyle(.segmented)
            Toggle("Show network activity",isOn:$m.network)
            Divider()
            Picker("Observe",selection:$remote) {
                Text("This Mac").tag(false); Text("SSH host").tag(true)
            }.pickerStyle(.segmented)
            if remote {
                TextField("Configured SSH alias",text:$source.alias)
                Text("Uses a verified SSH host and the remote ripsaw watch command. Read-only. Configure the host and credentials in SSH first.").foregroundStyle(Ink.muted)
            } else {
                Text("Ripsaw executable").bold()
                HStack {
                    TextField("Absolute CLI path",text:$source.executable)
                    Button("Choose…") {
                        let panel = NSOpenPanel()
                        if panel.runModal() == .OK, let file = panel.url { source.executable = file.path }
                    }
                }
                TextField("Optional absolute RIPSAW_HOME folder",text:$source.home)
            }
            HStack {
                if embedded { Button("Done") { m.sheet = nil }.keyboardShortcut(.cancelAction) }
                Spacer()
                Button(remote ? "Save & Connect" : "Connect") {
                    if !remote { source.alias = "" }
                    m.configure(source)
                    if embedded { m.sheet = nil }
                }.buttonStyle(Pill(primary:true))
                    .disabled(m.busy || (remote ? !TargetFile.validAlias(source.alias) : (!source.home.isEmpty && !source.home.hasPrefix("/"))))
            }
        }.textFieldStyle(.roundedBorder).padding(24).frame(width:480)
            .onAppear { source = m.endpoint; remote = source.remote }
    }
}

struct OutputPanel: View {
    @Bindable var m: Monitor
    @State var result: SavedResult?
    var body: some View {
        VStack(alignment:.leading,spacing:16) {
            Text("Detached output").font(.title2.bold())
            if let result {
                Pair("Job",String(result.id)); Pair("Exit code",String(result.code))
                if let error = result.error { Text(error).foregroundStyle(Ink.bad) }
            } else { Text("No final result yet. The outcome is unknown.").foregroundStyle(Ink.muted) }
            Text(m.output).font(.system(.caption,design:.monospaced)).textSelection(.enabled)
            HStack {
                Button("Done") { m.sheet = nil }.keyboardShortcut(.cancelAction)
                Spacer()
                Button("Refresh") { read() }
                Button("Show in Finder") { NSWorkspace.shared.open(URL(fileURLWithPath:m.output,isDirectory:true)) }
            }
        }.padding(25).frame(width:465).onAppear { read() }
    }
    func read() {
        let path = m.output
        Task {
            let saved = await Task.detached { SavedResult.read(path) }.value
            if path == m.output { result = saved }
        }
    }
}

struct Numbers: View {
    @Bindable var m: Monitor
    @State private var step = 0
    var body: some View {
        VStack(alignment:.leading,spacing:14) {
            Text("Reading the numbers").font(.title2.bold())
            Text("A job is one submission of a number of tasks under a label. Each task is running, waiting, finished or failed; finished + failed + running + waiting = the job's tasks. A retried task stays the same task.")
            Text("The budget is the CPUs Ripsaw may hand out on this host. Available is the budget minus what Ripsaw's tasks use, and never more than the host has idle when the host reports it. A task starts at 1.0 available. Running tasks are never slowed.")
            Divider()
            Text("A job, top to bottom · example").bold()
            VStack(alignment:.leading,spacing:4) {
                Text("1,000 tasks · 0.33 CPU each · × 30 at a time = 10.0 CPUs of the budget")
                Text("300 finished · 30 running · 670 waiting")
                Text("4m 23s elapsed · 26s average · finishing 1.1 tasks/s")
                Text("~10m 14s ETA")
            }.foregroundStyle(Ink.muted).font(.system(size:12))
            Text("Average task is how long one task takes. With 30 at a time it is 30 times the gap between finishes, so the two are never the same number.")
            Divider()
            Text("Available · example").bold()
            Text(step == 0 ? "Six compiler children and four tests use ten CPUs against a budget of eight. Running tasks keep running; waiting tasks wait." :
                    "The compiler children finish. Their parent keeps running at no CPU, so available rises.")
            Pair("Budget","8"); Pair("Ripsaw uses",step == 0 ? "10 CPUs" : "4 CPUs")
            Pair("Available",step == 0 ? "−2.0" : "+4.0")
            HStack {
                Button(step == 0 ? "Children finish" : "Children start") { step = 1-step }.buttonStyle(Pill())
                Spacer()
                Button("Done") { m.sheet = nil }.keyboardShortcut(.cancelAction)
            }
        }.padding(25).frame(width:480).fixedSize(horizontal:false,vertical:true)
    }
}

struct Tray: View {
    @Bindable var m: Monitor
    var inDashboard = false
    @Environment(\.openWindow) private var openWindow
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        VStack(alignment:.leading,spacing:0) {
            HStack(spacing:8) {
                Image(nsImage:NSApp.applicationIconImage).resizable().frame(width:39,height:39).frame(width:32)
                Text("Ripsaw").font(.system(size:19,weight:.bold))
                Spacer()
                Text(m.endpoint.name).foregroundStyle(Ink.muted)
            }.frame(height:32).padding(.bottom,18)
            if m.session.stale {
                Text(m.session.message).foregroundStyle(Ink.warn).lineLimit(3).padding(.bottom,12)
            }
            if let s = m.session.solo, let r = m.current {
                HStack(spacing:12) {
                    Image(systemName:s.exclusive ? "lock" : "clock").font(.system(size:16))
                    Text(s.title).bold()
                    Spacer()
                    if m.session.stale { Text("Last known") }
                    else if let timer = m.session.history.soloTimer {
                        Text(timer.clock(at:r.stamp)).monospacedDigit().bold()
                            .help(timer.origin == .exclusive ? "Time since exclusive access began" : "Time since the first solo task started")
                    } else if let n = s.draining { Text("waiting for " + taskCount(n,"running task")) }
                    else if let n = s.ordinary_turns { Text(taskCount(n,"turn") + " for other jobs first") }
                }.padding(.horizontal,13).frame(height:38)
                    .foregroundStyle(s.exclusive ? Color.white : Ink.warn)
                    .background { if s.exclusive { Ink.red } else { Color("RSWarnbg") } }
                    .clipShape(RoundedRectangle(cornerRadius:9))
                HStack(alignment:.firstTextBaseline,spacing:10) {
                    Text(s.label).font(.system(size:19,weight:.bold)).lineLimit(1)
                    Text("#"+String(s.id)).font(.system(size:15)).foregroundStyle(Ink.muted)
                }.frame(height:24).padding(.top,18)
                if let reason = s.why {
                    Text(reason).lineLimit(3).font(.system(size:12)).foregroundStyle(Ink.muted).frame(minHeight:19).padding(.top,6)
                }
                Ink.line.frame(height:1).padding(.vertical,15)
                Pair("Running",r.pool.live.formatted()).frame(height:30)
                Pair("Ripsaw","\(decimal(r.used == nil ? nil : m.session.history.steady { $0.used })) of \(r.pool.budget) CPUs").frame(height:30)
                Pair("Waiting",r.pool.queued.formatted()).frame(height:30)
                Ink.line.frame(height:1).padding(.vertical,15)
                Text(s.exclusive ? "Only \(s.label) can start tasks on this host. Other jobs resume when it finishes." : "Ripsaw is clearing the host for a solo run. Running tasks keep running.")
                    .fixedSize(horizontal:false,vertical:true).font(.system(size:12)).lineSpacing(4).foregroundStyle(Ink.muted).frame(minHeight:37)
            } else if let r = m.current {
                Pair("CPU",available(m.session.history.steady { $0.pool.spare } ?? r.pool.spare)).frame(height:30)
                Pair("Tasks","\(r.pool.live.formatted()) running · \(r.pool.queued.formatted()) waiting").frame(height:30)
                Ink.line.frame(height:1).padding(.vertical,12)
                ForEach(r.groups.prefix(4)) { g in
                    Button { show(g) } label: { Pair(g.label,decimal(m.session.history.steadyCPUs(g))+" CPUs").frame(height:32) }
                }
            }
            Ink.line.frame(height:1).padding(.top,20).padding(.bottom,14)
            HStack {
                if inDashboard {
                    Spacer()
                    Button("Done") { dismiss() }.buttonStyle(Pill(primary:true)).keyboardShortcut(.cancelAction)
                } else {
                    Button("Quit") { NSApp.terminate(nil) }.buttonStyle(Pill())
                    Spacer()
                    Button("Open Ripsaw") { show() }.buttonStyle(Pill(primary:true))
                }
            }
        }.padding(21).frame(width:345).font(.system(size:13)).monospacedDigit()
            .foregroundStyle(Ink.main).background(Ink.panel).buttonStyle(.plain)
            .modifier(KeyboardFocusRings())
            .preferredColorScheme(m.appearance == "Dark" ? .dark : m.appearance == "Light" ? .light : nil)
    }
    func show(_ g: Group? = nil) {
        dismiss()
        if !inDashboard {
            openWindow(id:"main")
            NSApp.activate(ignoringOtherApps:true)
        }
        if let g { m.browse(g.other == true ? nil : g.label) }
    }
}
