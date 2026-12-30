import SwiftUI
import AppKit

@main
struct RipsawApp: App {
    @State private var model = Monitor()
    @StateObject private var updates = Updates()
    @AppStorage("cpuChartStyle") private var cpuStyle = CPUStyle.stacked

    var body: some Scene {
        Window("Ripsaw", id:"main") {
            // Focus rings after Tab or arrow keys only, never after a click,
            // for every control in the window (Keyboard navigation on).
            Dashboard(m:model,updates:updates)
                .modifier(KeyboardFocusRings())
                .modifier(CatchUp(m:model))
                .onAppear {
                    model.applyAppearance()
                    #if DEBUG
                    model.sizePreviewWindow()
                    #endif
                    model.ensureStarted()
                    Presence.shared.watch()
                    Updates.catchUpCLI(model.endpoint.executable)
                    // With keyboard navigation on, AppKit focuses the first
                    // control (the theme menu) and rings it. Start with no
                    // focus: Tab still moves into the window.
                    DispatchQueue.main.async {
                        NSApp.windows.first { $0.canBecomeMain }?.makeFirstResponder(nil)
                    }
                }
                .onReceive(NotificationCenter.default.publisher(for:NSApplication.willTerminateNotification)) { _ in model.shutdown() }
                .onReceive(NSWorkspace.shared.notificationCenter.publisher(for:NSWorkspace.willSleepNotification)) { _ in model.sleep() }
                .onReceive(NSWorkspace.shared.notificationCenter.publisher(for:NSWorkspace.didWakeNotification)) { _ in model.wake() }
        }
        .windowStyle(.hiddenTitleBar)
        .defaultSize(width:ui(1240),height:ui(792))
        .commands {
            @Bindable var model = self.model
            CommandGroup(after:.appInfo) {
                if updates.replacement == nil {
                    Button("Check for Updates…") { updates.check() }.disabled(!updates.canCheck)
                } else {
                    Button("Relaunch to Finish Updating") { updates.relaunch() }
                }
            }
            CommandGroup(replacing:.newItem) {
                Button("New Run…") { model.sheet = .submit }.keyboardShortcut("n").disabled(!model.canSubmit)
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
                    Button("Medium") { model.viewSize = 1 }.keyboardShortcut("0")
                }
                Button("Overview") { NotificationCenter.default.post(name:.toggleOverview,object:nil) }
                    .keyboardShortcut("a")
                Button(cpuStyle == .heatmap ? "Show Stacked CPU Chart" : "Show CPU Heatmap") {
                    cpuStyle = cpuStyle == .heatmap ? .stacked : .heatmap
                }.keyboardShortcut("g")
                Button("Next Theme") { model.theme = model.theme.next }
                    .keyboardShortcut("t")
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
            if model.standing.solo?.exclusive == true {
                Label(model.standing.stale ? "SOLO ?" : "SOLO",systemImage:"lock.fill").labelStyle(.titleAndIcon)
            } else {
                // The app icon as a template: the rounded square with its R cut out.
                // Dimmed while the connection is stale.
                Image("MenuIcon").opacity(model.standing.stale ? 0.4 : 1).accessibilityLabel("Ripsaw")
            }
        }.menuBarExtraStyle(.window)
    }
}

extension Notification.Name {
    static let findJob = Notification.Name("Ripsaw.FindJob")
    static let toggleOverview = Notification.Name("Ripsaw.ToggleOverview")
}

