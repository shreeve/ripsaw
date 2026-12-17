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
                        Text("Pool PID \(String(r.pool.pid))").foregroundStyle(Ink.muted)
                            .help("Process ID of the Ripsaw scheduler on this host")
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
                    GridRow { Text("Inputs"); TextField("Count",value:$job.count,format:.number.grouping(.never)) }
                    GridRow { Text("Max live"); TextField("0 is unlimited",value:$job.maxLive,format:.number.grouping(.never)) }
                }
                GridRow { Text("Retries"); Stepper("\(job.retries)",value:$job.retries,in:0...1000) }
                GridRow { Text("Timeout"); TextField("Per attempt · e.g. 30s",text:$job.timeout) }
                if mode == 2 { GridRow { Text("Reason"); TextField("Why does this job need the pool?",text:$job.why) } }
            }.textFieldStyle(.roundedBorder)
            Text(mode == 2 ? "Other attempts drain first. This job then has exclusive access to this pool." :
                "This detached job continues after you close Ripsaw. The CLI may start a pool.")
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
            Text("Pool settings").font(.title2.bold())
            if let r = m.current {
                Text("\(m.endpoint.name) · Pool PID \(String(r.pool.pid))").foregroundStyle(Ink.muted)
                Divider()
                Pair("CPU budget",String(r.pool.budget))
                Pair("Live limit",String(r.pool.max_live))
                Pair("Sample period","\(r.pool.sample_ms) ms")
                Pair("Disk pacing",r.system.disk_mode?.capitalized ?? "Unavailable")
                Text(m.endpoint.remote ? "Remote pools are read-only." : "Read-only until the engine supports changes guarded by pool identity.")
                    .foregroundStyle(Ink.muted).fixedSize(horizontal:false,vertical:true)
            } else { Text("Connect to a running pool to see its settings.") }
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
        VStack(alignment:.leading,spacing:18) {
            Text("Reading the numbers").font(.title2.bold())
            Text("A job is a submission. Each input can take several attempts. Starts include retries. A live attempt can use zero CPUs or several.")
            Text("A new attempt starts when at least one CPU is available. Available is the CPU budget minus the scheduler’s charge. Current CPU readings and the two-window charge can differ.")
            Divider()
            Text("Availability walkthrough · example").bold()
            Text(step == 0 ? "Six compiler children and four tests use ten CPUs against a budget of eight. Existing attempts keep running." :
                    "The compiler children finish. The waiting parent remains live at zero CPU. It earns no second refund when it exits.")
            Pair("Budget","8"); Pair("Use",step == 0 ? "10 CPUs" : "4 CPUs")
            Pair("Available after settling",step == 0 ? "−2 CPUs" : "+4 CPUs")
            HStack {
                Button(step == 0 ? "Give back" : "Fan out") { step = 1-step }.buttonStyle(Pill())
                Spacer()
                Button("Done") { m.sheet = nil }.keyboardShortcut(.cancelAction)
            }
        }.padding(25).frame(width:460).fixedSize(horizontal:false,vertical:true)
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
                        Text(timer.clock(at:r.stamp) + " elapsed").monospacedDigit().bold()
                            .help(timer.origin == .exclusive ? "Time since exclusive access began" : "Time since the first solo task started")
                    } else if let n = s.draining { Text("\(n) live") }
                    else if let n = s.ordinary_turns { Text("\(n) turns") }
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
                Pair("Live tasks",r.pool.live.formatted()).frame(height:30)
                Pair("CPU use","\(decimal(r.used)) of \(r.pool.budget)").frame(height:30)
                Pair("Queued tasks",r.pool.queued.formatted()).frame(height:30)
                Ink.line.frame(height:1).padding(.vertical,15)
                Text(s.exclusive ? "Only \(s.label) can start tasks in this pool. Shared work resumes when it finishes." : "The pool is preparing for solo access. Existing attempts keep running.")
                    .fixedSize(horizontal:false,vertical:true).font(.system(size:12)).lineSpacing(4).foregroundStyle(Ink.muted).frame(minHeight:37)
            } else if let r = m.current {
                Pair("CPU balance",balance(r.pool.balance)).frame(height:30)
                Pair("Tasks","\(r.pool.live) live · \(r.pool.queued) queued").frame(height:30)
                Ink.line.frame(height:1).padding(.vertical,12)
                ForEach(r.groups.prefix(4)) { g in
                    Button { show(g) } label: { Pair(g.label,decimal(g.cpus)+" CPUs").frame(height:32) }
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
