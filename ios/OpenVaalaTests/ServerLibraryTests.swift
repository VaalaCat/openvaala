import Foundation
import RuntimeClient
import RuntimeProtocol
import Testing
@testable import OpenVaala

@MainActor @Suite(.timeLimit(.minutes(1)))
struct ServerLibraryTests {
    @Test func manualRetryTargetsOneServerAndForegroundProbesThePool() async throws {
        let fixture = try LibraryFixture()
        defer { fixture.cleanUp() }
        let library = fixture.library
        let west = try fixture.add("retry-west")
        let east = try fixture.add("retry-east")
        let run = Task { await library.run() }
        defer { run.cancel() }
        try await eventually { library.status(for: west.id) == .reconnecting && library.status(for: east.id) == .reconnecting }
        let connection = try #require(library.connections[west.id])
        let westTransport = try #require(fixture.transports[west.id])
        let eastTransport = try #require(fixture.transports[east.id])
        await connection.reconnect()
        await connection.reconnect()
        try await eventually { library.status(for: west.id) == .connected }
        #expect(await westTransport.openCount == 2)
        #expect(await eastTransport.openCount == 1)
        await library.wakeConnections(foreground: false)
        try await eventually { library.status(for: east.id) == .connected }
        #expect(await westTransport.pingCount == 0)
        await library.wakeConnections(foreground: true)
        for transport in [westTransport, eastTransport] {
            while await transport.pingCount == 0 { try await Task.sleep(for: .milliseconds(10)) }
            #expect(await transport.openCount == 2)
        }
        run.cancel()
        await run.value
        #expect(library.connections.isEmpty)
    }

    @Test(arguments: [ConversationGrouping.project, .time])
    func mergesSameIDFromDifferentServersAndPaginatesIndependently(_ grouping: ConversationGrouping) async throws {
        let fixture = try LibraryFixture()
        defer { fixture.cleanUp() }
        let library = fixture.library
        let west = try fixture.add("west")
        let east = try fixture.add("east")
        let run = Task { await library.run() }
        defer { run.cancel() }
        try await eventually { library.rows(groupedBy: grouping).flatMap(\.rows).count == 2 }
        let sections = library.rows(groupedBy: grouping)
        #expect(Set(sections.flatMap(\.rows).map(\.id.serverID)).count == 2)
        #expect(sections.flatMap(\.rows).map(\.id.conversationID) == ["same-id", "same-id"])
        #expect(sections.count == (grouping == .project ? 2 : 1))
        let westKey = ServerListKey(profileID: west.id, filter: library.filter)
        let eastKey = ServerListKey(profileID: east.id, filter: library.filter)
        #expect(library.pages[westKey]?.nextCursor?.id == "same-id")
        #expect(library.pages[eastKey]?.nextCursor == nil)
        try await library.loadNextPage(for: westKey)
        #expect(library.pages[westKey]?.rows.map(\.conversation.id) == ["same-id", "earlier"])
        #expect(library.pages[eastKey]?.rows.map(\.conversation.id) == ["same-id"])
        await library.setSearch("同步")
        #expect(library.rows(groupedBy: grouping).flatMap(\.rows).map(\.title) == ["同步笔记"])
        #expect(library.pages[westKey]?.rows.count == 2)
        run.cancel()
        await run.value
    }

    @Test(arguments: ["west", "east"])
    func listAndConnectionFailureOnlyAffectOneServer(_ failed: String) async throws {
        let fixture = try LibraryFixture()
        defer { fixture.cleanUp() }
        let library = fixture.library
        let west = try fixture.add("west")
        let east = try fixture.add("east")
        let failedServer = failed == "west" ? west : east
        let healthy = failed == "west" ? east : west
        let run = Task { await library.run() }
        defer { run.cancel() }
        try await eventually { library.rows(groupedBy: .time).flatMap(\.rows).filter { $0.isRunning != nil }.count == 2 }
        let transport = try #require(fixture.transports[failedServer.id])
        await transport.setListUnavailable(true)
        await library.refresh()
        #expect(library.pages[ServerListKey(profileID: failedServer.id, filter: library.filter)]?.error != nil)
        #expect(library.rows(groupedBy: .time).flatMap(\.rows).count == 2)
        try library.save(failedServer, token: "offline")
        try await eventually { library.status(for: failedServer.id) == .reconnecting }
        let rows = library.rows(groupedBy: .time).flatMap(\.rows)
        #expect(rows.first(where: { $0.profileID == failedServer.id })?.isRunning == nil)
        #expect(rows.first(where: { $0.profileID == healthy.id })?.isRunning == (healthy.id == west.id))
        run.cancel()
        await run.value
    }

