import Foundation
import XCTest
@testable import RipsawCore

final class TargetTests: XCTestCase {
    func temporaryConfig() -> TargetFile {
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        addTeardownBlock { try? FileManager.default.removeItem(at:dir) }
        return TargetFile(url:dir.appendingPathComponent("config.json"))
    }

    func testTargetOrderAndPersistence() throws {
        var file = temporaryConfig()
        try file.load()
        XCTAssertEqual(file.targets,[.thisMac])
        try file.change(add:"build")
        try file.change(add:"test-2")
        XCTAssertThrowsError(try file.change(add:"BUILD"))
        XCTAssertThrowsError(try file.change(add:"-x"))
        var other = TargetFile(url:file.url)
        try other.load()
        XCTAssertEqual(other.targets.map(\.alias),["","build","test-2"])
        try other.change(remove:other.targets[1])
        XCTAssertThrowsError(try file.change(add:"third"))
        try file.load()
        XCTAssertEqual(file.targets.map(\.alias),["","test-2"])
        try file.change(remove:file.targets[0])
        XCTAssertTrue(file.targets[0].local)
    }

    func testKeepUnknownSettingsAndRejectCorruptFiles() throws {
        var file = temporaryConfig()
        try file.load()
        try file.change(add:"old")
        let json = #"{"ui":42,"targets":[{"name":"laptop","local":true},{"name":"CI","ssh":"build","custom":1}]}"#
        try Data(json.utf8).write(to:file.url)
        try file.load()
        try file.change(add:"test")
        let root = try JSONSerialization.jsonObject(with:Data(contentsOf:file.url)) as? [String:Any]
        XCTAssertEqual(root?["ui"] as? Int,42)
        XCTAssertEqual((root?["targets"] as? [[String:Any]])?[1]["custom"] as? Int,1)
        let bad = Data("{broken".utf8)
        try bad.write(to:file.url)
        XCTAssertThrowsError(try file.load())
        XCTAssertThrowsError(try file.change(add:"test2"))
        XCTAssertEqual(try Data(contentsOf:file.url),bad)
    }
    func testTelemetrySettingsSurviveReloadAndPreserveTargetOrder() throws {
        var file = temporaryConfig()
        try file.load()
        try file.setPaused(true,for:.thisMac)
        try file.change(add:"builder-a")
        try file.change(add:"builder-b")
        try file.setPaused(true,for:file.targets[1])
        var other = TargetFile(url:file.url)
        try other.load()
        XCTAssertEqual(other.targets.map(\.alias),["","builder-a","builder-b"])
        XCTAssertEqual(other.targets.map(\.paused),[true,true,false])
        try other.setPaused(false,for:other.targets[1])
        XCTAssertThrowsError(try file.setPaused(false,for:file.targets[0]))
        try file.load()
        XCTAssertEqual(file.targets.map(\.paused),[true,false,false])
    }

    func testInactiveTargetsStayOffUntilResumed() throws {
        var file = temporaryConfig()
        try file.load()
        try file.change(add:"builder")
        let json = #"{"targets":[{"ssh":"builder","active":false,"meta":123},{"ssh":"other","inactive":true}]}"#
        try Data(json.utf8).write(to:file.url)
        try file.load()
        XCTAssertEqual(file.targets.map(\.paused),[false,true,true])
        try file.setPaused(false,for:file.targets[1])
        XCTAssertEqual(file.targets.map(\.paused),[false,false,true])
        let root = try JSONSerialization.jsonObject(with:Data(contentsOf:file.url)) as? [String:Any]
        let rows = try XCTUnwrap(root?["targets"] as? [[String:Any]])
        XCTAssertEqual(rows[1]["active"] as? Bool,true)
        XCTAssertEqual(rows[1]["meta"] as? Int,123)
    }
}
