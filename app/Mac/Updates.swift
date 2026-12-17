import AppKit
import Combine
import Sparkle

/// Sparkle updates the app in place from the appcast each release publishes.
/// The updater runs only in a release build that carries the real public key:
/// a Debug build, or one packaged without the key, shows the menu item disabled.
@MainActor
final class Updates: ObservableObject {
    private let controller: SPUStandardUpdaterController?
    @Published private(set) var canCheck = false
    private var watch: AnyCancellable?

    static var configured: Bool {
        #if DEBUG
        return false
        #else
        let key = Bundle.main.object(forInfoDictionaryKey:"SUPublicEDKey") as? String ?? ""
        return key.count == 44 && !key.hasPrefix("RIPSAW_")
        #endif
    }

    init() {
        guard Self.configured else { controller = nil; return }
        let c = SPUStandardUpdaterController(startingUpdater:true,updaterDelegate:nil,userDriverDelegate:nil)
        controller = c
        watch = c.updater.publisher(for:\.canCheckForUpdates).receive(on:RunLoop.main).sink { [weak self] in self?.canCheck = $0 }
    }

    func check() { controller?.checkForUpdates(nil) }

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
