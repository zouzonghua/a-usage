import Foundation

/// The native app calls the bundled read-only Go helper over one JSON message.
/// Credentials travel through a private pipe, never arguments or environment.
enum SharedAccountBridgeError: Error, Equatable { case incompatibleLayout }

struct GoUsageBridge: Sendable {
    let executable: URL

    private struct Request: Encodable {
        let operation: String
        let accessToken: String?
        let accountID: String?
        let baseURL: String?
        let payload: Data?
        var stagingHome: String? = nil
        var executable: String? = nil
        var timeoutMillis: Int64? = nil
        var profileID: String? = nil
    }

    private struct Failure: Decodable {
        let kind: String
        let status: Int?
    }

    private struct Envelope<Value: Decodable>: Decodable {
        let result: Value?
        let error: Failure?
    }

    private struct Window: Decodable {
        let remainingPercent: Int
        let resetAt: Date?
        var rateWindow: CodexRateWindow {
            CodexRateWindow(usedPercent: 100 - remainingPercent, resetAt: resetAt)
        }
    }

    private struct Usage: Decodable {
        let planType: String?
        let primary: Window?
        let secondary: Window?
        let credits: Double?
    }

    private struct ResetCredits: Decodable {
        let availableCount: Int
        let nextExpiry: Date?
    }

    func fetchUsage(credentials: CodexCredentials, baseURL: URL) async throws -> CodexUsage {
        let value: Usage = try await request("usage", credentials: credentials, baseURL: baseURL)
        return CodexUsage(planType: value.planType, primary: value.primary?.rateWindow,
                          secondary: value.secondary?.rateWindow, credits: value.credits, resetCredits: nil)
    }

    func fetchResetCredits(credentials: CodexCredentials, baseURL: URL) async throws -> CodexResetCreditSummary {
        let value: ResetCredits = try await request("resetCredits", credentials: credentials, baseURL: baseURL)
        return CodexResetCreditSummary(availableCount: value.availableCount, nextExpiry: value.nextExpiry)
    }

    func fetchSubscriptionExpiry(credentials: CodexCredentials, baseURL: URL) async throws -> Date {
        try await request("subscriptionExpiry", credentials: credentials, baseURL: baseURL)
    }

    private struct AGYUsage: Decodable {
        let windows: [ProviderQuotaWindow]
    }

    func decodeAntigravityUsage(_ data: Data) async throws -> AntigravityUsage {
        let value: AGYUsage = try await send(Request(operation: "antigravityUsage", accessToken: nil,
                                                     accountID: nil, baseURL: nil, payload: data))
        return AntigravityUsage(windows: value.windows)
    }

    func fetchAntigravity(id: String, executable: URL, expectedToken: Data) async throws -> AntigravityUsage {
        var request = Request(operation: "agyStatus", accessToken: nil, accountID: nil,
                              baseURL: nil, payload: expectedToken)
        request.profileID = id
        request.executable = executable.path
        let value: AGYUsage = try await send(request)
        return AntigravityUsage(windows: value.windows)
    }

    func authenticate(executable: URL, stagingHome: URL, refreshing: Bool, timeout: TimeInterval) async throws {
        var request = Request(operation: refreshing ? "authRefresh" : "authLogin",
                              accessToken: nil, accountID: nil, baseURL: nil, payload: nil)
        request.stagingHome = stagingHome.path
        request.executable = executable.path
        request.timeoutMillis = Int64(max(1, min(timeout * 1000, 300_000)))
        let result: Bool = try await send(request)
        guard result else { throw CodexUsageError.authenticationUnavailable }
    }

    func switchAccount(id: String, expectedCredentials: Data) async throws -> CodexAccount {
        var request = Request(operation: "accountSwitch", accessToken: nil, accountID: nil,
                              baseURL: nil, payload: expectedCredentials)
        request.profileID = id
        return try await send(request, cancellable: false)
    }

    func importAccount(stagingHome: URL, expectedSystemCredentials: Data?) async throws -> CodexAccount {
        var request = Request(operation: "accountImport", accessToken: nil, accountID: nil,
                              baseURL: nil, payload: expectedSystemCredentials)
        request.stagingHome = stagingHome.path
        return try await send(request, cancellable: false)
    }

    func replaceAccount(id: String, stagingHome: URL, expectedCredentials: Data) async throws -> CodexAccount {
        var request = Request(operation: "accountReplace", accessToken: nil, accountID: nil,
                              baseURL: nil, payload: expectedCredentials)
        request.stagingHome = stagingHome.path
        request.profileID = id
        return try await send(request, cancellable: false)
    }

    func mutateAntigravity(id: String?, expectedToken: Data) async throws -> String {
        var request = Request(operation: id == nil ? "agyImport" : "agySwitch", accessToken: nil,
                              accountID: nil, baseURL: nil, payload: expectedToken)
        request.profileID = id
        return try await send(request, cancellable: false)
    }

    func removeAccount(id: String, provider: UsageProvider, expected: Data) async throws {
        var request = Request(operation: provider == .codex ? "accountRemove" : "agyRemove",
                              accessToken: nil, accountID: nil, baseURL: nil, payload: expected)
        request.profileID = id
        let result: Bool = try await send(request, cancellable: false)
        guard result else { throw CodexUsageError.credentialsChanged }
    }

