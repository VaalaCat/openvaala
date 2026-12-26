import Foundation
import ImageIO
import RuntimeClient
import RuntimeProtocol
import UniformTypeIdentifiers
import Testing
@testable import OpenVaala

struct NewConversationTests {
    @Test(arguments: ["selected", "recent", "empty"])
    func workLocationUsesCurrentThenRecentThenRoot(_ source: String) {
        let executors = [ExecutorDetails(id: "memory", kind: .memory, pathStyle: .posix),
                         ExecutorDetails(id: "local", kind: .local, workspaceDirectory: "/root", pathStyle: .posix),
                         ExecutorDetails(id: "remote", kind: .ssh, pathStyle: .posix)]
        let recent = ConversationListEntry(conversation: Conversation(id: "recent",
            executorSettings: .init(defaultExecutorID: "remote", workspaceDirectories: ["remote": "/remote/recent"]), rootSessionID: "root"),
            rootSession: Session(id: "root", conversationID: "recent", agentName: "default"))
        var location = WorkLocation(executors: executors,
            current: source == "selected" ? .init(workspaceDirectories: ["local": "/current"]) : nil,
            recent: source == "empty" ? [] : [recent, recent])
        switch source {
        case "selected":
            #expect(location.executorID == "local")
            #expect(location.confirmedDirectory == "/current")
        case "recent":
            #expect(location.executorID == "remote")
            #expect(location.confirmedDirectory == "/remote/recent")
            #expect(location.recentDirectories == ["/remote/recent"])
        default:
            #expect(location.executorID == "local")
            #expect(location.confirmedDirectory == nil)
            #expect(location.rootDirectory == "/root")
        }
        location.directory = "subproject"
        #expect(location.confirmedDirectory == nil)
        location.chooseDirectory("/resolved/subproject")
        #expect(location.confirmedDirectory == "/resolved/subproject")
    }
}

struct ComposerViewTests {
    @MainActor @Test(.timeLimit(.minutes(1)))
    func editingBeforeTheReceiptPreservesOnlyTheNewText() async throws {
        let transport = ServerListFixtureTransport(host: "composer-hold.example.com", token: "fixture")
        let connection = RuntimeConnection(transport: transport)
        let sync = ConversationSync(conversationID: "same-id", connection: connection)
        let events = await connection.events(for: .conversation("same-id"))
        let run = Task { await connection.run() }
        defer { run.cancel() }
        var updates = events.makeAsyncIterator()
        while let event = await updates.next() {
            if case .statusChanged(.connected) = event { break }
        }

        // 1. 在服务端确认已排队后编辑草稿，再交付本次提交的回执。
        var draft = ComposerDraft(text: "original")
        let inputID = draft.prepareInput()
        let sending = draft
        let submit = Task { try await sync.submit([.text(.init(text: sending.text))], mode: .normal, inputID: inputID) }
        defer { submit.cancel() }
        guard case .notification(.sessionPendingInputsUpdated(let update)) = await updates.next() else {
            Issue.record("服务端未收到本次提交"); return
        }
        #expect(update.pendingInputs.inputs?.first?.preview == sending.text)
        draft.text += " next"
        try await transport.confirmComposerInput()
        try await submit.value
        draft.removeSent(sending)
        #expect(draft.text == " next")
        #expect(draft.inputID == nil)
        run.cancel()
        await run.value
    }

    enum DraftEdit: CaseIterable { case text, add, remove, success, appendDuringSend }

    @Test(arguments: DraftEdit.allCases)
    func retriesTheSavedDraftUntilEditedOrConfirmed(_ edit: DraftEdit) throws {
        let key = ComposerDraftKey(serverID: UUID().uuidString, conversationID: "conversation")
        defer { key.remove() }
        let file = try AttachmentFile(name: "notes.txt", mime: "text/plain", data: Data("notes".utf8))
        let attachment = ComposerAttachment(name: file.name, file: file)
        var draft = ComposerDraft(text: "original", attachments: [attachment])
        let submitted = draft.prepareInput()
        let sending = draft
        draft.recordUpload(attachment.id, ref: .init(name: file.name, mime: file.mime, size: 5, path: "/notes.txt"))
        try key.saveAttachments(draft.attachments)
        try key.saveText(draft)
        draft = key.load()
        draft.text = "original"
        #expect(draft.prepareInput() == submitted)
        #expect(draft.attachments.first?.file == nil)
        switch edit {
        case .text: draft.text = "changed"
        case .add: draft.attachments.append(.init(name: file.name, file: file))
        case .remove: draft.attachments.removeAll()
        case .success:
            draft.removeSent(sending)
            #expect(!draft.hasInput)
            draft.text = "original"
        case .appendDuringSend:
            draft.text += " next"
            draft.removeSent(sending)
            #expect(draft.text == " next")
            #expect(draft.attachments.isEmpty)
        }
        #expect(draft.inputID == nil)
        try key.saveText(draft)
        #expect(key.load().inputID == nil)
        let next = draft.prepareInput()
        #expect(next != submitted)
        draft.removeSent(sending)
        #expect(draft.inputID == next)
    }

