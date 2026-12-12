import RuntimeClient
import RuntimeProtocol
import SwiftUI

// 工作位置在每个执行环境内分别保留手填路径和服务端确认的路径。
struct WorkLocation {
    private(set) var executors: [ExecutorDetails]
    let preset: ExecutorSettings?
    let recent: [ConversationListEntry]
    var executorID: String
    private var drafts: [String: String] = [:]
    private var resolved: [String: String] = [:]

    init(executors: [ExecutorDetails], current: ExecutorSettings?, recent: [ConversationListEntry]) {
        self.executors = executors.filter { $0.kind != .memory }
        self.recent = recent
        let candidates = [current, recent.first?.conversation.executorSettings].compactMap { $0 }
        let available = Set(self.executors.map(\.id))
        preset = candidates.first { available.contains(Self.executor(in: $0)) }
        executorID = preset.map(Self.executor(in:)) ?? self.executors.first?.id ?? ""
    }

    // 更新可用执行环境并保留仍有效的工作位置。
    mutating func updateExecutors(_ executors: [ExecutorDetails]) {
        // 1. 更新选项，只在所选执行环境已被移除时换到另一项。
        self.executors = executors.filter { $0.kind != .memory }
        if !self.executors.contains(where: { $0.id == executorID }) { executorID = self.executors.first?.id ?? "" }
    }

    private static func executor(in settings: ExecutorSettings) -> String {
        if let id = settings.defaultExecutorID, !id.isEmpty { return id }
        return "local"
    }

    var baseDirectory: String? { preset?.workspaceDirectories?[executorID] }
    var rootDirectory: String? { executors.first { $0.id == executorID }?.workspaceDirectory }
    var directory: String {
        get { drafts[executorID] ?? baseDirectory ?? "" }
        set { drafts[executorID] = newValue }
    }
    var directoryInput: String { directory.trimmingCharacters(in: .whitespacesAndNewlines) }
    var confirmedDirectory: String? {
        let known = resolved[executorID] ?? baseDirectory
        return directoryInput.isEmpty || known != directoryInput ? nil : known
    }
    var recentDirectories: [String] {
        var paths: [String] = []
        for entry in recent {
            let settings = entry.conversation.executorSettings
            guard Self.executor(in: settings) == executorID, let path = settings.workspaceDirectories?[executorID],
                  !path.isEmpty, !paths.contains(path) else { continue }
            paths.append(path)
            if paths.count == 5 { break }
        }
        return paths
    }

    mutating func chooseDirectory(_ path: String) {
        directory = path
        resolved[executorID] = path
    }
}

struct DirectoryBrowser: View {
    let connection: RuntimeConnection
    let executorID: String
    let base: String?
    let recent: [Project]
    let recentDirectories: [String]
    let choose: (String) -> Void
    @Environment(\.dismiss) private var dismiss
    @FocusState private var pathFocused: Bool
    @State private var typedPath: String
    @State private var request: DirectoryRequest
    @State private var isLoading = true

    private struct DirectoryRequest: Equatable {
        let id = UUID()
        let path: String
        var choosesDirectory = false
    }

    private var pathInput: String { typedPath.trimmingCharacters(in: .whitespacesAndNewlines) }
    @State private var result: WorkspaceDirectories?
    @State private var error: String?

    init(connection: RuntimeConnection, executorID: String, base: String?, path: String, recent: [Project], recentDirectories: [String], choose: @escaping (String) -> Void) {
        self.connection = connection; self.executorID = executorID; self.base = base
        self.recent = recent; self.recentDirectories = recentDirectories; self.choose = choose
        _typedPath = State(initialValue: path)
        _request = State(initialValue: DirectoryRequest(path: path))
    }