    @Test(arguments: [0, 1])
    func selectedServerIsPrioritizedAndCredentialsStayInKeychain(_ selected: Int) async throws {
        let fixture = try LibraryFixture()
        defer { fixture.cleanUp() }
        let library = fixture.library
        let profiles = try ["west", "east", "north", "south"].map { try fixture.add($0) }
        library.select(profiles[selected].id)
        let run = Task { await library.run() }
        defer { run.cancel() }
        try await eventually { library.connections.count == 3 }
        #expect(Set(library.connections.keys) == Set(profiles.prefix(3).map(\.id)))
        library.select(profiles[3].id)
        try await eventually { library.connections[profiles[3].id] != nil }
        #expect(Set(library.connections.keys) == Set([profiles[0].id, profiles[1].id, profiles[3].id]))

        let persisted = ServerLibrary(defaults: fixture.defaults, keychain: fixture.keychain)
        #expect(persisted.profiles.map(\.id) == profiles.map(\.id))
        #expect(persisted.selectedProfileID == profiles[3].id)
        let stored = try #require(fixture.defaults.data(forKey: "serverProfiles"))
        #expect(!String(decoding: stored, as: UTF8.self).contains("fixture"))
        #expect(try fixture.keychain.get(profiles[3].id) == "fixture")
        try library.save(profiles[3], token: "rejected")
        try await eventually { library.status(for: profiles[3].id) == .unauthorized }
        try library.save(profiles[3], token: "fixture")
        try await eventually { library.status(for: profiles[3].id) == .connected }
        try library.remove(profiles[3].id)
        #expect(throws: ServerProfileError.self) { try fixture.keychain.get(profiles[3].id) }
        run.cancel()
        await run.value
        #expect(library.connections.isEmpty)
    }

    @Test func rescanningWorldMergesEntriesAndReusesOnlyItsOwnKeychainToken() async throws {
        let fixture = try LibraryFixture()
        defer { fixture.cleanUp() }
        let library = fixture.library
        func world(_ byte: UInt8, _ relays: [String], _ name: String) throws -> ServerProfile {
            let target = try WorldTarget(name: "链接名称", node: nil, domain: nil,
                publicKey: Data(repeating: byte, count: 32), entries: .init(directURLs: [], relays: relays))
            return ServerProfile(worldTarget: target, name: name, allowsLocalPlaintext: false)
        }
        let original = try world(1, ["https://one.example"], "本机别名")
        let rescanned = try world(1, ["https://two.example", "https://one.example"], "本机别名")
        let another = try world(2, ["https://one.example"], "")
        fixture.profileIDs.append(original.id)
        try library.save(original, token: "fixture")
        let run = Task { await library.run() }
        defer { run.cancel() }
        try await eventually { library.listStatus(for: original.id) == .connected }
        let connection = try #require(library.connections[original.id])

        #expect(try await library.testConnection(rescanned, token: "") == .connected)
        #expect(library.connections[original.id] === connection)
        #expect(library.profiles.first?.endpoint == original.endpoint)
        try library.save(rescanned, token: nil)
        #expect(library.profiles.map(\.id) == [original.id])
        #expect(library.selectedProfileID == original.id)
        #expect(library.profiles.first?.endpoint == rescanned.endpoint)
        #expect(try fixture.keychain.get(rescanned.id) == "fixture")
        #expect(throws: ServerProfileError.self) { try library.save(another, token: nil) }
        #expect(!String(decoding: try #require(fixture.defaults.data(forKey: "serverProfiles")), as: UTF8.self).contains("fixture"))
        #expect(library.connections[original.id] === connection)
        run.cancel()
        await run.value
    }

