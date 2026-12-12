// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "RuntimeProtocol",
    platforms: [.iOS(.v17), .macOS(.v14)],
    products: [
        .library(name: "RuntimeProtocol", targets: ["RuntimeProtocol"]),
        .library(name: "RuntimeClient", targets: ["RuntimeClient"])
    ],
    targets: [
        .target(name: "RuntimeProtocol"),
        .target(name: "RuntimeClient", dependencies: ["RuntimeProtocol"]),
        .testTarget(
            name: "RuntimeProtocolTests",
            dependencies: ["RuntimeProtocol"],
            resources: [.copy("Fixtures/wire.json")]
        ),
        .testTarget(name: "RuntimeClientTests", dependencies: ["RuntimeClient"])
    ],
    swiftLanguageModes: [.v6]
)