enum Ink {
    // Computed, so each read names the current theme's color.
    static var paper: Color { themed("RSPaper") }
    static var panel: Color { themed("RSPanel") }
    static var shade: Color { themed("RSShade") }
    static var main: Color { themed("RSInk") }
    static var muted: Color { themed("RSMuted") }
    static var line: Color { themed("RSLine") }
    static var link: Color { themed("RSAccent") }
    static var selected: Color { themed("RSSelect") }
    static var good: Color { themed("RSGood") }
    static var warn: Color { themed("RSWarn") }
    static var bad: Color { themed("RSBad") }
    static var bar: LinearGradient { LinearGradient(colors:[themed("RSTop"),themed("RSBottom")],startPoint:.top,endPoint:.bottom) }
    static let red = LinearGradient(colors:[Color(red:0.67,green:0.08,blue:0.18),Color(red:0.76,green:0.18,blue:0.25)],startPoint:.leading,endPoint:.trailing)
    static func index(_ label: String) -> Int {
        let root = String(label.prefix(while:{ $0 != ":" }))
        // Use a stable FNV-1a hash so project colors agree across launches.
        // Mix higher bits into the palette index before reducing to four colors.
        let hash = root.utf8.reduce(UInt32(2166136261)) { ($0 ^ UInt32($1)) &* 16777619 }
        return Int(((hash ^ (hash >> 15)) &+ 1) & 3)
    }
    static func project(_ label: String) -> Color {
        themed("RSP\(index(label))")
    }
}

/// A progress bar's colors mean the same on every row and in every theme.
/// A job's own color is on its icon and in the CPU chart.
enum Progress {
    static let done = Color(nsColor:.systemGreen)
    static let failed = Color(nsColor:.systemRed)
    static let running = Color(nsColor:.systemYellow)
}

func decimal(_ n: Double?, places: Int = 1) -> String {
    n.map { String(format:"%.*f",places,$0) } ?? "—"
}
/// Spare CPU: the budget minus Ripsaw's charge, capped by host idle when
/// the server reports it. A new task can start at 1.0 or more.
func available(_ n: Double) -> String { balance(n) + " free" }
/// One name for each disk pacing mode, everywhere it shows: Auto, Watching only, Off.
func diskModeName(_ mode: String?) -> String {
    switch mode {
    case "observe": return "Watching only"
    case let mode?: return mode.capitalized
    case nil: return "Unavailable"
    }
}
struct Mark: View {
    var label: String
    var side: CGFloat = 28
    var body: some View {
        let c = themed("RST\(Ink.index(label))")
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
    var body: some View { Circle().fill(color).frame(width:ui(8),height:ui(8)) }
}
struct Pair: View {
    var key: String
    var value: String
    init(_ key: String,_ value: String) { self.key = key; self.value = value }
    var body: some View {
        HStack(alignment:.firstTextBaseline) {
            Text(key).foregroundStyle(Ink.muted); Spacer()
            Text(value).fontWeight(.semibold).multilineTextAlignment(.trailing).textSelection(.enabled)
        }.font(.system(size:ui(13)))
    }
}
struct Pill: ButtonStyle {
    var primary = false
    var destructive = false
    /// Apple's own blue in every theme, for the window's main action.
    var system = false
    @Environment(\.isEnabled) private var enabled
    func makeBody(configuration: Configuration) -> some View {
        configuration.label.font(.system(size:ui(13), weight:.semibold))
            .padding(.horizontal,ui(16)).frame(height:ui(35))
            .foregroundStyle(primary ? Color.white : (destructive ? Ink.bad : Ink.main))
            .background {
                if primary {
                    let colors = system ? [Color(red:0.149,green:0.557,blue:1),Color(red:0,green:0.478,blue:1)] : [themed("RSButtonStart"),themed("RSButtonEnd")]
                    Capsule().fill(LinearGradient(colors:colors,startPoint:.top,endPoint:.bottom))
                } else { Capsule().fill(themed("RSGlass")).overlay(Capsule().strokeBorder(themed("RSEdge").opacity(0.7))) }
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
        Button(action:action) { Image(systemName:icon).font(.system(size:ui(15))).frame(width:ui(35),height:ui(35))
            .background(themed("RSGlass"),in:Circle()).overlay(Circle().strokeBorder(themed("RSEdge").opacity(0.7))).shadow(color:.black.opacity(0.07),radius:1,y:1) }
            .help(title).accessibilityLabel(title)
    }
}

/// Draws what arrived while no window could be seen. A modifier, so the
/// app's root doesn't depend on it and rebuild the window.
private struct CatchUp: ViewModifier {
    let m: Monitor
    func body(content: Content) -> some View {
        content.onChange(of:Presence.shared.visible) { if Presence.shared.visible { m.show() } }
    }
}

/// The window's frame. Reads no `session`, so a reading leaves the header alone.
struct Dashboard: View {
    @Bindable var m: Monitor
    let updates: Updates
    @Environment(\.colorScheme) private var scheme
    @Environment(\.colorSchemeContrast) private var contrast
    var body: some View {
        GeometryReader { geo in
            // Read here, not outside, or a new size would not redraw what
            // the reader holds.
            let _ = m.look
            let narrow = geo.size.width < ui(1070)
            VStack(spacing:ui(0)) {
                header(narrow)
                RelaunchBar(updates:updates)
                Pane(m:m,narrow:narrow)
                Footer(m:m,narrow:narrow).overlay(alignment:.top) { Ink.line.frame(height:ui(1)) }
            }
            .foregroundStyle(Ink.main).font(.system(size:ui(13))).monospacedDigit().buttonStyle(.plain)
            .background(Ink.paper)
            .onChange(of:geo.size.width, initial:true) { m.windowWidth = geo.size.width }
            .transaction { $0.animation = nil }
            // Colors are not state, so a view that has nothing else to update
            // would keep the old theme's. Build the window's content afresh.
            .id(m.theme)
        }
        .ignoresSafeArea(.container,edges:.top)
        .frame(minWidth:ui(820),minHeight:ui(600))
        .sheet(item:$m.sheet) { sheet in
            SheetContent(m:m,sheet:sheet).modifier(KeyboardFocusRings())
        }
        .alert("Ripsaw",isPresented: Binding(get:{m.problem != nil},set:{ if !$0 {m.problem = nil} })) {
            Button("OK", role:.cancel) { m.problem = nil }
        } message: { Text(m.problem ?? "") }
    }

