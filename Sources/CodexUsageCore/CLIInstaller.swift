import Foundation
#if canImport(Darwin)
import Darwin
#elseif canImport(Glibc)
import Glibc
#endif

/// A user-owned link to the executable already shipped in the app bundle.
/// Never modify the bundle, replace another command, or edit shell files.
public struct CLIInstaller {
    public enum State: Equatable {
        case available
        case installed
        case conflict
        case unavailable
    }

    public enum InstallError: Error, Equatable {
        case conflict
        case unavailable
    }

    private let appURL: URL
    private let home: URL
    private let fileManager: FileManager

    public init(appURL: URL, home: URL = FileManager.default.homeDirectoryForCurrentUser,
                fileManager: FileManager = .default) {
        self.appURL = appURL.standardizedFileURL
        self.home = home.standardizedFileURL
        self.fileManager = fileManager
    }

    private var helper: URL {
        self.appURL.appendingPathComponent("Contents/MacOS/au-core")
    }

    public var link: URL {
        self.home.appendingPathComponent(".local/bin/au")
    }

    private var canInstall: Bool {
        let parent = self.appURL.deletingLastPathComponent().path
        let userApplications = self.home.appendingPathComponent("Applications").path
        // An app opened from its disk image or App Translocation is temporary.
        return self.appURL.pathExtension == "app" &&
            (parent == "/Applications" || parent == userApplications) &&
            self.fileManager.isExecutableFile(atPath: self.helper.path)
    }

    private var pointsToHelper: Bool {
        guard let target = try? self.fileManager.destinationOfSymbolicLink(atPath: self.link.path) else {
            return false
        }
        return target == self.helper.path
    }

    public var state: State {
        if self.pointsToHelper { return .installed }
        // destinationOfSymbolicLink detects dangling links as well.
        if (try? self.fileManager.destinationOfSymbolicLink(atPath: self.link.path)) != nil ||
            (try? self.fileManager.attributesOfItem(atPath: self.link.path)) != nil ||
            self.fileManager.fileExists(atPath: self.link.path) {
            return .conflict
        }
        return self.canInstall ? .available : .unavailable
    }

    public func install() throws {
        switch self.state {
        case .installed: return
        case .conflict: throw InstallError.conflict
        case .unavailable: throw InstallError.unavailable
        case .available: break
        }
        try self.fileManager.createDirectory(at: self.link.deletingLastPathComponent(), withIntermediateDirectories: true)
        // The OS rejects this if anything has appeared at the destination.
        try self.fileManager.createSymbolicLink(at: self.link, withDestinationURL: self.helper)
    }

    public func uninstall() throws {
        guard self.pointsToHelper else {
            if self.state == .conflict { throw InstallError.conflict }
            return
        }
        // unlink removes only a directory entry, never a directory recursively.
        guard self.link.path.withCString({ unlink($0) }) == 0 else {
            throw POSIXError(POSIXErrorCode(rawValue: errno) ?? .EIO)
        }
    }
}
