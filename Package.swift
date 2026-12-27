// swift-tools-version: 6.0
import PackageDescription

var products: [Product] = []
var targets: [Target] = [
    .target(name: "CodexUsageCore"),
    .testTarget(name: "CodexUsageTests", dependencies: ["CodexUsageCore"]),
]

#if os(macOS)
products.append(.executable(name: "CodexUsage", targets: ["CodexUsage"]))
targets.append(.executableTarget(name: "CodexUsage", dependencies: ["CodexUsageCore"]))
#endif

let package = Package(
    name: "agent-usage",
    platforms: [.macOS(.v14)],
    products: products,
    targets: targets)
