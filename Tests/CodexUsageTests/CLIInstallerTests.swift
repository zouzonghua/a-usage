import Foundation
import Testing
@testable import CodexUsageCore

struct CLIInstallerTests {
    private func fixture() throws -> (home: URL, app: URL, helper: URL, installer: CLIInstaller) {
        let home = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        // A space in the bundle path is intentional.
        let app = home.appendingPathComponent("Applications/Test App.app")
        let helper = app.appendingPathComponent("Contents/MacOS/au-core")
        try FileManager.default.createDirectory(at: helper.deletingLastPathComponent(), withIntermediateDirectories: true)
        try Data("#!/bin/sh\nprintf 'hello\\n'\n".utf8).write(to: helper)
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: helper.path)
        return (home, app, helper, CLIInstaller(appURL: app, home: home))
    }

    @Test func installsRunsAndUninstallsBundledExecutable() throws {
        let f = try self.fixture()
        defer { try? FileManager.default.removeItem(at: f.home) }
        #expect(f.installer.state == .available)
        try f.installer.install()
        try f.installer.install() // idempotent
        #expect(f.installer.state == .installed)
        #expect(try FileManager.default.destinationOfSymbolicLink(atPath: f.installer.link.path) == f.helper.path)
        let process = Process()
        let pipe = Pipe()
        process.executableURL = f.installer.link
        process.standardOutput = pipe
        try process.run()
        process.waitUntilExit()
        #expect(process.terminationStatus == 0)
        #expect(String(data: pipe.fileHandleForReading.readDataToEndOfFile(), encoding: .utf8) == "hello\n")

        // Replacing the app at the same path updates the linked CLI.
        try Data("#!/bin/sh\nexit 42\n".utf8).write(to: f.helper, options: .atomic)
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: f.helper.path)
        let updated = Process()
        updated.executableURL = f.installer.link
        try updated.run()
        updated.waitUntilExit()
        #expect(updated.terminationStatus == 42)
        try f.installer.uninstall()
        try f.installer.uninstall()
        #expect(f.installer.state == .available)
        #expect(FileManager.default.isExecutableFile(atPath: f.helper.path))
        #expect(!FileManager.default.fileExists(atPath: f.home.appendingPathComponent(".zshrc").path))
        #expect(!FileManager.default.fileExists(atPath: f.home.appendingPathComponent(".bashrc").path))
    }

    @Test func preservesExistingFilesDirectoriesAndForeignLinks() throws {
        let f = try self.fixture()
        defer { try? FileManager.default.removeItem(at: f.home) }
        let fm = FileManager.default
        try fm.createDirectory(at: f.installer.link.deletingLastPathComponent(), withIntermediateDirectories: true)
        let original = Data("unrelated".utf8)
        try original.write(to: f.installer.link)
        #expect(f.installer.state == .conflict)
        #expect(throws: CLIInstaller.InstallError.conflict) { try f.installer.install() }
        #expect(throws: CLIInstaller.InstallError.conflict) { try f.installer.uninstall() }
        #expect(try Data(contentsOf: f.installer.link) == original)
        try fm.removeItem(at: f.installer.link)

        try fm.createDirectory(at: f.installer.link, withIntermediateDirectories: false)
        #expect(throws: CLIInstaller.InstallError.conflict) { try f.installer.uninstall() }
        #expect(fm.fileExists(atPath: f.installer.link.path))
        try fm.removeItem(at: f.installer.link)

        let missing = f.home.appendingPathComponent("missing")
        try fm.createSymbolicLink(at: f.installer.link, withDestinationURL: missing)
        #expect(f.installer.state == .conflict)
        #expect(throws: CLIInstaller.InstallError.conflict) { try f.installer.install() }
        #expect(throws: CLIInstaller.InstallError.conflict) { try f.installer.uninstall() }
        #expect(try fm.destinationOfSymbolicLink(atPath: f.installer.link.path) == missing.path)
    }

    @Test func rejectsTemporaryAppLocation() throws {
        let f = try self.fixture()
        defer { try? FileManager.default.removeItem(at: f.home) }
        let temporary = f.home.appendingPathComponent("Mounted.app")
        try FileManager.default.moveItem(at: f.app, to: temporary)
        let installer = CLIInstaller(appURL: temporary, home: f.home)
        #expect(installer.state == .unavailable)
        #expect(throws: CLIInstaller.InstallError.unavailable) { try installer.install() }
        #expect(!FileManager.default.fileExists(atPath: installer.link.path))
    }
}
