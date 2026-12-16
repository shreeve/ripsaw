import Foundation

struct SystemTarget: Equatable, Identifiable {
    var name: String
    var alias: String
    var paused = false
    var id: String { alias.lowercased() }
    var local: Bool { alias.isEmpty }
    static let thisMac = SystemTarget(name: "This Mac", alias: "")
}

/// Ordering is the shortcut assignment. Only change the requested entry in the
/// shared file, retaining fields owned by other clients or future versions.
struct TargetFile {
    var url = FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent(".config/ripsaw/config.json")
    private var original: Data?
    private var document: [String:Any] = [:]
    private var entries: [[String:Any]] = []
    private(set) var targets = [SystemTarget.thisMac]

    init(url: URL? = nil) { if let url { self.url = url } }

    static func validAlias(_ name: String) -> Bool {
        let allowed = CharacterSet(charactersIn:"abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-")
        return !name.isEmpty && name.first != "-" && name.utf8.count <= 253 &&
            name.unicodeScalars.allSatisfy(allowed.contains)
    }

    private func data() throws -> Data? {
        do { return try Data(contentsOf:url) }
        catch let error as CocoaError where error.code == .fileReadNoSuchFile { return nil }
    }

    mutating func load() throws {
        let bytes = try data()
        let invalid = MonitorError.failure("Check the targets in \(url.path). Use unique names, one local Mac first and a valid SSH alias for each remote.")
        guard let root = try JSONSerialization.jsonObject(with:bytes ?? Data("{}".utf8)) as? [String:Any],
              var rows = (root["targets"] ?? [[String:Any]]()) as? [[String:Any]] else { throw invalid }
        if rows.first?["local"] as? Bool != true { rows.insert(["name":"This Mac","local":true],at:0) }
        var list: [SystemTarget] = []
        for (index,row) in rows.enumerated() {
            let alias = row["ssh"] as? String ?? ""
            let name = (row["name"] as? String ?? alias).trimmingCharacters(in:.whitespacesAndNewlines)
            guard !name.isEmpty, !name.contains(where: { $0.isNewline }),
                  index == 0 ? row["ssh"] == nil : (row["local"] as? Bool != true && Self.validAlias(alias)),
                  !list.contains(where:{ $0.id == alias.lowercased() || $0.name.lowercased() == name.lowercased() })
            else { throw invalid }
            let paused = row["paused"] as? Bool == true || row["active"] as? Bool == false ||
                row["inactive"] as? Bool == true
            list.append(SystemTarget(name:name,alias:alias,paused:paused))
        }
        original = bytes
        document = root
        entries = rows
        targets = list
    }

    mutating func change(add: String? = nil, remove: SystemTarget? = nil) throws {
        var rows = entries
        if let alias = add {
            guard Self.validAlias(alias), !targets.contains(where: { $0.id == alias.lowercased() || $0.name.lowercased() == alias.lowercased() })
            else { throw MonitorError.failure("Enter a new SSH alias without spaces or options.") }
            rows.append(["name":alias, "ssh":alias])
        } else if let target = remove, !target.local, let index = targets.firstIndex(of:target) {
            rows.remove(at:index)
        } else { return }
        try save(rows)
    }

    mutating func setPaused(_ paused:Bool, for target:SystemTarget) throws {
        guard let index = targets.firstIndex(where:{ $0.id == target.id }) else {
            throw MonitorError.failure("Reload targets before editing.")
        }
        var rows = entries
        rows[index]["paused"] = paused
        if rows[index]["active"] != nil { rows[index]["active"] = !paused }
        if rows[index]["inactive"] != nil { rows[index]["inactive"] = paused }
        try save(rows)
    }

    private mutating func save(_ rows:[[String:Any]]) throws {
        guard try data() == original else { throw MonitorError.failure("Config changed on disk. Reload targets before editing.") }
        var root = document
        root["targets"] = rows
        let bytes = try JSONSerialization.data(withJSONObject:root,options:[.prettyPrinted,.sortedKeys,.withoutEscapingSlashes])
        try FileManager.default.createDirectory(at:url.deletingLastPathComponent(),withIntermediateDirectories:true,
                                                attributes:[.posixPermissions:0o700])
        try (bytes + Data([10])).write(to:url,options:.atomic)
        try FileManager.default.setAttributes([.posixPermissions:0o600],ofItemAtPath:url.path)
        try load()
    }
}
