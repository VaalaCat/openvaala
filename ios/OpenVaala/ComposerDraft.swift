import CryptoKit
import Foundation
import RuntimeClient
import RuntimeProtocol
import UniformTypeIdentifiers

struct ComposerDraftKey {
    let serverID: String
    let conversationID: ConversationID?
    var forkKey: String? = nil

    private var file: URL {
        let key = Data("\(serverID.utf8.count):\(serverID)\(forkKey.map { ":fork:\($0)" } ?? conversationID ?? "")".utf8)
        let name = SHA256.hash(data: key).map { String(format: "%02x", $0) }.joined()
        return URL.applicationSupportDirectory.appending(path: "ConversationDrafts").appending(path: name)
    }

    private var textFile: URL { file.appendingPathExtension("text") }
    private var attachmentFile: URL { file.appendingPathExtension("attachments") }
    private var firstSubmissionFile: URL { file.appendingPathExtension("first") }

    func load() -> ComposerDraft {
        let decoder = PropertyListDecoder()
        let text = (try? String(contentsOf: textFile, encoding: .utf8)) ?? ""
        let attachments = (try? decoder.decode([ComposerAttachment].self, from: Data(contentsOf: attachmentFile))) ?? []
        let first = try? decoder.decode(FirstSubmission.self, from: Data(contentsOf: firstSubmissionFile))
        return ComposerDraft(text: text, attachments: attachments, firstSubmission: first)
    }

    func saveText(_ text: String) throws {
        try write(text.isEmpty ? nil : Data(text.utf8), to: textFile)
    }

    func saveAttachments(_ attachments: [ComposerAttachment]) throws {
        try write(attachments.isEmpty ? nil : PropertyListEncoder().encode(attachments), to: attachmentFile)
    }

    func saveFirstSubmission(_ first: FirstSubmission?) throws {
        try write(first.map { try PropertyListEncoder().encode($0) }, to: firstSubmissionFile)
    }

    func remove() {
        for file in [textFile, attachmentFile, firstSubmissionFile] { try? FileManager.default.removeItem(at: file) }
    }

    private func write(_ data: Data?, to file: URL) throws {
        guard let data else {
            if FileManager.default.fileExists(atPath: file.path) { try FileManager.default.removeItem(at: file) }
            return
        }
        try FileManager.default.createDirectory(at: file.deletingLastPathComponent(), withIntermediateDirectories: true)
        try data.write(to: file, options: [.atomic, .completeFileProtection])
    }
}

// 编辑器草稿保存本地附件或已上传的引用；队列内容由 ConversationSync 维护。
struct ComposerDraft {
    var text = ""
    var attachments: [ComposerAttachment] = []
    var firstSubmission: FirstSubmission?

    var hasInput: Bool { !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || !attachments.isEmpty }

    @MainActor func outgoing(upload: (AttachmentFile) async throws -> FileRef, recordUpload: (UUID, FileRef) -> Void) async throws -> [Content] {
        // 1. 校验图片总量，再逐个上传仍没有引用的文件。
        try AttachmentFile.checkImageBudget(attachments.compactMap(\.content))
        var content: [Content] = text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ? [] : [.text(TextContent(text: text))]
        for attachment in attachments {
            if let part = attachment.content { content.append(part) }
            else if let file = attachment.file {
                let ref = try await upload(file)
                recordUpload(attachment.id, ref)
                content.append(.file(ref))
            } else { throw AttachmentError.unreadable }
        }
        return content
    }

    mutating func recordUpload(_ id: UUID, ref: FileRef) {
        guard let index = attachments.firstIndex(where: { $0.id == id }) else { return }
        attachments[index].file = nil
        attachments[index].content = .file(ref)
    }

    mutating func removeSent(_ sent: ComposerDraft) {
        if text == sent.text { text = "" }
        let sentIDs = Set(sent.attachments.map(\.id))
        attachments.removeAll { sentIDs.contains($0.id) }
    }

    // 移除已经发往旁支的文字，保留期间编辑追加的内容和全部附件。
    mutating func removeSideCommand(_ sent: String) {
        // 1. 仅移除仍保持原样的已提交前缀。
        if text.hasPrefix(sent) { text.removeFirst(sent.count) }
    }

    mutating func append(_ content: [Content]) {
        for part in content {
            switch part {
            case .text(let value?):
                if !text.isEmpty { text += "\n\n" }
                text += value.text
            case .image(let image?): attachments.append(.init(name: image.alt ?? "图片", content: part))
            case .file(let file?): attachments.append(.init(name: file.name, content: part))
            default: break
            }
        }
    }
}

// 首条未确认时，草稿保留同一个目标和去重标识。
struct FirstSubmission: Codable {
    let conversation: Conversation
    let executorID: String
    let agentName: String
    let inputID: InputID
    var outgoing: [Content]?
    var originalText: String?
    var originalAttachments: [ComposerAttachment]?

    var messageText: String {
        if let originalText { return originalText }
        return (outgoing ?? []).compactMap { part in
            if case .text(let value?) = part { return value.text }
            return nil
        }.joined(separator: "\n\n")
    }

    var attachmentCount: Int {
        originalAttachments?.count ?? (outgoing ?? []).filter {
            switch $0 {
            case .file, .image: true
            default: false
            }
        }.count
    }
}

struct ComposerAttachment: Codable, Identifiable {
    var id = UUID()
    let name: String
    var file: AttachmentFile?
    var content: Content?

    // 选择器的安全作用域只在读取本地内容时打开。
    static func readFile(_ url: URL) async throws -> Self {
        let scoped = url.startAccessingSecurityScopedResource()
        defer { if scoped { url.stopAccessingSecurityScopedResource() } }
        let fields = try url.resourceValues(forKeys: [.contentTypeKey, .isRegularFileKey, .fileSizeKey])
        guard fields.isRegularFile == true else { throw AttachmentError.unreadable }
        if let size = fields.fileSize, size > AttachmentFile.byteLimit { throw AttachmentError.fileTooLarge }
        let handle = try FileHandle(forReadingFrom: url)
        defer { try? handle.close() }
        let data = try handle.read(upToCount: AttachmentFile.byteLimit + 1) ?? Data()
        let file = try AttachmentFile(name: url.lastPathComponent,
            mime: fields.contentType?.preferredMIMEType ?? "application/octet-stream", data: data)
        return file.mime.hasPrefix("image/") ? Self(name: file.name, content: file.inlineImage()) : Self(name: file.name, file: file)
    }
}
