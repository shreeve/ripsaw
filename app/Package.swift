// swift-tools-version: 5.9
import PackageDescription
let package = Package(name: "RipsawCore", platforms: [.macOS(.v14)], targets: [
    .target(name: "RipsawCore", path: "Core"),
    .testTarget(name: "RipsawTests", dependencies: ["RipsawCore"], path: "Tests")
])