    private func request<Value: Decodable>(
        _ operation: String, credentials: CodexCredentials, baseURL: URL
    ) async throws -> Value {
        try await send(Request(operation: operation, accessToken: credentials.accessToken,
                               accountID: credentials.accountID ?? "", baseURL: baseURL.absoluteString, payload: nil))
    }

    private func send<Value: Decodable>(_ request: Request, cancellable: Bool = true) async throws -> Value {
        try Task.checkCancellation()
        let data = try JSONEncoder().encode(request)
        let invocation = BridgeInvocation(executable: executable)
        let task = Task.detached(priority: .utility) { try invocation.run(data) }
        let output: Data
        if cancellable {
            output = try await withTaskCancellationHandler {
                try await task.value
            } onCancel: {
                invocation.cancel()
                task.cancel()
            }
            try Task.checkCancellation()
        } else {
            // Once a credential commit begins, let it finish and report its
            // real outcome instead of terminating between file operations.
            output = try await task.value
        }
        let decoder = JSONDecoder()
        decoder.dateDecodingStrategy = .custom { decoder in
            let value = try decoder.singleValueContainer().decode(String.self)
            let fractional = ISO8601DateFormatter()
            fractional.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
            if let date = fractional.date(from: value) ?? ISO8601DateFormatter().date(from: value) {
                return date
            }
            throw CodexUsageError.invalidResponse
        }
        let response: Envelope<Value>
        do {
            response = try decoder.decode(Envelope<Value>.self, from: output)
        } catch {
            throw CodexUsageError.invalidResponse
        }
        if let error = response.error {
            switch (error.kind, error.status) {
            case ("http", 401), ("unauthorized", _): throw CodexUsageError.unauthorized
            case ("http", 403): throw CodexUsageError.forbidden
            case ("http", let status?): throw CodexUsageError.server(status)
            case ("network", _): throw CodexUsageError.network("Could not reach the quota service.")
            case ("timeout", _): throw CodexUsageError.operationTimedOut
            case ("cancelled", _): throw CancellationError()
            case ("authUnavailable", _): throw CodexUsageError.authenticationUnavailable
            case ("loginFailed", _): throw CodexUsageError.loginFailed
            case ("codexMissing", _): throw CodexUsageError.codexExecutableMissing
            case ("agyMissing", _): throw CodexUsageError.network("Antigravity CLI is missing.")
            case ("agyUnavailable", _): throw CodexUsageError.network("Could not query Antigravity.")
            case ("identityMismatch", _): throw CodexUsageError.identityMismatch
            case ("invalidAuth", _): throw CodexUsageError.invalidAuth
            case ("invalidStaging", _): throw CodexUsageError.accountStorage("Invalid staging directory.")
            case ("legacyIncompatible", _): throw SharedAccountBridgeError.incompatibleLayout
            case ("credentialsChanged", _): throw CodexUsageError.credentialsChanged
            case ("currentAccountRemoval", _): throw CodexUsageError.currentAccountRemoval
            case ("accountStorage", _): throw CodexUsageError.accountStorage("Could not update account credentials.")
            default: throw CodexUsageError.invalidResponse
            }
        }
        guard let result = response.result else { throw CodexUsageError.invalidResponse }
        return result
    }
}

/// Process is accessed only by this invocation and the cancellation callback,
/// with construction/termination serialized by the lock.
private final class BridgeInvocation: @unchecked Sendable {
    private let executable: URL
    private let lock = NSLock()
    private var child: Process?
    private var cancelled = false

    init(executable: URL) { self.executable = executable }

    func cancel() {
        lock.lock()
        defer { lock.unlock() }
        cancelled = true
        if let child, child.isRunning { child.terminate() }
    }

    func run(_ request: Data) throws -> Data {
        let process = Process()
        let input = Pipe()
        let output = Pipe()
        process.executableURL = executable
        process.arguments = ["__bridge"]
        process.standardInput = input
        process.standardOutput = output
        process.standardError = FileHandle.nullDevice
        lock.lock()
        if cancelled {
            lock.unlock()
            throw CancellationError()
        }
        do {
            try process.run()
            child = process
            lock.unlock()
        } catch {
            lock.unlock()
            throw CodexUsageError.authenticationUnavailable
        }
        defer {
            if process.isRunning { process.terminate() }
            process.waitUntilExit()
            lock.lock()
            child = nil
            lock.unlock()
        }
        do {
            defer { try? input.fileHandleForWriting.close() }
            try input.fileHandleForWriting.write(contentsOf: request)
        } catch {
            lock.lock()
            let wasCancelled = cancelled
            lock.unlock()
            if wasCancelled { throw CancellationError() }
            throw CodexUsageError.authenticationUnavailable
        }
        let data = output.fileHandleForReading.readDataToEndOfFile()
        process.waitUntilExit()
        lock.lock()
        let wasCancelled = cancelled
        lock.unlock()
        if wasCancelled { throw CancellationError() }
        guard process.terminationStatus == 0, data.count <= 1 << 20 else {
            throw CodexUsageError.invalidResponse
        }
        return data
    }
}
