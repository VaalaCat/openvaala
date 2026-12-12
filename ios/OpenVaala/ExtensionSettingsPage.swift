import RuntimeProtocol
import SwiftUI

struct ExtensionSettingsPage: View {
    enum Category: String, CaseIterable { case hooks = "Hooks", skills = "Skills", mcp = "当前对话的 MCP 服务" }
    let server: SettingsServer
    let conversationID: ConversationID?
    @State private var category = Category.hooks
    @State private var hooks: [HookInfo]?
    @State private var skills: [SkillInfo]?
    @State private var mcp: [MCPServerInfo]?
    @State private var error: String?
    @State private var revision = 0

    var body: some View {
        List {
            Group {
                Picker("扩展", selection: $category) {
                    ForEach(Category.allCases, id: \.self) { Text($0 == .mcp ? "MCP" : $0.rawValue).tag($0) }
                }.pickerStyle(.segmented)
                if let error {
                    Text(error).font(.footnote).foregroundStyle(AppTheme.dangerText)
                    Button("重试读取") { revision += 1 }
                } else {
                    switch category {
                    case .hooks:
                        settingsSection("Hooks") {
                            if let hooks {
                                if hooks.isEmpty { Text("没有配置 Hooks").foregroundStyle(AppTheme.secondaryInk) }
                                ForEach(Array(hooks.enumerated()), id: \.offset) { _, hook in
                                    VStack(alignment: .leading, spacing: 5) {
                                        settingsValue(hook.event.rawValue, "\(hook.timeoutSeconds) 秒")
                                        if let matcher = hook.matcher, !matcher.isEmpty { Text(matcher).foregroundStyle(AppTheme.secondaryInk) }
                                        Text(hook.sourcePath).foregroundStyle(AppTheme.secondaryInk)
                                        if let plugin = hook.pluginName { Text(plugin).foregroundStyle(AppTheme.secondaryInk) }
                                    }.font(.subheadline).frame(minHeight: 44)
                                }
                            } else { ProgressView("正在读取 Hooks") }
                        }
                    case .skills:
                        settingsSection("默认 Agent 可用的 Skills") {
                            if let skills {
                                if skills.isEmpty { Text("没有可用的 Skills").foregroundStyle(AppTheme.secondaryInk) }
                                ForEach(Array(skills.enumerated()), id: \.offset) { _, skill in
                                    NavigationLink {
                                        SkillSettingsDetail(server: server, name: skill.name)
                                    } label: {
                                        VStack(alignment: .leading, spacing: 5) {
                                            Text(skill.name).foregroundStyle(.primary)
                                            Text(skill.description).foregroundStyle(AppTheme.secondaryInk)
                                            Text(skill.path).foregroundStyle(AppTheme.secondaryInk)
                                            Text(skill.executor).foregroundStyle(AppTheme.secondaryInk)
                                        }.font(.subheadline).frame(minHeight: 44)
                                    }
                                }
                            } else { ProgressView("正在读取 Skills") }
                        }
                    case .mcp:
                        settingsSection(category.rawValue) {
                            if conversationID == nil { Text("请在这台服务器打开一个对话后查看").foregroundStyle(AppTheme.secondaryInk) }
                            else if let mcp {
                                if mcp.isEmpty { Text("此对话没有 MCP 服务").foregroundStyle(AppTheme.secondaryInk) }
                                ForEach(Array(mcp.enumerated()), id: \.offset) { _, service in MCPServiceRow(service: service) }
                            } else { ProgressView("正在读取 MCP 服务") }
                        }
                    }
                }
            }.listRowInsets(settingsRowInsets)
        }.environment(\.defaultMinListRowHeight, 44).navigationTitle("Hooks 与 Skills").navigationBarTitleDisplayMode(.inline)
            .task(id: "\(category.rawValue):\(revision)") { await load(category) }
            .refreshable { await load(category) }
    }

    private func load(_ requested: Category) async {
        error = nil
        do {
            switch requested {
            case .hooks:
                let result = try await server.connection.call(RuntimeMethods.hookList, .init(), connectedEpoch: server.connectedEpoch)
                try Task.checkCancellation()
                hooks = (result.hooks ?? []).compactMap { $0 }
            case .skills:
                let result = try await server.connection.call(RuntimeMethods.skillList, .init(agentName: "default", executorSettings: .init()), connectedEpoch: server.connectedEpoch)
                try Task.checkCancellation()
                skills = result ?? []
            case .mcp:
                guard let conversationID else { return }
                let result = try await server.connection.call(RuntimeMethods.mcpServerList, .init(conversationID: conversationID), connectedEpoch: server.connectedEpoch)
                try Task.checkCancellation()
                mcp = result.servers ?? []
            }
        } catch where !Task.isCancelled && requested == category { self.error = settingsErrorText(error) } catch {}
    }
}

private struct SkillSettingsDetail: View {
    let server: SettingsServer
    let name: String
    @State private var content: String?
    @State private var error: String?
    @State private var revision = 0

    var body: some View {
        ScrollView {
            if let content { Text(verbatim: content).textSelection(.enabled).frame(maxWidth: .infinity, alignment: .leading) }
            else if let error {
                VStack(spacing: 12) { Text(error).foregroundStyle(AppTheme.dangerText); Button("重试读取") { revision += 1 } }
            } else { ProgressView("正在读取 SKILL.md") }
        }.contentMargins(AppTheme.contentInset).navigationTitle(name).navigationBarTitleDisplayMode(.inline)
            .task(id: revision) {
                error = nil
                do {
                    let result = try await server.connection.call(RuntimeMethods.skillGet, .init(name: name, agentName: "default", executorSettings: .init()), connectedEpoch: server.connectedEpoch)
                    try Task.checkCancellation()
                    content = result.content
                } catch where !Task.isCancelled { self.error = settingsErrorText(error) } catch {}
            }
    }
}
