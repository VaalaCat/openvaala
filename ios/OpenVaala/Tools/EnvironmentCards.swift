import RuntimeProtocol
import SwiftUI

struct EnvironmentCards: View {
    let kind: ToolKind
    let args: JSONValue?
    let result: JSONValue?

    var body: some View {
        switch kind {
        case .list_executors:
            let records = result?["executors"]?.array ?? []
            if result != nil { Text("\(records.count) 个执行环境") }
            ForEach(Array(records.enumerated()), id: \.offset) { _, executor in
                let id = executor["id"]?.string ?? "执行环境"
                VStack(alignment: .leading, spacing: 4) {
                    HStack(spacing: 8) {
                        Text(verbatim: id).fontWeight(.semibold)
                        if id == result?["default_executor_id"]?.string { Text("默认").foregroundStyle(.secondary) }
                    }
                    ToolFact("类型", executor["kind"]?.string)
                    ToolFact("工作目录", executor["workspace_directory"]?.string)
                    ToolFact("说明", executor["description"]?.string)
                    if executor["is_dynamic"]?.isTrue == true { Text("动态环境") }
                    if let tools = executor["tools"]?.array { ToolFact("工具", "\(tools.count) 项") }
                    ForEach(Array((executor["mcp_servers"]?.array ?? []).enumerated()), id: \.offset) { _, server in
                        ToolFact(server["server_id"]?.string ?? "MCP", server["error"]?.string ?? server["status"]?.string)
                    }
                }
                Divider()
            }
        case .list_skills, .search_skills:
            ToolFact("查询", args?["query"]?.string)
            let skills = result?["skills"]?.array ?? result?.array ?? []
            if result != nil { Text("\(skills.count) 项技能") }
            ForEach(Array(skills.enumerated()), id: \.offset) { _, skill in
                VStack(alignment: .leading, spacing: 4) {
                    Text(skill["name"]?.string ?? skill.string ?? "技能").fontWeight(.semibold)
                    ToolFact("说明", skill["description"]?.string)
                    ToolFact("来源", skill["source"]?.string ?? skill["path"]?.string)
                }
            }
        case .get_skill:
            let file = args?["file"]?.string
            ToolFact("技能", args?["name"]?.string)
            ToolFact("文件", file)
            if let text = result?.string ?? result?["text"]?.string {
                if file == nil || file?.lowercased().hasSuffix(".md") == true { MarkdownMessageView(source: text).equatable() }
                else { ToolOutput(title: "文件内容", text: text) }
            }
        default: EmptyView()
        }
    }
}