    @Test func firstSubmissionAndNextDraftRestoreIndependently() throws {
        let key = ComposerDraftKey(serverID: UUID().uuidString, conversationID: nil)
        defer { key.remove() }
        let first = FirstSubmission(conversation: .init(id: "created", executorSettings: .init(), rootSessionID: "root"),
            executorID: "local", agentName: "default", inputID: "first", originalText: "original")
        try key.saveFirstSubmission(first)
        try key.saveText(ComposerDraft(text: "next"))
        let restored = key.load()
        #expect(restored.firstSubmission?.inputID == "first")
        #expect(restored.firstSubmission?.messageText == "original")
        #expect(restored.text == "next")
        #expect(restored.inputID == nil)
    }

    enum ImageSample: CaseIterable { case small, long, noisy, transparent, rotated, largeFile }

    @Test(arguments: ImageSample.allCases)
    func preparesImagesBeforeCheckingAttachmentSize(_ sample: ImageSample) async throws {
        // 1. 生成不同尺寸、透明度和方向的原图。
        let width = switch sample { case .small: 32; case .noisy: 1024; case .largeFile: 2048; default: 2400 }
        let height = switch sample { case .noisy: 768; case .largeFile: 1900; default: 96 }
        let format = CGImageAlphaInfo.premultipliedLast.rawValue | CGBitmapInfo.byteOrder32Big.rawValue
        let bitmap = try #require(CGContext(data: nil, width: width, height: height, bitsPerComponent: 8,
            bytesPerRow: width * 4, space: CGColorSpaceCreateDeviceRGB(), bitmapInfo: format))
        bitmap.setFillColor(red: 0.3, green: 0.2, blue: 0.1, alpha: sample == .transparent ? 0.5 : 1)
        bitmap.fill(CGRect(x: 0, y: 0, width: width, height: height))
        if sample == .noisy || sample == .largeFile {
            let pixels = try #require(bitmap.data?.assumingMemoryBound(to: UInt32.self))
            var seed: UInt32 = 1234
            for index in 0..<(width * height) {
                seed = seed &* 1664525 &+ 1013904223
                pixels[index] = (seed >> 8) | 0xff000000
            }
        }
        let original = NSMutableData()
        let type: UTType = sample == .rotated ? .jpeg : .png
        let destination = try #require(CGImageDestinationCreateWithData(original, type.identifier as CFString, 1, nil))
        CGImageDestinationAddImage(destination, try #require(bitmap.makeImage()),
                                   [kCGImagePropertyOrientation: sample == .rotated ? 6 : 1] as CFDictionary)
        try #require(CGImageDestinationFinalize(destination))
        let attachment: ComposerAttachment
        if sample == .largeFile {
            try #require(original.length > AttachmentFile.byteLimit)
            let url = URL.temporaryDirectory.appending(path: UUID().uuidString + ".png")
            try (original as Data).write(to: url)
            defer { try? FileManager.default.removeItem(at: url) }
            attachment = try await ComposerAttachment.readFile(url)
        } else {
            if sample == .noisy { #expect(original.length > 1024 * 1024) }
            else { #expect(original.length <= 1024 * 1024) }
            attachment = try await ComposerAttachment.prepareImage(original as Data, name: "test")
        }

        // 2. 解码真实内联数据，核对格式、方向、尺寸及透明度。
        guard case .image(let image?) = attachment.content else { Issue.record("图片未内联"); return }
        let parts = image.dataURL.components(separatedBy: ",")
        let payload = try #require(parts.last)
        let data = try #require(Data(base64Encoded: payload))
        let source = try #require(CGImageSourceCreateWithData(data as CFData, nil))
        let result = try #require(CGImageSourceCreateImageAtIndex(source, 0, nil))
        let mime = sample == .small || sample == .transparent ? "image/png" : "image/jpeg"
        #expect(parts.first == "data:\(mime);base64")
        #expect(UTType(try #require(CGImageSourceGetType(source)) as String)?.preferredMIMEType == mime)
        #expect(max(result.width, result.height) <= 2048)
        #expect(data.count <= 1024 * 1024)
        if sample == .small { #expect(data == original as Data) }
        if sample == .transparent { #expect(![.none, .noneSkipFirst, .noneSkipLast].contains(result.alphaInfo)) }
        if sample == .rotated { #expect(result.height > result.width) }
    }

    @Test(arguments: [("/", ""), ("/revi", "revi"), ("/review ", nil), ("Release /review", nil)])
    func completesOnlyTheFirstSlashToken(text: String, prefix: String?) {
        #expect(slashCommandPrefix(text) == prefix)
    }
}

struct MarkdownMessageViewTests {
    @Test(arguments: [
        ("| A | B |\n| --- | --- |\n| **ready** | done |", "A,B\r\nready,done"),
        ("| A | B |\n| --- | --- |\n| a\\|b | x,y |", "A,B\r\na|b,\"x,y\"")
    ])
    func copiesTableWithPlainTextAndCSVEscaping(markdown: String, csv: String) {
        #expect(markdownTableCSV(markdown) == csv)
    }
}