    func header(_ narrow: Bool) -> some View {
        // One row, so the host picker can never slide under the buttons beside
        // it. Equal spacers keep it centered between the two side groups.
        HStack(spacing:narrow ? ui(7) : ui(11)) {
                Image(nsImage:NSApp.applicationIconImage).resizable().interpolation(.high).frame(width:ui(39),height:ui(39)).frame(width:ui(32))
                if !narrow { Text("Ripsaw").font(.system(size:ui(18),weight:.bold)) }
                Spacer(minLength:12)
                HStack(spacing:ui(8)) {
                    HostsOverviewButton(m:m,narrow:narrow)
                    hostPicker(narrow)
                }
                Spacer(minLength:12)
                ThemeMenu(m:m,narrow:narrow)
                Tool(scheme == .dark ? "sun.max" : "moon","Toggle appearance") {
                    let dark = NSApp.effectiveAppearance.bestMatch(from:[.darkAqua,.aqua]) == .darkAqua
                    m.appearance = dark ? "Light" : "Dark"
                }
                Tool("slider.horizontal.3","Host settings") { m.sheet = .pool }
                Button { m.sheet = .submit } label: { Label("New Run",systemImage:"plus").frame(width:ui(82)) }
                    .buttonStyle(Pill(primary:true,system:true)).disabled(!m.canSubmit)
                    // A disabled button shows no tooltip, so explain from a layer above it.
                    .overlay {
                        if !m.canSubmit {
                            Color.clear.contentShape(Capsule()).help(m.endpoint.remote
                                ? "New runs start on this Mac. \(m.endpoint.name) is watched read-only: run ripsaw there."
                                : "Ripsaw can’t take a run right now")
                        }
                    }
        }.padding(.leading,narrow ? 86 : 102).padding(.trailing,narrow ? ui(10) : ui(22))
        .frame(height:ui(68)).background {
            if #available(macOS 15, *) { Rectangle().fill(Ink.bar).gesture(WindowDragGesture()) }
            else { Ink.bar }
        }.overlay(alignment:.bottom) { Ink.line.frame(height:ui(1)) }
    }