    var body: some View {
        NavigationStack {
            List {
                Section {
                    TextField("输入路径", text: $typedPath, prompt: Text("默认工作目录"))
                        .textInputAutocapitalization(.never).autocorrectionDisabled().submitLabel(.go)
                        .focused($pathFocused)
                        .onSubmit { browse(pathInput) }
                        .accessibilityIdentifier("directory-path")
                }
                if isLoading { ProgressView("正在读取目录") }
                else if let error {
                    Text(error).foregroundStyle(.red).accessibilityIdentifier("directory-error")
                    Button("浏览默认目录") { browse("") }.disabled(pathInput.isEmpty)
                } else if let result {
                    Section {
                        if let parent = Self.parent(of: result.directory) {
                            Button("上一级", systemImage: "arrow.turn.left.up") { browse(parent) }
                        }
                        ForEach(result.directories ?? [], id: \.self) { name in
                            Button {
                                let separator = result.directory.contains("\\") ? "\\" : "/"
                                browse(result.directory + (result.directory.hasSuffix(separator) ? "" : separator) + name)
                            } label: { Label(name, systemImage: "folder") }
                        }
                    } header: { Text("下级目录") }
                }
                if !recent.isEmpty || !recentDirectories.isEmpty {
                    Section("常用项目") {
                        ForEach(recent, id: \.directory) { project in
                            Button { browse(project.directory) } label: {
                                Label(project.name.isEmpty ? directoryName(project.directory) : project.name, systemImage: "folder")
                            }
                        }
                        ForEach(recentDirectories.filter { path in !recent.contains { $0.directory == path } }, id: \.self) { item in
                            Button { browse(item) } label: { Label(directoryName(item), systemImage: "folder") }
                        }
                    }
                }
            }
            .safeAreaInset(edge: .bottom, spacing: 0) {
                if let result {
                    VStack(alignment: .leading, spacing: 4) {
                        Text("当前浏览目录").font(.caption).foregroundStyle(.secondary)
                        Text(verbatim: result.directory).font(.footnote.monospaced()).textSelection(.enabled)
                            .accessibilityIdentifier("directory-current")
                    }
                    .frame(maxWidth: .infinity, alignment: .leading).padding(16)
                    .background(AppTheme.sheet)
                    .overlay(alignment: .top) { Divider() }
                }
            }
            .navigationTitle("浏览目录").navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("取消") { dismiss() } }
                ToolbarItem(placement: .confirmationAction) {
                    Button("选用") {
                        if let result, result.directory == pathInput {
                            choose(result.directory); dismiss()
                        } else { browse(pathInput, choose: true) }
                    }.disabled(isLoading).accessibilityIdentifier("directory-confirm")
                }
            }
            .task(id: request) {
                let requested = request
                do {
                    let page = try await connection.call(RuntimeMethods.executorListDirectories,
                        ListDirectoriesParams(executorID: executorID, directory: requested.path, baseDirectory: base))
                    guard !Task.isCancelled, request == requested else { return }
                    result = page
                    isLoading = false
                    guard pathInput == requested.path else { return }
                    typedPath = page.directory
                    if requested.choosesDirectory { choose(page.directory); dismiss() }
                } catch {
                    guard !Task.isCancelled, request == requested else { return }
                    isLoading = false
                    if pathInput == requested.path {
                        self.error = error.localizedDescription
                        pathFocused = !requested.path.isEmpty
                    }
                }
            }
        }
        .presentationBackground(AppTheme.sheet)
    }

    private func browse(_ path: String, choose: Bool = false) {
        typedPath = path
        result = nil
        error = nil
        isLoading = true
        pathFocused = false
        request = DirectoryRequest(path: path, choosesDirectory: choose)
    }

    static func parent(of path: String) -> String? {
        let trimmed = path.reversed().drop(while: { $0 == "/" || $0 == "\\" }).reversed()
        guard let boundary = trimmed.lastIndex(where: { $0 == "/" || $0 == "\\" }) else { return nil }
        let prefix = trimmed[..<boundary]
        return prefix.isEmpty || prefix.last == ":" ? String(trimmed[...boundary]) : String(prefix)
    }
}
