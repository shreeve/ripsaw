import SwiftUI
import AppKit

@main
struct RipsawApp: App {
    @State private var model = Monitor()
    @StateObject private var updates = Updates()

    var body: some Scene {
        Window("Ripsaw", id:"main") {
            Dashboard(m:model)
                .onAppear {
                    model.applyAppearance()
                    #if DEBUG
                    model.sizePreviewWindow()
                    #endif
                    model.ensureStarted()
                    Updates.catchUpCLI(model.endpoint.executable)
                }

                .onReceive(NotificationCenter.default.publisher(for:NSApplication.willTerminateNotification)) { _ in model.shutdown() }
                .onReceive(NSWorkspace.shared.notificationCenter.publisher(for:NSWorkspace.didWakeNotification)) { _ in model.wake() }
        }
        .windowStyle(.hiddenTitleBar)
        .defaultSize(width:1240,height:792)
        .commands {
            @Bindable var model = self.model
            CommandGroup(after:.appInfo) {
                Button("Check for Updates…") { updates.check() }.disabled(!updates.canCheck)
            }
            CommandGroup(replacing:.newItem) {
                Button("New Job…") { model.sheet = .submit }.keyboardShortcut("n").disabled(!model.canSubmit)
            }
            CommandMenu("Target") {
                ForEach(Array(model.targets.enumerated()),id:\.element.id) { index,item in
                    Button {
                        model.switchTo(item)
                    } label: {
                        if model.endpoint.alias == item.alias { Label(item.name,systemImage:"checkmark") }
                        else { Text(item.name) }
                    }
                    .keyboardShortcut(index < 9 ? KeyboardShortcut(KeyEquivalent(Character(String(index+1))),modifiers:.command) : nil)
                    .disabled(model.busy || model.sheet != nil)
                }
                Divider()
                Button("Reload Targets") { model.reloadTargets() }.disabled(model.busy || model.sheet != nil)
                Button("Connection Settings…") { model.sheet = .settings }
            }
            CommandGroup(after:.toolbar) {
                Menu("View Size") {
                    Picker("View Size", selection:$model.viewSize) {
                        Text("Small").tag(0); Text("Medium").tag(1); Text("Large").tag(2)
                    }.pickerStyle(.inline)
                    Divider()
                    Button("Larger") { model.viewSize = min(2,model.viewSize+1) }.keyboardShortcut("=")
                    Button("Smaller") { model.viewSize = max(0,model.viewSize-1) }.keyboardShortcut("-")
                }
                Button("Refresh") { model.start() }
                    .keyboardShortcut("r")
                Button("Find…") {
                    NotificationCenter.default.post(name:.findJob,object:nil)
                }.keyboardShortcut("f")
            }
            CommandGroup(replacing:.help) { Button("Reading the numbers") { model.sheet = .help } }
        }
        Settings { Preferences(m:model).modifier(KeyboardFocusRings()) }
        MenuBarExtra {
            Tray(m:model)
        } label: {
            if model.session.solo?.exclusive == true {
                Label(model.session.stale ? "SOLO ?" : "SOLO",systemImage:"lock.fill").labelStyle(.titleAndIcon)
            } else {
                Image(systemName:model.session.stale ? "waveform.slash" : "waveform.path.ecg").accessibilityLabel("Ripsaw")
            }
        }.menuBarExtraStyle(.window)
    }
}

extension Notification.Name { static let findJob = Notification.Name("Ripsaw.FindJob") }

enum Ink {
    static let paper = Color("RSPaper"), panel = Color("RSPanel"), shade = Color("RSShade")
    static let main = Color("RSInk"), muted = Color("RSMuted"), line = Color("RSLine")
    static let link = Color("RSAccent"), selected = Color("RSSelect")
    static let good = Color("RSGood"), warn = Color("RSWarn"), bad = Color("RSBad")
    static let bar = LinearGradient(colors:[Color("RSTop"),Color("RSBottom")],startPoint:.top,endPoint:.bottom)
    static let red = LinearGradient(colors:[Color(red:0.67,green:0.08,blue:0.18),Color(red:0.76,green:0.18,blue:0.25)],startPoint:.leading,endPoint:.trailing)
    static func index(_ label: String) -> Int {
        let root = String(label.prefix(while:{ $0 != ":" }))
        // Use a stable FNV-1a hash so project colors agree across launches.
        // Mix higher bits into the palette index before reducing to four colors.
        let hash = root.utf8.reduce(UInt32(2166136261)) { ($0 ^ UInt32($1)) &* 16777619 }
        return Int(((hash ^ (hash >> 15)) &+ 1) & 3)
    }
    static func project(_ label: String) -> Color {
        Color("RSP\(index(label))")
    }
}

