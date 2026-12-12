import Foundation
import RuntimeProtocol

public enum AttachmentError: LocalizedError {
    case fileTooLarge, imageBudgetExceeded, unreadable, invalidUploadPosition

    public var errorDescription: String? {
        switch self {
        case .fileTooLarge: "单个文件不能超过 10 MiB。"
        case .imageBudgetExceeded: "一条消息内联图片合计不能超过 10 MiB。"
        case .unreadable: "无法读取所选附件。"
        case .invalidUploadPosition: "服务器返回了无效的附件上传位置。"
        }
    }
}

// AttachmentFile 保存待上传的本地文件内容，不把设备路径交给服务端。
public struct AttachmentFile: Codable, Sendable {
    public static let byteLimit = 10 * 1024 * 1024
    public let name: String
    public let mime: String
    public let data: Data

    public init(name: String, mime: String, data: Data) throws {
        guard data.count <= Self.byteLimit else { throw AttachmentError.fileTooLarge }
        self.name = name
        self.mime = mime
        self.data = data
    }

    public func inlineImage() -> Content {
        .image(ImageContent(dataURL: "data:\(mime);base64,\(data.base64EncodedString())", alt: name))
    }

    public static func checkImageBudget(_ content: [Content]) throws {
        var total = 0
        for part in content {
            guard case .image(let image?) = part, let comma = image.dataURL.firstIndex(of: ",") else { continue }
            let payload = image.dataURL[image.dataURL.index(after: comma)...]
            if image.dataURL[..<comma].hasSuffix(";base64") {
                total += payload.utf8.count * 3 / 4 - (payload.hasSuffix("==") ? 2 : payload.hasSuffix("=") ? 1 : 0)
            } else {
                total += (payload.removingPercentEncoding ?? String(payload)).utf8.count
            }
            guard total <= byteLimit else { throw AttachmentError.imageBudgetExceeded }
        }
    }
}

// uploadConversationAttachment 把本地文件写入指定对话的执行环境。
public func uploadConversationAttachment(_ file: AttachmentFile, connection: RuntimeConnection,
                                         conversationID: ConversationID, executorID: String) async throws -> FileRef {
    // 1. 同一个文件的分片共用上传编号。
    let uploadID = UUID().uuidString
    let size = file.data.count
    var offset = 0
    while true {
        // 2. 发送当前分片；空文件也发送一次。
        let end = min(offset + 512 * 1024, size)
        let chunk = UploadAttachmentChunkParams(conversationID: conversationID, executorID: executorID,
            uploadID: uploadID, fileName: file.name, mimeType: file.mime.isEmpty ? "application/octet-stream" : file.mime,
            offset: Int64(offset), data: Data(file.data.dropFirst(offset).prefix(end - offset)), final: end == size)
        let result: UploadAttachmentChunkResult
        do {
            result = try await connection.call(RuntimeMethods.attachmentUploadChunk, chunk)
        } catch let error as RuntimeConnectionError {
            // 3. 连接中断后重发同一分片。
            guard error == .notConnected || error == .unconfirmed(method: RuntimeMethods.attachmentUploadChunk.name) else { throw error }
            var reconnected = false
            for await event in await connection.events(for: .server) {
                guard case .statusChanged(let status) = event else { continue }
                if status == .connected {
                    if await connection.connectedEpoch != nil { reconnected = true; break }
                    continue
                }
                if status != .connecting && status != .reconnecting { break }
            }
            try Task.checkCancellation()
            guard reconnected else { throw error }
            continue
        }
        // 4. 按服务端回执继续，直到拿到附件引用。
        if let attachment = result.attachment { return attachment }
        guard (0...Int64(size)).contains(result.receivedSize), result.receivedSize != Int64(offset) else {
            throw AttachmentError.invalidUploadPosition
        }
        offset = Int(result.receivedSize)
    }
}
