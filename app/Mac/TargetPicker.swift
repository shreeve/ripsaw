import SwiftUI

struct TargetPicker: View {
    @Bindable var m: Monitor
    @State private var open = false
    @State private var adding = false
    @State private var alias = ""
    @FocusState private var typing: Bool

    var body: some View {
        Button { open.toggle() } label: {
            Image(systemName:"chevron.down")
                .font(.system(size:ui(11),weight:.semibold)).foregroundStyle(Ink.muted)
                .frame(width:ui(32),height:ui(32)).contentShape(Circle())
        }
        .help("Manage targets")
        .accessibilityLabel("Manage targets")
        .disabled(m.busy)
        .popover(isPresented:$open,arrowEdge:.bottom) {
            VStack(alignment:.leading,spacing:ui(9)) {
                HStack {
                    Text("Targets").font(.headline)
                    Spacer()
                    Button { m.reloadTargets() } label: { Image(systemName:"arrow.clockwise") }.help("Reload config.json")
                    Button { adding.toggle(); typing = adding } label: { Image(systemName:"plus") }
                        .help("Add SSH target").accessibilityLabel("Add SSH target")
                }
                Divider()
                Text("Telemetry").font(.subheadline.weight(.semibold))
                Text("Collect while Ripsaw is running, even when viewing another host.")
                    .font(.caption).foregroundStyle(.secondary).fixedSize(horizontal:false,vertical:true)
                ScrollView {
                    VStack(spacing:ui(3)) {
                        ForEach(Array(m.targets.enumerated()),id:\.element.id) { i,t in
                            HStack(spacing:ui(5)) {
                                Button {
                                    open = false
                                    m.switchTo(t)
                                } label: {
                                    HStack {
                                        Image(systemName:t.local ? "desktopcomputer" : "server.rack").frame(width:ui(18))
                                        Text(t.name).lineLimit(1)
                                        if t.alias == m.endpoint.alias { Image(systemName:"checkmark").foregroundStyle(Ink.link) }
                                        Spacer()
                                        if i < 9 { Text("⌘\(i+1)").foregroundStyle(.secondary) }
                                    }.contentShape(Rectangle())
                                }.buttonStyle(.plain).help(t.local ? "This Mac" : t.alias)
                                Toggle("Collect telemetry for " + t.name, isOn:Binding(
                                    get:{ !t.paused }, set:{ m.setPaused(!$0,for:t) }
                                )).labelsHidden().toggleStyle(.switch).controlSize(.small)
                                    .help((t.paused ? "Resume" : "Pause") + " telemetry for " + t.name)
                                if !t.local {
                                    Button { m.editTargets(remove:t) } label: {
                                        Image(systemName:"minus").frame(width:ui(20),height:ui(20))
                                    }.buttonStyle(.borderless).help("Remove \(t.name)").accessibilityLabel("Remove \(t.name)")
                                } else { Color.clear.frame(width:ui(20),height:ui(20)) }
                            }.padding(.horizontal,ui(7)).frame(height:ui(31))
                                .background(t.alias == m.endpoint.alias ? Ink.selected : .clear,in:RoundedRectangle(cornerRadius:ui(7)))
                        }
                    }
                }.frame(height:min(300,CGFloat(m.targets.count)*34))
                if adding {
                    HStack {
                        TextField("SSH alias",text:$alias).textFieldStyle(.roundedBorder).focused($typing).onSubmit { add() }
                        Button("Add") { add() }.disabled(!TargetFile.validAlias(alias))
                    }
                    Text("Active Linux hosts use two read-only SSH streams: one for Ripsaw and one for per-CPU counters.").font(.caption).foregroundStyle(.secondary)
                }
                Divider()
                Button("Connection Settings…") { open = false; m.sheet = .settings }.buttonStyle(.link)
            }.padding(ui(15)).frame(width:ui(325)).foregroundStyle(.primary).presentationBackground(.regularMaterial).buttonStyle(.automatic).modifier(KeyboardFocusRings())
        }
    }
    func add() {
        if m.editTargets(add:alias) { alias = ""; adding = false }
    }
}

/// macOS can focus the first button when the window becomes key. Show focus
/// indicators for keyboard navigation, without drawing them on mouse clicks.
struct KeyboardFocusRings: ViewModifier {
    @State private var keyboard = false
    @State private var monitor: Any?
    @Environment(\.accessibilityVoiceOverEnabled) private var voiceOver
    func body(content: Content) -> some View {
        content
            .focusEffectDisabled(!keyboard && !voiceOver)
            .onAppear {
                guard monitor == nil else { return }
                monitor = NSEvent.addLocalMonitorForEvents(matching:[.keyDown,.leftMouseDown,.rightMouseDown]) { event in
                    if event.type != .keyDown { keyboard = false }
                    else if event.keyCode == 48 || (123...126).contains(event.keyCode) { keyboard = true }
                    return event
                }
            }
            .onDisappear {
                if let monitor { NSEvent.removeMonitor(monitor) }
                monitor = nil
            }
    }
}