func decimal(_ n: Double?, places: Int = 1) -> String {
    n.map { String(format:"%.*f",places,$0) } ?? "—"
}
func balance(_ n: Double) -> String {
    // Rounding must never imply that a whole CPU is available.
    if n < 1 && n >= 0.95 { return "<1" }
    return String(format:"%+.1f",abs(n) < 0.05 ? 0 : n).replacingOccurrences(of:"-",with:"−")
}
/// Spare CPU: the budget minus Ripsaw's charge, capped by host idle when
/// the server reports it. A new task can start at 1.0 or more.
func available(_ n: Double) -> String { balance(n) + " available" }
/// One name for each disk pacing mode, everywhere it shows: Auto, Watching only, Off.
func diskModeName(_ mode: String?) -> String {
    switch mode {
    case "observe": return "Watching only"
    case let mode?: return mode.capitalized
    case nil: return "Unavailable"
    }
}
/// The headline figure: never more than the host's idle CPUs.
func shownAvailable(spare: Double, idle: Double?) -> Double { idle.map { min(spare,$0) } ?? spare }
func shownAvailable(_ h: History, _ r: Reading) -> Double {
    let idle = r.system.host.map { host in min(Double(host.cpus),max(0,h.steady { $0.system.host?.idle } ?? host.idle)) }
    return shownAvailable(spare:h.steady { $0.pool.spare } ?? r.pool.spare,idle:idle)
}
/// CPU per task, to one decimal like every other figure.
/// A byte rate in at most three digits: "41 KB/s", "139 MB/s", "1.2 GB/s".
/// A value that would round to 1000 moves to the next unit instead.
func bytes(_ v: Double?) -> String {
    guard let v else { return "—" }
    if v < 999.5 { return String(format:"%.0f B/s", max(0,v)) }
    var n = v
    for unit in ["KB","MB","GB","TB"] {
        n /= 1000
        if n < 9.95 { return String(format:"%.1f %@/s", n, unit) }
        if n < 999.5 || unit == "TB" { return String(format:"%.0f %@/s", n, unit) }
    }
    return "—"
}

struct Mark: View {
    var label: String
    var side: CGFloat = 28
    var body: some View {
        let c = Color("RST\(Ink.index(label))")
        let icons = ["test":"flask","fixtures":"chevron.left.forwardslash.chevron.right","bundle":"shippingbox","lean":"square.3.layers.3d","docs":"doc.text","verify":"checkmark","watch":"eye"]
        let symbol = icons[String(label.split(separator:":").last ?? "")] ?? "terminal"
        SwiftUI.Group {
            if symbol == "terminal" {
                Canvas { ctx,size in
                    var path = Path()
                    path.move(to:CGPoint(x:1,y:1))
                    path.addLine(to:CGPoint(x:size.width*0.43,y:size.height*0.52))
                    path.addLine(to:CGPoint(x:1,y:size.height-1))
                    path.move(to:CGPoint(x:size.width*0.5,y:size.height-1))
                    path.addLine(to:CGPoint(x:size.width-1,y:size.height-1))
                    ctx.stroke(path,with:.color(c),style:StrokeStyle(lineWidth:max(1.3,side*0.045),lineCap:.round,lineJoin:.round))
                }.frame(width:side*0.46,height:side*0.35)
            } else {
                Image(systemName:symbol).font(.system(size: side * 0.48,weight:.medium))
            }
        }
            .foregroundStyle(c).frame(width:side,height:side)
            .background(Ink.project(label).opacity(0.14),in:RoundedRectangle(cornerRadius:side * 0.26))
    }
}
struct Dot: View {
    let color: Color
    init(_ c: Color) { color = c }
    var body: some View { Circle().fill(color).frame(width:8,height:8) }
}
struct Pair: View {
    var key: String
    var value: String
    init(_ key: String,_ value: String) { self.key = key; self.value = value }
    var body: some View {
        HStack(alignment:.firstTextBaseline) {
            Text(key).foregroundStyle(Ink.muted); Spacer()
            Text(value).fontWeight(.semibold).multilineTextAlignment(.trailing).textSelection(.enabled)
        }.font(.system(size:13))
    }
}
struct Pill: ButtonStyle {
    var primary = false
    var destructive = false
    @Environment(\.isEnabled) private var enabled
    func makeBody(configuration: Configuration) -> some View {
        configuration.label.font(.system(size:13, weight:.semibold))
            .padding(.horizontal,16).frame(height:35)
            .foregroundStyle(primary ? Color.white : (destructive ? Ink.bad : Ink.main))
            .background {
                if primary {
                    Capsule().fill(LinearGradient(colors:[Color("RSButtonStart"),Color("RSButtonEnd")],startPoint:.top,endPoint:.bottom))
                } else { Capsule().fill(Color("RSGlass")).overlay(Capsule().strokeBorder(Color("RSEdge").opacity(0.7))) }
            }
            .opacity(enabled ? (configuration.isPressed ? 0.65 : 1) : 0.5)
    }
}
struct Tool: View {
    var icon: String
    var title: String
    var action: () -> Void
    init(_ icon: String,_ title: String,action:@escaping () -> Void) { self.icon = icon; self.title = title; self.action = action }
    var body: some View {
        Button(action:action) { Image(systemName:icon).font(.system(size:15)).frame(width:35,height:35)
            .background(Color("RSGlass"),in:Circle()).overlay(Circle().strokeBorder(Color("RSEdge").opacity(0.7))).shadow(color:.black.opacity(0.07),radius:1,y:1) }
            .help(title).accessibilityLabel(title)
    }
}