    private func hostPicker(_ narrow: Bool) -> some View {
            HStack(spacing:ui(0)) {
                let slots = narrow ? 3 : 4
                let first = Array(m.targets.prefix(slots))
                let visible = first.contains(where:{ $0.alias == m.endpoint.alias }) ? first :
                    Array(first.dropLast()) + m.targets.filter { $0.alias == m.endpoint.alias }
                ForEach(visible) { item in
                    targetButton(item, narrow:narrow)
                }
                TargetPicker(m:m)
            }
            .padding(ui(3))
            .background {
                Capsule().fill(scheme == .dark ? Color.white.opacity(0.075) : Color(red:0.876,green:0.9,blue:0.93))
                    .overlay { Capsule().strokeBorder(contrast == .increased ? Ink.muted : themed("RSEdge").opacity(0.9)) }
            }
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
        return HStack(spacing:ui(8)) {
            Image(systemName:icon).font(.system(size:ui(14),weight:.medium))
                .foregroundStyle(selected ? Ink.link : Ink.muted)
            Text(item.name).lineLimit(1).font(.system(size:ui(13),weight:.semibold))
                .foregroundStyle(selected ? Ink.main : Ink.muted)
        }
        .frame(width:narrow ? ui(76) : ui(100),height:ui(32))
        .background {
            if selected {
                Capsule().fill(fill)
                    .overlay { Capsule().strokeBorder(themed("RSEdge").opacity(0.85)) }
                    .shadow(color:.black.opacity(0.12),radius:1,y:1)
            }
        }
        .contentShape(Capsule())
    }
}

/// The readings, or why there are none.
private struct Pane: View {
    @Bindable var m: Monitor
    let narrow: Bool
    var body: some View {
        let _ = m.look
        if let r = m.current {
            HStack(spacing:ui(0)) {
                Overview(m:m,r:r)
                if !narrow {
                    Ink.line.frame(width:ui(1))
                    Machine(m:m,r:r).frame(width:ui(341))
                }
            }.frame(maxWidth:.infinity,maxHeight:.infinity)
        } else if m.session.message == "No running pool" && !m.paused {
            // No pool is the normal idle state: an idle pool exits, and
            // none runs after a reboot until the first run starts one.
            ContentUnavailableView {
                Label("Ripsaw is idle",systemImage:"moon.zzz").foregroundStyle(Ink.muted)
            } description: {
                Text("It starts with the next run, and this window follows it then.").foregroundStyle(Ink.muted)
            } actions: {
                Button("Connection…") { m.sheet = .settings }.buttonStyle(Pill())
            }.frame(maxWidth:.infinity,maxHeight:.infinity)
        } else {
            ContentUnavailableView {
                Label(m.endpoint.name,systemImage:"waveform.path.ecg")
            } description: {
                Text(m.session.message)
            } actions: {
                Button(m.paused ? "Resume telemetry" : "Reconnect") {
                    if m.paused { m.resume() } else { m.start() }
                }.buttonStyle(Pill())
                Button("Connection…") { m.sheet = .settings }.buttonStyle(Pill(primary:true))
            }.frame(maxWidth:.infinity,maxHeight:.infinity)
        }
    }
}

private struct Footer: View {
    @Bindable var m: Monitor
    let narrow: Bool
    var body: some View {
        let _ = m.look
        HStack(spacing:ui(12)) {
            let locked = m.session.solo?.exclusive == true
            if locked, let solo = m.session.solo {
                Image(systemName:"lock")
                Text(m.session.stale ? "Last known" : solo.title).foregroundStyle(Ink.bad).bold()
            } else {
                // The tab and panel title already name the host; the dot is the connection light.
                TimelineView(.periodic(from:.now,by:1)) { t in
                    let pool = m.current?.pool
                    let quiet = m.current.map { max(0,Int(t.date.timeIntervalSince($0.date).rounded())) }
                    let line = connectionText(stale:m.session.stale,quiet:quiet,release:pool?.release,
                                              started:pool?.started_ms,now:m.current?.stamp)
                    HStack(spacing:ui(7)) {
                        Dot(m.session.stale ? Ink.warn : Ink.good)
                        if m.connecting == nil { Text(line).foregroundStyle(m.session.stale ? Ink.warn : Ink.muted) }
                    }
                    .help(line + " (" + m.endpoint.name + ")")
                    .accessibilityElement(children:.combine)
                }
            }
            if let name = m.connecting { Text("Connecting to " + name + "…") }
            else if locked, let p = m.current?.pool {
                Divider().frame(height:ui(16))
                Text("\(p.live.formatted()) running · \(p.queued.formatted()) waiting")
            }
            Spacer()
            if m.session.oneShot && !m.paused { Button("Refresh") { m.start() } }
            if narrow && m.current != nil { Button("Inspector") { m.sheet = .inspector } }
            if !m.output.isEmpty { Button("Output") { m.sheet = .output } }
            if locked && !narrow { Button("Exclusive access") { m.sheet = .inspector } }
            Button("Help") { m.sheet = .help }
            Button { m.sheet = .settings } label: { Label("Settings",systemImage:"gearshape") }
        }.lineLimit(1).font(.system(size:ui(12))).foregroundStyle(Ink.muted).padding(.horizontal,ui(22)).frame(height:ui(42)).background(Ink.bar)
    }
}

// MARK: - Themes

/// Five color themes, each with a light and a dark set. A theme replaces
/// every asset color the app draws with; Glass and the danger gradient stay.
enum Theme: String, CaseIterable, Identifiable {
    case apple, vibrant, forest, winter, pastel
    var id: String { rawValue }
    var title: String { rawValue.capitalized }
    static var current = Theme(rawValue:UserDefaults.standard.string(forKey:"theme") ?? "") ?? .apple
    /// Stacked-chart band opacity at the bottom and top of each band's gradient.
    /// Vibrant fades only lightly toward each band's base and is solid at the
    /// top; the others use the soft fill. Heavier transparency washes Vibrant's
    /// lemon yellow toward mustard.
    /// Over a dark page a faded yellow turns muddy, so dark Vibrant stays nearly solid.
    var bands: (Float,Float) {
        guard self == .vibrant else { return (0.36,0.78) }
        let dark = NSApp?.effectiveAppearance.bestMatch(from:[.aqua,.darkAqua]) == .darkAqua
        return dark ? (0.9,1) : (0.55,1)
    }
    /// The next theme, wrapping from the last to the first (Command-T).
    var next: Theme { let all = Theme.allCases; return all[(all.firstIndex(of:self)! + 1) % all.count] }

