import CryptoKit
import Foundation
import ImageIO
import RuntimeClient
import RuntimeProtocol
import UniformTypeIdentifiers

struct ComposerDraftKey: Equatable {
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
    private var inputFile: URL { file.appendingPathExtension("input") }
    private struct SavedInput: Codable {
        let id: InputID
        let textDigest: Data
        let attachmentIDs: [UUID]
    }
    private var firstSubmissionFile: URL { file.appendingPathExtension("first") }

    func load() -> ComposerDraft {
        let decoder = PropertyListDecoder()
        let text = (try? String(contentsOf: textFile, encoding: .utf8)) ?? ""
        let attachments = (try? decoder.decode([ComposerAttachment].self, from: Data(contentsOf: attachmentFile))) ?? []
        let first = try? decoder.decode(FirstSubmission.self, from: Data(contentsOf: firstSubmissionFile))
        var draft = ComposerDraft(text: text, attachments: attachments, firstSubmission: first)
        if let input = try? decoder.decode(SavedInput.self, from: Data(contentsOf: inputFile)),
           input.textDigest == Data(SHA256.hash(data: Data(text.utf8))), input.attachmentIDs == attachments.map(\.id) {
            draft.inputID = input.id
        }
        return draft
    }

    // 一并保存正文与本次发送的编号和附件身份。
    func saveText(_ draft: ComposerDraft) throws {
        // 1. 附件内容单独保存，编号只匹配相同的正文和附件顺序。
        let text = Data(draft.text.utf8)
        try write(text.isEmpty ? nil : text, to: textFile)
        let input = draft.inputID.map { SavedInput(id: $0, textDigest: Data(SHA256.hash(data: text)), attachmentIDs: draft.attachments.map(\.id)) }
        try write(input.map { try PropertyListEncoder().encode($0) }, to: inputFile)
    }

    func saveAttachments(_ attachments: [ComposerAttachment]) throws {
        try write(attachments.isEmpty ? nil : PropertyListEncoder().encode(attachments), to: attachmentFile)
    }

    func saveFirstSubmission(_ first: FirstSubmission?) throws {
        try write(first.map { try PropertyListEncoder().encode($0) }, to: firstSubmissionFile)
    }

    func remove() {
        for file in [textFile, attachmentFile, inputFile, firstSubmissionFile] { try? FileManager.default.removeItem(at: file) }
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
    var text = "" {
        didSet { if text != oldValue { inputID = nil } }
    }
    var attachments: [ComposerAttachment] = [] {
        didSet { if attachments.map(\.id) != oldValue.map(\.id) { inputID = nil } }
    }
    var firstSubmission: FirstSubmission?
    fileprivate(set) var inputID: InputID?

    // 为这份未编辑的草稿分配或复用输入编号。
    mutating func prepareInput() -> InputID {
        // 1. 在取发送内容之前记下编号。
        if let inputID { return inputID }
        let id = UUID().uuidString.lowercased()
        inputID = id
        return id
    }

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
        if let inputID, inputID != sent.inputID { return }
        inputID = nil
        if text.hasPrefix(sent.text) { text.removeFirst(sent.text.count) }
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
        if fields.contentType?.conforms(to: .image) == true {
            return try await prepareImage(Data(contentsOf: url, options: .mappedIfSafe), name: url.lastPathComponent)
        }
        if let size = fields.fileSize, size > AttachmentFile.byteLimit { throw AttachmentError.fileTooLarge }
        let handle = try FileHandle(forReadingFrom: url)
        defer { try? handle.close() }
        let data = try handle.read(upToCount: AttachmentFile.byteLimit + 1) ?? Data()
        let file = try AttachmentFile(name: url.lastPathComponent,
            mime: fields.contentType?.preferredMIMEType ?? "application/octet-stream", data: data)
        return Self(name: file.name, file: file)
    }

    // 在后台读取图片首帧，保留达标原图或按方向缩放后编码。
    static func prepareImage(_ data: Data, name: String) async throws -> Self {
        // 1. 根据实际图片格式和像素尺寸判断能否直接发送。
        let targetBytes = 1024 * 1024
        guard let source = CGImageSourceCreateWithData(data as CFData, nil),
              let properties = CGImageSourceCopyPropertiesAtIndex(source, 0, nil) as? [CFString: Any],
              let width = properties[kCGImagePropertyPixelWidth] as? Int,
              let height = properties[kCGImagePropertyPixelHeight] as? Int else { throw AttachmentError.unreadable }
        let longestSide = max(width, height)
        if data.count <= targetBytes, longestSide <= 2048,
           let type = CGImageSourceGetType(source), let mime = UTType(type as String)?.preferredMIMEType,
           ["image/jpeg", "image/png", "image/gif", "image/webp"].contains(mime) {
            return try Self(name: name, content: AttachmentFile(name: name, mime: mime, data: data).inlineImage())
        }

        // 2. 从原图按方向生成缩略图，透明像素保留为 PNG，普通图先降 JPEG 质量再缩小。
        var side = min(longestSide, 2048)
        var quality = 0.85
        while side > 0 {
            try Task.checkCancellation()
            let options: [CFString: Any] = [kCGImageSourceCreateThumbnailFromImageAlways: true,
                                            kCGImageSourceCreateThumbnailWithTransform: true,
                                            kCGImageSourceThumbnailMaxPixelSize: side]
            guard let image = CGImageSourceCreateThumbnailAtIndex(source, 0, options as CFDictionary) else { throw AttachmentError.unreadable }
            let transparent = hasTransparency(image)
            let type: UTType = transparent ? .png : .jpeg
            repeat {
                let bytes = NSMutableData()
                guard let destination = CGImageDestinationCreateWithData(bytes, type.identifier as CFString, 1, nil) else {
                    throw AttachmentError.unreadable
                }
                let settings = [kCGImageDestinationLossyCompressionQuality: quality] as CFDictionary
                CGImageDestinationAddImage(destination, image, transparent ? nil : settings)
                guard CGImageDestinationFinalize(destination) else { throw AttachmentError.unreadable }
                if bytes.length <= targetBytes {
                    let file = try AttachmentFile(name: name, mime: transparent ? "image/png" : "image/jpeg", data: bytes as Data)
                    return Self(name: name, content: file.inlineImage())
                }
                if transparent || quality == 0.65 { break }
                quality = 0.65
            } while true
            side = side * 3 / 4
        }
        throw AttachmentError.unreadable
    }

    // 图片是否含有非完全不透明的像素？
    private static func hasTransparency(_ image: CGImage) -> Bool {
        // 1. 按 RGBA 顺序检查缩略图的透明度。
        if [.none, .noneSkipFirst, .noneSkipLast].contains(image.alphaInfo) { return false }
        let format = CGImageAlphaInfo.premultipliedLast.rawValue | CGBitmapInfo.byteOrder32Big.rawValue
        guard let rgba = CGContext(data: nil, width: image.width, height: image.height, bitsPerComponent: 8,
                                   bytesPerRow: image.width * 4, space: CGColorSpaceCreateDeviceRGB(), bitmapInfo: format),
              let bytes = rgba.data?.assumingMemoryBound(to: UInt8.self) else { return true }
        rgba.setBlendMode(.copy)
        rgba.draw(image, in: CGRect(x: 0, y: 0, width: image.width, height: image.height))
        return stride(from: 3, to: image.width * image.height * 4, by: 4).contains { bytes[$0] < 255 }
    }
}