struct Dashboard: View {
    @Bindable var m: Monitor
    @Environment(\.colorScheme) private var scheme
    @Environment(\.colorSchemeContrast) private var contrast
    @State private var showingTray = false
    var body: some View {
        GeometryReader { geo in
            let narrow = geo.size.width < 1070
            VStack(spacing:0) {
                header(narrow)
                if let r = m.current {
                    HStack(spacing:0) {
                        Overview(m:m,r:r)
                        if !narrow {
                            Ink.line.frame(width:1)
                            Machine(m:m,r:r).frame(width:341)
                        }
                    }.frame(maxWidth:.infinity,maxHeight:.infinity)
                } else {
                    ContentUnavailableView {
                        Label(m.session.message == "No running pool" ? "Ripsaw isn’t running" : m.endpoint.name,systemImage:"waveform.path.ecg")
                    } description: {
                        Text(m.session.message == "No running pool" ? "The first job starts it. The app will reconnect automatically." : m.session.message)
                    } actions: {
                        Button(m.paused ? "Resume telemetry" : "Reconnect") {
                            if m.paused { m.resume() } else { m.start() }
                        }.buttonStyle(Pill())
                        Button("Connection…") { m.sheet = .settings }.buttonStyle(Pill(primary:true))
                    }.frame(maxWidth:.infinity,maxHeight:.infinity)
                }
                footer(narrow).overlay(alignment:.top) { Ink.line.frame(height:1) }
            }
            .foregroundStyle(Ink.main).font(.system(size:13)).monospacedDigit().buttonStyle(.plain)
            .background(Ink.paper)
            .onChange(of:geo.size.width, initial:true) { m.windowWidth = geo.size.width }
            .transaction { $0.animation = nil }
        }
        .ignoresSafeArea(.container,edges:.top)
        .frame(minWidth:820,minHeight:600)
        .modifier(KeyboardFocusRings())
        .sheet(item:$m.sheet) { sheet in
            SheetContent(m:m,sheet:sheet).modifier(KeyboardFocusRings())
        }
        .alert("Ripsaw",isPresented: Binding(get:{m.problem != nil},set:{ if !$0 {m.problem = nil} })) {
            Button("OK", role:.cancel) { m.problem = nil }
        } message: { Text(m.problem ?? "") }
    }

    func header(_ narrow: Bool) -> some View {
        ZStack {
            HStack(spacing:narrow ? 7 : 11) {
                Image(nsImage:NSApp.applicationIconImage).resizable().interpolation(.high).frame(width:39,height:39).frame(width:32)
                if !narrow { Text("Ripsaw").font(.system(size:18,weight:.bold)) }
                Spacer()
                Tool(scheme == .dark ? "sun.max" : "moon","Toggle appearance") {
                    let dark = NSApp.effectiveAppearance.bestMatch(from:[.darkAqua,.aqua]) == .darkAqua
                    m.appearance = dark ? "Light" : "Dark"
                }
                Tool("slider.horizontal.3","Host settings") { m.sheet = .pool }
                Button { m.sheet = .submit } label: { Label("New Job",systemImage:"plus").frame(width:82) }
                    .buttonStyle(Pill(primary:true)).disabled(!m.canSubmit)
            }.padding(.leading,narrow ? 86 : 102).padding(.trailing,narrow ? 10 : 22)
            HStack(spacing:0) {
                let slots = narrow ? 3 : 4
                let first = Array(m.targets.prefix(slots))
                let visible = first.contains(where:{ $0.alias == m.endpoint.alias }) ? first :
                    Array(first.dropLast()) + m.targets.filter { $0.alias == m.endpoint.alias }
                ForEach(visible) { item in
                    targetButton(item, narrow:narrow)
                }
                TargetPicker(m:m)
            }
            .padding(3)
            .background {
                Capsule().fill(scheme == .dark ? Color.white.opacity(0.075) : Color(red:0.876,green:0.9,blue:0.93))
                    .overlay { Capsule().strokeBorder(contrast == .increased ? Ink.muted : Color("RSEdge").opacity(0.9)) }
            }
        }.frame(height:68).background {
            if #available(macOS 15, *) { Rectangle().fill(Ink.bar).gesture(WindowDragGesture()) }
            else { Ink.bar }
        }.overlay(alignment:.bottom) { Ink.line.frame(height:1) }
    }

