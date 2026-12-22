import AppKit
import Combine
import Sparkle
import SwiftUI

/// Sparkle updates the app in place from the appcast each release publishes.
/// The updater runs only in a release build that carries the real public key:
/// a Debug build, or one packaged without the key, shows the menu item disabled.
///
/// `ripsaw update` also replaces the app, even while it is open. The open copy
/// is then the old release, and Sparkle would offer it the version already on
/// disk (once, that install failed). So check the disk before Sparkle does.
@MainActor
final class Updates: NSObject, ObservableObject, SPUUpdaterDelegate {
    private var controller: SPUStandardUpdaterController?
    @Published private(set) var canCheck = false
    /// The version on disk, once it is not the one running.
    @Published private(set) var replacement: String?
    private var watches = Set<AnyCancellable>()
    // Bundle caches Info.plist, so this stays the running version.
    private let running = Bundle.main.object(forInfoDictionaryKey:"CFBundleShortVersionString") as? String

    static var configured: Bool {
        #if DEBUG
        return false
        #else
        let key = Bundle.main.object(forInfoDictionaryKey:"SUPublicEDKey") as? String ?? ""
        return key.count == 44 && !key.hasPrefix("RIPSAW_")
        #endif
    }

    override init() {
        super.init()
        NotificationCenter.default.publisher(for:NSApplication.didBecomeActiveNotification)
            .sink { [weak self] _ in self?.lookOnDisk() }.store(in:&watches)
        Timer.publish(every:60,tolerance:10,on:.main,in:.common).autoconnect()
            .sink { [weak self] _ in self?.lookOnDisk() }.store(in:&watches)
        guard Self.configured else { return }
        let c = SPUStandardUpdaterController(startingUpdater:true,updaterDelegate:self,userDriverDelegate:nil)
        controller = c
        c.updater.publisher(for:\.canCheckForUpdates).receive(on:RunLoop.main)
            .sink { [weak self] in self?.canCheck = $0 }.store(in:&watches)
    }

    func check() {
        lookOnDisk()
        if replacement == nil { controller?.checkForUpdates(nil) }
    }

    /// Stops Sparkle's scheduled checks too. The window says what to do instead.
    func updater(_ updater: SPUUpdater,mayPerform updateCheck: SPUUpdateCheck) throws {
        lookOnDisk()
        if let v = replacement {
            throw NSError(domain:"com.shreeve.ripsaw",code:1,userInfo:[NSLocalizedDescriptionKey:
                "Ripsaw \(v) is already installed. Relaunch Ripsaw to use it."])
        }
    }

    /// Not through Bundle, which would answer from its cache.
    private func lookOnDisk() {
        let plist = Bundle.main.bundleURL.appendingPathComponent("Contents/Info.plist")
        guard let running, let data = try? Data(contentsOf:plist),
              let info = try? PropertyListSerialization.propertyList(from:data,format:nil) as? [String:Any],
              let disk = info["CFBundleShortVersionString"] as? String else { return }
        let now = disk == running ? nil : disk
        if replacement != now { replacement = now }
    }

    /// Quit, then open the copy on disk once this process is gone.
    func relaunch() {
        let p = Process()
        p.executableURL = URL(fileURLWithPath:"/bin/sh")
        p.arguments = ["-c","i=0; while kill -0 $1 2>/dev/null; do i=$((i+1)); [ $i -gt 150 ] && exit; sleep 0.2; done; exec /usr/bin/open \"$2\"",
                       "sh",String(ProcessInfo.processInfo.processIdentifier),Bundle.main.bundlePath]
        p.standardInput = FileHandle.nullDevice
        p.standardOutput = FileHandle.nullDevice
        p.standardError = FileHandle.nullDevice
        guard (try? p.run()) != nil else { return }
        NSApp.terminate(nil)
    }

    /// Sparkle replaces only the app. When the app is newer than the installed
    /// command-line tool, bring the CLI and the local pool up to the same release.
    static func catchUpCLI(_ executable: String) {
        guard configured,
              let app = Bundle.main.object(forInfoDictionaryKey:"CFBundleShortVersionString") as? String,
              FileManager.default.isExecutableFile(atPath:executable) else { return }
        Task.detached(priority:.utility) {
            guard let cli = release(executable), newer(app,than:cli) else { return }
            let p = Process()
            p.executableURL = URL(fileURLWithPath:executable)
            p.arguments = ["update","--cli-only"]
            p.standardInput = FileHandle.nullDevice
            p.standardOutput = FileHandle.nullDevice
            p.standardError = FileHandle.nullDevice
            try? p.run()
            p.waitUntilExit()
        }
    }

    /// The "Release vX.Y.Z" line of `ripsaw version`, without the v.
    nonisolated static func release(_ executable: String) -> String? {
        let p = Process(), out = Pipe()
        p.executableURL = URL(fileURLWithPath:executable)
        p.arguments = ["version"]
        p.standardInput = FileHandle.nullDevice
        p.standardOutput = out
        p.standardError = FileHandle.nullDevice
        guard (try? p.run()) != nil else { return nil }
        let data = out.fileHandleForReading.readDataToEndOfFile()
        p.waitUntilExit()
        return releaseLine(String(decoding:data,as:UTF8.self))
    }

    nonisolated static func releaseLine(_ text: String) -> String? {
        for line in text.split(separator:"\n") where line.hasPrefix("Release v") {
            return String(line.dropFirst("Release v".count)).trimmingCharacters(in:.whitespaces)
        }
        return nil
    }

    /// Dotted numeric comparison: 0.2.10 is newer than 0.2.9.
    nonisolated static func newer(_ a: String,than b: String) -> Bool {
        let x = a.split(separator:".").map { Int($0) ?? 0 }, y = b.split(separator:".").map { Int($0) ?? 0 }
        for i in 0..<max(x.count,y.count) {
            let l = i < x.count ? x[i] : 0, r = i < y.count ? y[i] : 0
            if l != r { return l > r }
        }
        return false
    }
}

/// A strip under the header, shown while an older copy than the one on disk runs.
struct RelaunchBar: View {
    @ObservedObject var updates: Updates
    var body: some View {
        if let v = updates.replacement {
            HStack(spacing:ui(10)) {
                Image(systemName:"arrow.triangle.2.circlepath").foregroundStyle(themed("RSAccent"))
                Text("Ripsaw was updated to \(v).").fontWeight(.medium)
                Text("Relaunch to use it. Your runs keep going.").foregroundStyle(Ink.muted)
                Spacer(minLength:ui(8))
                Button("Relaunch") { updates.relaunch() }.buttonStyle(Pill(primary:true))
            }
            .lineLimit(1).padding(.horizontal,ui(22)).padding(.vertical,ui(8))
            .background(Ink.selected).overlay(alignment:.bottom) { Ink.line.frame(height:ui(1)) }
        }
    }
}
