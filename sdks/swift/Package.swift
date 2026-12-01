// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Argos",
    // macOS lets the tests run on a development machine; it is not a supported platform.
    platforms: [.iOS(.v15), .macOS(.v12)],
    products: [.library(name: "Argos", targets: ["Argos"])],
    targets: [
        .target(name: "Argos"),
        .testTarget(name: "ArgosTests", dependencies: ["Argos"])
    ]
)