    private func targetButton(_ item: SystemTarget, narrow: Bool) -> some View {
        let index = m.targets.firstIndex(of:item) ?? 0
        let selected = m.endpoint.alias == item.alias
        var hint = "Switch to " + item.name
        if item.paused { hint += " (telemetry paused)" }
        if index < 9 { hint += "  ⌘" + String(index + 1) }
        return Button {
            m.switchTo(item)
        } label: {
            targetLabel(item, selected:selected, narrow:narrow)
        }
        .accessibilityAddTraits(selected ? .isSelected : [])
        .disabled(m.busy)
        .help(hint)
    }

    private func targetLabel(_ item: SystemTarget, selected: Bool, narrow: Bool) -> some View {
        let icon = item.paused ? "pause.circle" : (item.local ? "desktopcomputer" : "server.rack")
        let fill: Color = scheme == .dark ? Color(red:0.28,green:0.33,blue:0.39) : .white
        return HStack(spacing:8) {
            Image(systemName:icon).font(.system(size:14,weight:.medium))
                .foregroundStyle(selected ? Ink.link : Ink.muted)
            Text(item.name).lineLimit(1).font(.system(size:13,weight:.semibold))
                .foregroundStyle(selected ? Ink.main : Ink.muted)
        }
        .frame(width:narrow ? 76 : 100,height:32)
        .background {
            if selected {
                Capsule().fill(fill)
                    .overlay { Capsule().strokeBorder(Color("RSEdge").opacity(0.85)) }
                    .shadow(color:.black.opacity(0.12),radius:1,y:1)
            }
        }
        .contentShape(Capsule())
    }

    func footer(_ narrow: Bool) -> some View {
        HStack(spacing:12) {
            let locked = m.session.solo?.exclusive == true
            if locked, let solo = m.session.solo {
                Image(systemName:"lock")
                Text(m.session.stale ? "Last known" : solo.title).foregroundStyle(Ink.bad).bold()
            } else {
                // The tab and panel title already name the host; the dot is the connection light.
                Dot(m.session.stale ? Ink.warn : Ink.good)
                    .help((m.session.stale ? "Waiting for data from " : "Connected to ") + m.endpoint.name)
                    .accessibilityLabel((m.session.stale ? "Waiting for data from " : "Connected to ") + m.endpoint.name)
            }
            if let name = m.connecting { Text("Connecting to " + name + "…") }
            else if locked, let p = m.current?.pool {
                Divider().frame(height:16)
                Text("\(p.live.formatted()) running · \(p.queued.formatted()) waiting")
            }
            Spacer()
            if m.session.oneShot && !m.paused { Button("Refresh") { m.start() } }
            if narrow && m.current != nil { Button("Inspector") { m.sheet = .inspector } }
            if !m.output.isEmpty { Button("Output") { m.sheet = .output } }
            if locked && !narrow { Button("Exclusive access") { m.sheet = .inspector } }
            if m.current != nil && !narrow {
                Button { showingTray.toggle() } label: {
                    Label("Menu bar",systemImage:"menubar.rectangle")
                        .frame(height:30).contentShape(Rectangle())
                }
                .help("Show the menu bar summary for this host")
                .popover(isPresented:$showingTray,arrowEdge:.top) {
                    Tray(m:m,inDashboard:true)
                }
            }
            Button("Help") { m.sheet = .help }
            Button { m.sheet = .settings } label: { Label("Settings",systemImage:"gearshape") }
        }.lineLimit(1).font(.system(size:12)).foregroundStyle(Ink.muted).padding(.horizontal,22).frame(height:42).background(Ink.bar)
    }
}