    func rgb(_ role: String, dark: Bool) -> UInt32? { Theme.table["\(rawValue).\(dark ? "dark" : "light")"]?[role] }

    private static let table: [String:[String:UInt32]] = {
        var out: [String:[String:UInt32]] = [:]
        for line in themeRoles.split(separator:"\n") {
            let parts = line.split(separator:" ")
            guard let key = parts.first else { continue }
            var roles: [String:UInt32] = [:]
            for pair in parts.dropFirst() {
                let kv = pair.split(separator:"=")
                if kv.count == 2, let v = UInt32(kv[1],radix:16) { roles[String(kv[0])] = v }
            }
            out[String(key)] = roles
        }
        return out
    }()
}

/// A role color ("RSPaper", "RSL3", …) from the current theme, resolved for
/// the light or dark appearance it is drawn in. Unknown roles use the asset catalog.
/// One scale for the main window's text and spacing (View > View Size).
enum UI {
    static let scales: [CGFloat] = [0.87,1,1.15]
    nonisolated(unsafe) static var scale: CGFloat = 1  // set on the main actor only
}
func ui(_ value: CGFloat) -> CGFloat { value * UI.scale }

func themed(_ role: String) -> Color {
    Color(nsColor:NSColor(name:NSColor.Name(Theme.current.rawValue + "." + role)) { look in
        let dark = look.bestMatch(from:[.aqua,.darkAqua]) == .darkAqua
        if let v = Theme.current.rgb(role,dark:dark) {
            return NSColor(srgbRed:CGFloat(v >> 16 & 255)/255,green:CGFloat(v >> 8 & 255)/255,blue:CGFloat(v & 255)/255,alpha:1)
        }
        return NSColor(named:role) ?? .gray
    })
}

/// The theme dropdown beside the appearance button.
struct ThemeMenu: View {
    @Bindable var m: Monitor
    var narrow: Bool
    var body: some View {
        Menu {
            Picker("Theme",selection:$m.theme) {
                ForEach(Theme.allCases) { Text($0.title).tag($0) }
            }.pickerStyle(.inline).labelsHidden()
        } label: {
            HStack(spacing:ui(6)) {
                Image(systemName:"paintpalette")
                if !narrow { Text(m.theme.title) }
            }.font(.system(size:ui(13),weight:.medium))
        }
        .menuStyle(.borderlessButton).menuIndicator(.visible).fixedSize()
        .padding(.horizontal,ui(12)).frame(height:ui(35))
        .background(themed("RSGlass"),in:Capsule())
        .overlay(Capsule().strokeBorder(themed("RSEdge").opacity(0.7)))
        .shadow(color:.black.opacity(0.07),radius:1,y:1)
        .help("Color theme (⌘T for the next one)").accessibilityLabel("Color theme, " + m.theme.title)
    }
}

// Generated from ~/Documents/Ripsaw-tests/critic/themes (roles.py): role=RRGGBB.
private let themeRoles = """
apple.light RSPaper=FFFFFF RSPanel=F5F5F7 RSShade=EEEEF1 RSTop=FAFAFB RSBottom=EFEFF2 RSLine=E5E5EA RSEdge=C1C1C6 RSInk=1D1D1F RSMuted=6E6E73 RSAccent=006EE6 RSSelect=DBECFF RSGood=22833A RSWarn=C93400 RSBad=D70015 RSGoodbg=E5F1E8 RSWarnbg=F9E7E0 RSBadbg=FAE0E3 RSButtonStart=268EFF RSButtonEnd=007AFF RSP0=34C759 RSP1=8E8E93 RSP2=AF52DE RSP3=FF9500 RSL0=5856D6 RSLI0=5856D6 RSL1=FF9500 RSLI1=CF7A00 RSL2=AF52DE RSLI2=AF52DE RSL3=30B0C7 RSLI3=2C9FB4 RSL4=00C7BE RSLI4=00A29A RSL5=FFCC00 RSLI5=B28E00 RST0=2BA249 RST1=8E8E93 RST2=AF52DE RST3=CF7A00
apple.dark RSPaper=1E1E1E RSPanel=2A2A2C RSShade=313133 RSTop=323234 RSBottom=262628 RSLine=3A3A3C RSEdge=565659 RSInk=F5F5F7 RSMuted=98989D RSAccent=0A84FF RSSelect=183D62 RSGood=30D158 RSWarn=FF9F0A RSBad=FF453A RSGoodbg=22422A RSWarnbg=4B381A RSBadbg=4B2624 RSButtonStart=268EFF RSButtonEnd=007AFF RSP0=30D158 RSP1=8E8E93 RSP2=BF5AF2 RSP3=FF9F0A RSL0=5E5CE6 RSLI0=5E5CE6 RSL1=FF9F0A RSLI1=FF9F0A RSL2=BF5AF2 RSLI2=BF5AF2 RSL3=40C8E0 RSLI3=40C8E0 RSL4=63E6E2 RSLI4=63E6E2 RSL5=FFD60A RSLI5=FFD60A RST0=30D158 RST1=8E8E93 RST2=BF5AF2 RST3=FF9F0A
vibrant.light RSPaper=FFFFFF RSPanel=F6F7FB RSShade=EDEFF6 RSTop=FAFBFD RSBottom=EFF1F7 RSLine=E3E6EF RSEdge=BABFCA RSInk=0F172A RSMuted=5B6475 RSAccent=1D4ED8 RSSelect=DFE6FA RSGood=008437 RSWarn=B56000 RSBad=DC2626 RSGoodbg=E0F4E8 RSWarnbg=F9EDE0 RSBadbg=FBE5E5 RSButtonStart=3F69DE RSButtonEnd=1D4ED8 RSP0=00D95A RSP1=64748B RSP2=A23BFF RSP3=FFE500 RSL0=2563EB RSLI0=2563EB RSL1=FFE500 RSLI1=A19100 RSL2=E8202A RSLI2=E8202A RSL3=00D95A RSLI3=00A846 RSL4=A23BFF RSLI4=A23BFF RSL5=FF7A00 RSLI5=E66E00 RST0=00A846 RST1=64748B RST2=A23BFF RST3=A19100
vibrant.dark RSPaper=0B0F1A RSPanel=121826 RSShade=18202E RSTop=18202E RSBottom=101522 RSLine=1F2937 RSEdge=444E5B RSInk=F9FAFB RSMuted=9CA3AF RSAccent=3B82F6 RSSelect=19325C RSGood=00E676 RSWarn=FFE500 RSBad=EF4444 RSGoodbg=093A2C RSWarnbg=3C3A15 RSBadbg=391A22 RSButtonStart=3F69DE RSButtonEnd=1D4ED8 RSP0=00F062 RSP1=94A3B8 RSP2=B45CFF RSP3=FFEA00 RSL0=3B82F6 RSLI0=3B82F6 RSL1=FFEA00 RSLI1=FFEA00 RSL2=FF3B3B RSLI2=FF3B3B RSL3=00F062 RSLI3=00F062 RSL4=B45CFF RSLI4=B45CFF RSL5=FF8A1A RSLI5=FF8A1A RST0=00F062 RST1=94A3B8 RST2=B45CFF RST3=FFEA00
forest.light RSPaper=F6F8F4 RSPanel=FFFFFF RSShade=F0F3EE RSTop=FFFFFF RSBottom=F3F6F2 RSLine=DDE5D9 RSEdge=B6C1B5 RSInk=1B2A20 RSMuted=5C6E60 RSAccent=2F6B3A RSSelect=DAE4DA RSGood=2F6B3A RSWarn=9E650A RSBad=D1343F RSGoodbg=DEE7DE RSWarnbg=F0E9D8 RSBadbg=F2E0DE RSButtonStart=4E8158 RSButtonEnd=2F6B3A RSP0=3F8F4E RSP1=9AAEA0 RSP2=B9D33F RSP3=7DB548 RSL0=2F6B3A RSLI0=2F6B3A RSL1=7DB548 RSLI1=6B9B3E RSL2=B9D33F RSLI2=81922C RSL3=2A8C82 RSLI3=2A8C82 RSL4=86C2AC RSLI4=689685 RSL5=4A7FA6 RSLI5=4A7FA6 RST0=3F8F4E RST1=7D8E82 RST2=81922C RST3=6B9B3E
forest.dark RSPaper=1A2424 RSPanel=223030 RSShade=2A3937 RSTop=2B3A38 RSBottom=202C2C RSLine=34443F RSEdge=54645E RSInk=EEF2EC RSMuted=9DB0A8 RSAccent=A8CC00 RSSelect=455619 RSGood=A8CC00 RSWarn=F2C94C RSBad=FF5A5F RSGoodbg=36461D RSWarnbg=45452C RSBadbg=482F30 RSButtonStart=4E8158 RSButtonEnd=2F6B3A RSP0=A8CC00 RSP1=6F857D RSP2=24A89C RSP3=86D8D2 RSL0=F2F862 RSLI0=F2F862 RSL1=86D8D2 RSLI1=86D8D2 RSL2=24A89C RSLI2=24A89C RSL3=A8CC00 RSLI3=A8CC00 RSL4=6FD08C RSLI4=6FD08C RSL5=5CA8C8 RSLI5=5CA8C8 RST0=A8CC00 RST1=6F857D RST2=24A89C RST3=86D8D2
winter.light RSPaper=F5F8FB RSPanel=FFFFFF RSShade=EFF3F7 RSTop=FFFFFF RSBottom=F3F6F9 RSLine=DCE5EE RSEdge=B5C0CC RSInk=14202E RSMuted=5A6B7D RSAccent=1D63C7 RSSelect=D7E3F4 RSGood=2F7D6B RSWarn=95631A RSBad=D1343F RSGoodbg=DDE9EA RSWarnbg=EEE9E1 RSBadbg=F1E0E4 RSButtonStart=3F7ACF RSButtonEnd=1D63C7 RSP0=3E8EDE RSP1=8DACBF RSP2=0B3D91 RSP3=74B9F0 RSL0=1D63C7 RSLI0=1D63C7 RSL1=74B9F0 RSLI1=598FBA RSL2=0B3D91 RSLI2=0B3D91 RSL3=45A1BF RSLI3=4299B5 RSL4=B3DAF7 RSLI4=7791A3 RSL5=5C7FA3 RSLI5=5C7FA3 RST0=3E8EDE RST1=7993A3 RST2=0B3D91 RST3=598FBA
winter.dark RSPaper=0E1621 RSPanel=152131 RSShade=1B2A3C RSTop=1C2A3E RSBottom=131E2C RSLine=22344A RSEdge=42556B RSInk=E6EEF7 RSMuted=8EA3B8 RSAccent=5B9BF0 RSSelect=253E5F RSGood=5FB39E RSWarn=E8B04B RSBad=F05A64 RSGoodbg=1E353A RSWarnbg=3A3529 RSBadbg=3B242E RSButtonStart=3F7ACF RSButtonEnd=1D63C7 RSP0=5B9BF0 RSP1=6F8BA3 RSP2=2F62C4 RSP3=A9D2F8 RSL0=5B9BF0 RSLI0=5B9BF0 RSL1=A9D2F8 RSLI1=A9D2F8 RSL2=2F62C4 RSLI2=2F62C4 RSL3=6EC3DD RSLI3=6EC3DD RSL4=D9ECFC RSLI4=D9ECFC RSL5=7F9FC4 RSLI5=7F9FC4 RST0=5B9BF0 RST1=6F8BA3 RST2=2F62C4 RST3=A9D2F8
pastel.light RSPaper=FFFDFB RSPanel=FFFFFF RSShade=F7F5F9 RSTop=FFFFFF RSBottom=F9F7FA RSLine=EEE9F2 RSEdge=C8C2CD RSInk=2A2633 RSMuted=6E6878 RSAccent=6C5CE7 RSSelect=EAE6F8 RSGood=337F5E RSWarn=97670D RSBad=CE445A RSGoodbg=E8F1EB RSWarnbg=F6EDDF RSBadbg=FAE7E8 RSButtonStart=8274EB RSButtonEnd=6C5CE7 RSP0=7CCBA8 RSP1=C9C3D6 RSP2=CDB5EF RSP3=F7D57E RSL0=9DBFE6 RSLI0=7A93B2 RSL1=F7D57E RSLI1=A38D54 RSL2=CDB5EF RSLI2=9785B0 RSL3=A6DBB4 RSLI3=749A7D RSL4=F8B9A3 RSLI4=B68878 RSL5=9BD9D7 RSLI5=6C9896 RST0=609D82 RST1=938F9D RST2=9785B0 RST3=A38D54
pastel.dark RSPaper=1C1B22 RSPanel=24232C RSShade=2B2A35 RSTop=2C2A36 RSBottom=222129 RSLine=34323F RSEdge=565462 RSInk=F1EFF6 RSMuted=A6A2B3 RSAccent=A99BFF RSSelect=464164 RSGood=8FD1B5 RSWarn=F6DC92 RSBad=FF7A8A RSGoodbg=333F3F RSWarnbg=484238 RSBadbg=492E37 RSButtonStart=8274EB RSButtonEnd=6C5CE7 RSP0=8FD1B5 RSP1=6E6A7C RSP2=CBB4F0 RSP3=F6DC92 RSL0=9EC1EA RSLI0=9EC1EA RSL1=F6DC92 RSLI1=F6DC92 RSL2=CBB4F0 RSLI2=CBB4F0 RSL3=A9DDB6 RSLI3=A9DDB6 RSL4=F7B9A5 RSLI4=F7B9A5 RSL5=9FDAD9 RSLI5=9FDAD9 RST0=8FD1B5 RST1=6E6A7C RST2=CBB4F0 RST3=F6DC92
"""
