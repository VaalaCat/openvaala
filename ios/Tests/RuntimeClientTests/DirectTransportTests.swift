import Foundation
import RuntimeClient
import RuntimeProtocol
import Testing

struct DirectTransportTests {
    struct AddressCase: Sendable {
        let address: String
        let allowsLocalPlaintext: Bool
        let expectedError: RuntimeTransportError?
    }

    @Test(arguments: [
        AddressCase(address: "wss://serve.example.org/", allowsLocalPlaintext: false, expectedError: nil),
        AddressCase(address: "ws://192.168.1.5:8790", allowsLocalPlaintext: true, expectedError: nil),
        AddressCase(address: "ws://serve.local:8790", allowsLocalPlaintext: true, expectedError: nil),
        AddressCase(address: "ws://[::1]:8790", allowsLocalPlaintext: true, expectedError: nil),
        AddressCase(address: "ws://192.168.1.5:8790", allowsLocalPlaintext: false, expectedError: .insecureAddress),
        AddressCase(address: "ws://serve.example.org", allowsLocalPlaintext: true, expectedError: .insecureAddress),
        AddressCase(address: "ws://1.2.3.4", allowsLocalPlaintext: true, expectedError: .insecureAddress),
        AddressCase(address: "wss://serve.example.org?token=unused", allowsLocalPlaintext: false, expectedError: .invalidAddress),
    ])
    func validatesAddress(_ test: AddressCase) throws {
        let address = try #require(URL(string: test.address))
        do {
            _ = try DirectTransport(address: address, token: "fixture", allowsLocalPlaintext: test.allowsLocalPlaintext)
            #expect(test.expectedError == nil)
        } catch {
            #expect(error as? RuntimeTransportError == test.expectedError)
        }
    }

    @Test(.enabled(if: ProcessInfo.processInfo.environment["OPENVAALA_IOS_SMOKE_URL"] != nil))
    func initializesAndListsConversationsAgainstServe() async throws {
        let environment = ProcessInfo.processInfo.environment
        let url = try #require(environment["OPENVAALA_IOS_SMOKE_URL"])
        let address = try #require(URL(string: url))
        let token = try #require(environment["OPENVAALA_IOS_SMOKE_TOKEN"])
        let transport = try DirectTransport(address: address, token: token, allowsLocalPlaintext: true)
        let connection = RuntimeConnection(transport: transport)
        let events = await connection.events(for: .server)

        // 1. 等待首连握手，再读取独立 serve 的会话列表。
        await withTaskGroup(of: Void.self) { tasks in
            tasks.addTask { await connection.run() }
            defer { tasks.cancelAll() }
            for await event in events {
                guard case .statusChanged(let status) = event else { continue }
                switch status {
                case .connected:
                    do {
                        let serverID = try #require(await connection.serverID)
                        #expect(!serverID.isEmpty)
                        let page = try await connection.call(RuntimeMethods.conversationList, ListConversationsParams())
                        print("initialize: server_id=\(serverID); conversation/list: \(page.conversations?.count ?? 0) rows")
                    } catch { Issue.record(error) }
                    return
                case .reconnecting, .unauthorized, .untrustedTarget, .incompatible:
                    Issue.record("首连失败：\(status)")
                    return
                case .disconnected, .connecting:
                    continue
                }
            }
            Issue.record("尚未连上，事件流已结束")
        }

        // 2. 同一个入口用错误的 Bearer 凭据返回 401，不进入重试。
        let rejected = try DirectTransport(address: address, token: "incorrect-fixture-token", allowsLocalPlaintext: true)
        let rejectedConnection = RuntimeConnection(transport: rejected)
        let rejectedEvents = await rejectedConnection.events(for: .server)
        await withTaskGroup(of: Void.self) { tasks in
            tasks.addTask { await rejectedConnection.run() }
            defer { tasks.cancelAll() }
            for await event in rejectedEvents {
                guard case .statusChanged(let status) = event, status != .disconnected, status != .connecting else { continue }
                #expect(status == .unauthorized)
                return
            }
            Issue.record("没有收到鉴权结果")
        }
    }
}
