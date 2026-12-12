import RuntimeProtocol
import Testing
@testable import OpenVaala

struct ToolCardTests {
    @Test(arguments: [
        ("Run mcp__openvaala__read_file", "read_file"), ("mcp_openvaala_glob", "glob"), ("openvaala/terminal_capture", "terminal_capture"),
        ("mcp__openvaala__write_file", "write_file"), ("mcp__foreign__bash", "mcp__foreign__bash"),
        ("openvaala/unknown_tool", "openvaala/unknown_tool"), ("bash", "bash")
    ])
    func normalizesOnlyKnownOpenVaalaTools(input: String, expected: String) {
        #expect(normalizeToolName(input) == expected)
    }

    @Test(arguments: [("{\"path\":\"a.swift\"}", JSONValue.object(["path": .string("a.swift")])),
                      ("[1]", .array([.integer(1)])), ("null", .null), ("true", .bool(true)), ("{\"path\":", nil)])
    func parsesCompleteArgumentsAndLeavesPartialInputUnparsed(input: String, expected: JSONValue?) {
        #expect(parseToolArguments(input) == expected)
    }

    @Test(arguments: [("12: first\n13: second\n", "first\nsecond\n", 12, 13), ("plain", "plain", nil, nil)])
    func readFileLineNumbersAreMetadata(source: String, text: String, first: Int?, last: Int?) {
        let content = ReadFileLines(source)
        #expect(content.text == text)
        #expect(content.first == first)
        #expect(content.last == last)
    }

    @Test(arguments: ["bash", "get_skill", "mcp__remote__bash"])
    func unwrapsACPTextOnlyForKnownTools(_ name: String) {
        let text = #"{"status":"exited"}"#
        let value: JSONValue = .array([.object(["type": .string("content"), "content": .object(["type": .string("text"), "text": .string(text)])])])
        let expected: JSONValue = switch name {
        case "bash": .object(["status": .string("exited")])
        case "get_skill": .string(text)
        default: value
        }
        #expect(unpackToolResult(name: name, value) == expected)
        let mixed: JSONValue = .array([value, .object(["type": .string("image")])])
        #expect(unpackToolResult(name: name, mixed) == mixed)
    }
}
