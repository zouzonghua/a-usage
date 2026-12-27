import Foundation
import Testing
@testable import CodexUsageCore

struct GoUsageBridgeTests {
    @Test func mapsStructuredUsageWithoutPuttingCredentialsInArguments() async throws {
        let fixture = try makeHelper(#"""
        test "$#" = 1 && test "$1" = "__bridge" || exit 1
        IFS= read -r input || test -n "$input"
        case "$input" in *'"accessToken":"fixture-token"'*) ;; *) exit 2 ;; esac
        case "$input" in
          *'"operation":"usage"'*)
            printf '%s' '{"result":{"planType":"pro","primary":{"remainingPercent":75,"resetAt":"2027-01-01T00:00:00Z"},"credits":12.5}}' ;;
          *'"operation":"resetCredits"'*)
            printf '%s' '{"result":{"availableCount":2,"nextExpiry":"2027-01-02T00:00:00Z"}}' ;;
          *'"operation":"subscriptionExpiry"'*)
            printf '%s' '{"result":"2027-02-01T00:00:00.123Z"}' ;;
          *) exit 3 ;;
        esac
        """#)
        defer { try? FileManager.default.removeItem(at: fixture.deletingLastPathComponent()) }
        let bridge = GoUsageBridge(executable: fixture)
        let credentials = CodexCredentials(accessToken: "fixture-token", accountID: "fixture", email: "test@example.test")
        let base = try #require(URL(string: "https://chatgpt.com/backend-api"))
        let usage = try await bridge.fetchUsage(credentials: credentials, baseURL: base)
        #expect(usage.planType == "pro")
        #expect(usage.primary?.remainingPercent == 75)
        #expect(usage.credits == 12.5)
        let resets = try await bridge.fetchResetCredits(credentials: credentials, baseURL: base)
        #expect(resets.availableCount == 2)
        #expect(resets.nextExpiry != nil)
        let expires = try await bridge.fetchSubscriptionExpiry(credentials: credentials, baseURL: base)
        #expect(expires > Date(timeIntervalSince1970: 0))
    }

    @Test func translates401ForExistingRenewalCoordinator() async throws {
        let fixture = try makeHelper(#"""
        cat >/dev/null
        printf '%s' '{"error":{"kind":"http","status":401}}'
        """#)
        defer { try? FileManager.default.removeItem(at: fixture.deletingLastPathComponent()) }
        let bridge = GoUsageBridge(executable: fixture)
        let credentials = CodexCredentials(accessToken: "fixture-token", accountID: "fixture", email: nil)
        let base = try #require(URL(string: "https://chatgpt.com/backend-api"))
        await #expect(throws: CodexUsageError.unauthorized) {
            try await bridge.fetchUsage(credentials: credentials, baseURL: base)
        }
    }

    @Test func delegatesStagedAuthAndAccountCommands() async throws {
        let fixture = try makeHelper(#"""
        test "$#" = 1 && test "$1" = "__bridge" || exit 1
        IFS= read -r input || test -n "$input"
        case "$input" in
          *'"operation":"authRefresh"'*|*'"operation":"authLogin"'*)
            printf '%s' '{"result":true}' ;;
          *'"operation":"accountSwitch"'*|*'"operation":"accountReplace"'*)
            printf '%s' '{"result":{"id":"system","email":"fixture@example.test","accountID":"fixture","homePath":"/fixture","source":"system"}}' ;;
          *'"operation":"agyImport"'*|*'"operation":"agySwitch"'*)
            printf '%s' '{"result":"fixture"}' ;;
          *'"operation":"accountRemove"'*|*'"operation":"agyRemove"'*)
            printf '%s' '{"result":true}' ;;
          *'"operation":"agyStatus"'*)
            printf '%s' '{"result":{"windows":[{"label":"Weekly","remainingPercent":50}]}}' ;;
          *'"operation":"accountImport"'*)
            printf '%s' '{"error":{"kind":"legacyIncompatible"}}' ;;
          *) exit 2 ;;
        esac
        """#)
        defer { try? FileManager.default.removeItem(at: fixture.deletingLastPathComponent()) }
        let bridge = GoUsageBridge(executable: fixture)
        let home = URL(fileURLWithPath: "/fixture-staging")
        try await bridge.authenticate(executable: URL(fileURLWithPath: "/fixture/bin/codex"),
                                      stagingHome: home, refreshing: true, timeout: 30)
        let switched = try await bridge.switchAccount(id: "fixture", expectedCredentials: Data("test".utf8))
        #expect(switched.source == .system)
        #expect(switched.email == "fixture@example.test")
        let replaced = try await bridge.replaceAccount(id: "system", stagingHome: home,
                                                       expectedCredentials: Data("test".utf8))
        #expect(replaced.id == "system")
        let agyID = try await bridge.mutateAntigravity(id: nil, expectedToken: Data("test".utf8))
        #expect(agyID == "fixture")
        let agy = try await bridge.fetchAntigravity(id: "system", executable: URL(fileURLWithPath: "/fixture/agy"),
                                                    expectedToken: Data("test".utf8))
        #expect(agy.windows.first?.remainingPercent == 50)
        try await bridge.removeAccount(id: "fixture", provider: .antigravity, expected: Data("test".utf8))
        await #expect(throws: SharedAccountBridgeError.incompatibleLayout) {
            try await bridge.importAccount(stagingHome: home, expectedSystemCredentials: nil)
        }
    }

    @Test func actualBundledHelperDecodesAntigravityFixture() async throws {
        guard let path = ProcessInfo.processInfo.environment["CU_TEST_HELPER_PATH"] else { return }
        let bridge = GoUsageBridge(executable: URL(fileURLWithPath: path))
        let data = Data(#"{"status":"SUCCESS","command":{"data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"5h","remaining_fraction":0.75,"reset_time":"2027-01-01T00:00:00Z"},{"window":"weekly","remaining_fraction":0.5,"reset_time":"invalid"}]}]}}}"#.utf8)
        let value = try await bridge.decodeAntigravityUsage(data)
        #expect(value.windows.count == 2)
        #expect(value.windows.first?.label == "5-hour")
        #expect(value.windows.first?.remainingPercent == 75)
        #expect(value.windows.last?.resetAt == nil)
    }

    private func makeHelper(_ script: String) throws -> URL {
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        let url = dir.appendingPathComponent("cu-core")
        try ("#!/bin/sh\nset -eu\n" + script + "\n").write(to: url, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: url.path)
        return url
    }
}
