// swift-tools-version:5.9

// Scout: a macOS browser whose pages scout loads, runs and paints, and
// whose window composites and scrolls them on the GPU. The engine is a C
// archive built from bridge/ by `task engine`.

import Foundation
import PackageDescription

let root = URL(fileURLWithPath: #filePath).deletingLastPathComponent().path

let package = Package(
    name: "Scout",
    platforms: [.macOS(.v14)],
    targets: [
        .target(
            name: "ScoutEngine",
            path: "Sources/ScoutEngine",
            linkerSettings: [
                .unsafeFlags(["-L\(root)/build/engine"]),
                .linkedLibrary("scoutengine"),
                .linkedLibrary("resolv"),
                .linkedFramework("CoreFoundation"),
                .linkedFramework("Security"),
            ]
        ),
        .executableTarget(
            name: "Scout",
            dependencies: ["ScoutEngine"],
            path: "Sources/Scout",
            linkerSettings: [
                .linkedFramework("AppKit"),
                .linkedFramework("QuartzCore"),
                .linkedFramework("Accelerate"),
                .linkedFramework("WebKit"),
                .linkedFramework("AVFoundation"),
                .linkedFramework("CoreMedia"),
                .linkedFramework("AudioToolbox"),
                .linkedFramework("VideoToolbox"),
            ]
        ),
    ],
    swiftLanguageVersions: [.v5]
)
