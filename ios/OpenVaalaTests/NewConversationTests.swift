import RuntimeProtocol
import Testing
@testable import OpenVaala

struct NewConversationTests {
    @Test(arguments: ["selected", "recent", "empty"])
    func workLocationUsesCurrentThenRecentThenRoot(_ source: String) {
        let executors = [ExecutorDetails(id: "memory", kind: .memory),
                         ExecutorDetails(id: "local", kind: .local, workspaceDirectory: "/root"),
                         ExecutorDetails(id: "remote", kind: .ssh)]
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