    @Test(arguments: ["west", "east"])
    func terminalListIsScopedAndReplacedOnReconnect(_ unexpectedlyClosed: String) async throws {
        let fixture = try LibraryFixture()
        defer { fixture.cleanUp() }
        fixture.holdInitialTerminals = true
        let west = try fixture.add("west")
        let east = try fixture.add("east")
        let profiles = [west, east]
        let library = fixture.library
        let run = Task { await library.run() }
        defer { run.cancel() }
        try await eventually { fixture.transports.count == 2 }
        let transports = try profiles.map { try #require(fixture.transports[$0.id]) }
        try await eventually { library.listStatus(for: west.id) == .connected && library.listStatus(for: east.id) == .connected }
        for index in profiles.indices {
            let profile = profiles[index], transport = transports[index]
            let id = profile.id
            let matching = TerminalItem(terminalID: "same-pty", executorID: "local", directory: "/\(profile.name)", startedAt: "", conversationID: "same-id")
            while await transport.terminalSubscribeCount == 0 { try await Task.sleep(for: .milliseconds(10)) }
            #expect(library.runningTerminals(for: id, conversationID: "same-id") == nil)
            try await transport.publishTerminalList([matching, .init(terminalID: "unscoped", executorID: "local", directory: "/", startedAt: ""),
                .init(terminalID: "other", executorID: "local", directory: "/", startedAt: "", conversationID: "other-id")])
            try await transport.replyWithInitialTerminals([])
            try await eventually { library.runningTerminals(for: id, conversationID: "same-id")?.map(\.directory) == [matching.directory] }
            #expect(await transport.terminalSubscribeCount == 1)
        }
        let index = unexpectedlyClosed == "west" ? 0 : 1
        let profile = profiles[index], transport = transports[index]
        let other = profiles[1 - index]
        try await transport.endTerminalList()
        try await eventually { library.runningTerminals(for: profile.id, conversationID: "same-id") == nil }
        #expect(library.runningTerminals(for: other.id, conversationID: "same-id")?.count == 1)
        while await transport.terminalSubscribeCount < 2 { try await Task.sleep(for: .milliseconds(10)) }
        try await transport.replyWithInitialTerminals([])
        try await eventually { library.runningTerminals(for: profile.id, conversationID: "same-id")?.isEmpty == true }
        await transport.holdInitialTerminals(false)
        await transport.close()
        try await eventually { library.runningTerminals(for: profile.id, conversationID: "same-id") == nil }
        try await eventually { library.runningTerminals(for: profile.id, conversationID: "same-id")?.isEmpty == true }
        #expect(await transport.terminalSubscribeCount == 3)
        #expect(await transports[1 - index].terminalSubscribeCount == 1)
        #expect(library.rows(groupedBy: .time).first?.rows.count == 2)
        run.cancel()
        await run.value
        for transport in transports { #expect(await transport.terminalUnsubscribeCount == 1) }
    }

    private func eventually(_ predicate: () -> Bool) async throws {
        for _ in 0..<200 {
            if predicate() { return }
            try await Task.sleep(for: .milliseconds(10))
        }
        try #require(predicate(), "没有在期限内观察到列表状态")
    }
}

@MainActor private final class LibraryFixture {
    let namespace = "test.server.library.\(UUID())"
    let defaults: UserDefaults
    let keychain: ServerTokenKeychain
    private(set) var transports: [ServerProfile.ID: ServerListFixtureTransport] = [:]
    var holdInitialTerminals = false
    var profileIDs: [ServerProfile.ID] = []
    lazy var library = ServerLibrary(defaults: defaults, keychain: keychain) { [weak self] profile, token in
        let transport = ServerListFixtureTransport(host: profile.endpointName, token: token, holdTerminalList: self?.holdInitialTerminals ?? false)
        self?.transports[profile.id] = transport
        return transport
    }

    init() throws {
        defaults = try #require(UserDefaults(suiteName: namespace))
        keychain = ServerTokenKeychain(service: namespace)
    }

    func add(_ name: String) throws -> ServerProfile {
        let url = try #require(URL(string: "wss://\(name).example.com"))
        let profile = try ServerProfile(address: url, name: name, allowsLocalPlaintext: false)
        try library.save(profile, token: "fixture")
        profileIDs.append(profile.id)
        return profile
    }

    func cleanUp() {
        for id in profileIDs { try? keychain.remove(id) }
        defaults.removePersistentDomain(forName: namespace)
    }
}
