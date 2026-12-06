// swift-tools-version:5.9
import PackageDescription

let package = Package(
    name: "NexCompanion",
    platforms: [
        .macOS(.v13)
    ],
    products: [
        .executable(name: "NexCompanion", targets: ["NexCompanion"])
    ],
    targets: [
        .executableTarget(
            name: "NexCompanion",
            path: "Sources/NexCompanion"
        )
    ]
)
