import Foundation
import RuntimeProtocol
import Testing
@testable import RuntimeClient

@Suite(.timeLimit(.minutes(1))) struct ConversationInputTests {
    enum Operation: CaseIterable { case normal, steer, move, prioritize, withdraw, interrupt }

    @Test(arguments: Operation.allCases) func inputUsesServerQueue(_ operation: Operation) async throws {
        let h = SyncHarness()
        var requests = h.wire.transport.sent.makeAsyncIterator()
        var screens = await h.sync.screens(for: "root").makeAsyncIterator()
        let tasks = h.start()
        defer { tasks.cancel() }
        try await h.initial(from: &requests, snapshot: snapshot(tail: 0, pending: "queued"))
        _ = try await nextScreen(from: &screens) { $0.state == .synced }
        let writer = Task {
            switch operation {
            case .normal: try await h.sync.submit([.text(TextContent(text: "message"))], mode: .normal, inputID: "draft-id")
            case .steer: try await h.sync.submit([.text(TextContent(text: "message"))], mode: .steer, inputID: "draft-id")
            case .move: try await h.sync.steerInput("queued", turnID: "steer-turn")
            case .prioritize: try await h.sync.interruptTurnWithInput("active-turn", itemID: "queued")
            case .withdraw:
                let content = try await h.sync.withdrawInput("queued")
                #expect(content.count == 2)
                guard case .text(let text?) = content.first, case .file(let file?) = content.last else {
                    Issue.record("撤回应返回原正文与附件"); return
                }
                #expect(text.text == "message")
                #expect(file.path == "/uploaded/notes.txt")
            case .interrupt: try await h.sync.interruptTurn()
            }
        }
        defer { writer.cancel() }
        var fields: [String: JSONValue] = ["conversation_id": .string("c")]
        switch operation {
        case .normal, .steer:
            fields["input_id"] = .string("draft-id")
            fields["mode"] = .string(operation == .normal ? "normal" : "steer")
            fields["content"] = .array([.object(["kind": .string("text"), "text": .object(["text": .string("message")])])])
            let request = try await nextRequest("conversation/submitInput", from: &requests)
            #expect(request["params"] == .object(fields))
            try await h.wire.reply(to: request, with: SubmitInputResult(itemID: "new"))
        case .move, .prioritize:
            fields["item_id"] = .string("queued")
            fields["turn_id"] = .string(operation == .move ? "steer-turn" : "active-turn")
            let request = try await nextRequest(operation == .move ? "conversation/steerInput" : "conversation/interruptTurnWithInput", from: &requests)
            #expect(request["params"] == .object(fields))
            try await h.wire.reply(to: request, with: EmptyResult())
        case .withdraw:
            fields["item_id"] = .string("queued")
            fields["return_content"] = .bool(true)
            let request = try await nextRequest("conversation/withdrawInput", from: &requests)
            #expect(request["params"] == .object(fields))
            try await h.wire.reply(to: request, with: WithdrawInputResult(content: [.text(TextContent(text: "message")), nil,
                .file(FileRef(name: "notes.txt", mime: "text/plain", size: 4, path: "/uploaded/notes.txt"))]))
        case .interrupt:
            let request = try await nextRequest("conversation/interruptTurn", from: &requests)
            #expect(request["params"] == .object(fields))
            try await h.wire.reply(to: request, with: InterruptTurnResult(turnID: "active-turn"))
        }
        try await writer.value
        var newest = await h.sync.screens(for: "root").makeAsyncIterator()
        #expect(await newest.next()?.pendingInputs.inputs?.map(\.itemID) == ["queued"])
        try await h.send(.sessionPendingInputsUpdated(pending(nil)))
        _ = try await nextScreen(from: &screens) { $0.pendingInputs.inputs?.isEmpty == true }
        await tasks.stop()
    }

    @Test func fileUploadUsesConversationExecutorAndBytes() async throws {
        let h = SyncHarness()
        var requests = h.wire.transport.sent.makeAsyncIterator()
        let tasks = h.start()
        defer { tasks.cancel() }
        try await h.initial(from: &requests)
        let chunkSize = 512 * 1024
        let firstBytes = Data(repeating: 0x41, count: chunkSize)
        let lastBytes = Data("notes".utf8)
        let file = try AttachmentFile(name: "notes.txt", mime: "text/plain", data: firstBytes + lastBytes)
        let upload = Task { try await h.sync.uploadAttachment(file, executorID: "work") }
        defer { upload.cancel() }
        let first = try await nextRequest("attachment/uploadChunk", from: &requests)
        let uploadID = try #require(first.params?["upload_id"])
        #expect(first["params"] == .object(["conversation_id": .string("c"), "executor_id": .string("work"),
            "upload_id": uploadID, "file_name": .string("notes.txt"), "mime_type": .string("text/plain"),
            "offset": .integer(0), "data": .string(firstBytes.base64EncodedString()), "final": .bool(false)]))
        try await h.wire.reply(to: first, with: UploadAttachmentChunkResult(receivedSize: Int64(chunkSize)))
        let last = try await nextRequest("attachment/uploadChunk", from: &requests)
        #expect(last["params"] == .object(["conversation_id": .string("c"), "executor_id": .string("work"),
            "upload_id": uploadID, "file_name": .string("notes.txt"), "mime_type": .string("text/plain"),
            "offset": .integer(Int64(chunkSize)), "data": .string("bm90ZXM="), "final": .bool(true)]))
        try await h.wire.reply(to: last, with: UploadAttachmentChunkResult(receivedSize: Int64(file.data.count),
            attachment: FileRef(name: "notes.txt", mime: "text/plain", size: Int64(file.data.count), path: "/uploaded/notes.txt")))
        #expect(try await upload.value.path == "/uploaded/notes.txt")
        await tasks.stop()
    }

    @Test(arguments: [false, true]) func imageBudgetCountsDecodedBytes(overBudget: Bool) throws {
        let file = try AttachmentFile(name: "one.png", mime: "image/png", data: Data(repeating: 0, count: 5 * 1024 * 1024))
        let image = file.inlineImage()
        if overBudget {
            #expect(throws: AttachmentError.imageBudgetExceeded) { try AttachmentFile.checkImageBudget([image, image, image]) }
        } else {
            try AttachmentFile.checkImageBudget([image, image])
        }
    }
}
