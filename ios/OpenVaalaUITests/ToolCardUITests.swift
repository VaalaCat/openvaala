import XCTest

final class ToolCardUITests: XCTestCase {
    @MainActor func testToolHistoryRendersAllRegisteredCardsAndPreviews() throws {
        continueAfterFailure = false
        let app = XCUIApplication()
        app.launchEnvironment["OPENVAALA_SERVER_LIST_FIXTURE"] = "test.ui.tools.\(UUID())"
        app.launch()
        app.buttons["添加服务器"].tap()
        let url = app.textFields["server-address"]
        XCTAssertTrue(url.waitForExistence(timeout: 5))
        url.tap()
        url.typeText("wss://tools.example.com")
        let token = app.secureTextFields.firstMatch
        token.tap()
        token.typeText("fixture")
        app.buttons["保存"].tap()

        let groups: [(title: String, names: [String], screenshot: String, detail: String?, marker: String?)] = [
            ("命令与终端", ["bash", "read_command_output", "write_stdin", "stop_command", "list_commands", "terminal_list", "terminal_open", "terminal_close", "terminal_send_keys", "terminal_capture"], "01-command-terminal", "read_command_output", "One assertion failed."),
            ("文件与补丁", ["read_file", "glob", "grep", "apply_patch"], "02-file-patch", "apply_patch", "missing.txt 不存在"),
            ("协作与 Agent", ["spawn_agent", "send_message", "wait_agent", "interrupt_agent", "list_agents", "read_session_history", "list_agent_definitions", "get_agent_options", "set_agent_option", "reload_agent"], "03-agents", "get_agent_options", "只读（当前值）"),
            ("World 记录", ["send_world_message", "list_world_peers", "get_world_message", "inspect_world_peer", "read_world_conversation", "interrupt_world_session"], "04-world", "get_world_message", "远程已回复"),
            ("执行环境与技能", ["list_executors", "list_skills", "search_skills", "get_skill", "mcp__demo__unknown"], "05-environment", "get_skill", "审阅说明")
        ]
        for group in groups {
            openDrawer(app)
            let row = app.staticTexts[group.title].firstMatch
            XCTAssertTrue(row.waitForExistence(timeout: 8))
            row.tap()
            let timeline = app.descendants(matching: .any).matching(identifier: "conversation-timeline").firstMatch
            XCTAssertTrue(timeline.waitForExistence(timeout: 6))
            let process = app.buttons["process-group"].firstMatch
            XCTAssertTrue(process.waitForExistence(timeout: 5))
            XCTAssertFalse(card(group.names[0], in: app).exists)
            let toolCount = group.names.count + (group.title == "命令与终端" ? 1 : 0)
            XCTAssertTrue(process.label.contains("执行 \(toolCount) 次工具"), process.label)
            attach(app, group.screenshot + "-collapsed")
            process.tap()
            for name in group.names {
                let query = card(name, in: app)
                if !query.exists { timeline.swipeDown() }
                XCTAssertTrue(query.exists, "缺少 \(name)")
            }
            XCTAssertFalse(card("result", in: app).exists, "调用和返回结果必须合并")
            attach(app, group.screenshot)
            if let name = group.detail, let marker = group.marker {
                let row = card(name, in: app)
                reveal(row, in: timeline)
                row.tap()
                XCTAssertTrue(app.staticTexts[marker].firstMatch.waitForExistence(timeout: 5), "展开 \(name) 后未显示 \(marker)")
                attach(app, group.screenshot + "-detail")
                row.tap()
            }
            if group.title == "文件与补丁" {
                try checkImages(in: app)
            }
            if group.title == "执行环境与技能" {
                card("mcp__demo__unknown", in: app).tap()
                XCTAssertTrue(app.staticTexts.containing(NSPredicate(format: "label CONTAINS %@", "保留原始结果")).firstMatch.waitForExistence(timeout: 5))
                attach(app, "08-unknown")
            }
        }
    }

    @MainActor private func card(_ name: String, in app: XCUIApplication) -> XCUIElement {
        app.descendants(matching: .any).matching(identifier: "tool-card-\(name)").firstMatch
    }

    @MainActor private func checkImages(in app: XCUIApplication) throws {
        let previews = app.buttons.matching(identifier: "preview-image")
        let timeline = app.descendants(matching: .any).matching(identifier: "conversation-timeline").firstMatch
        reveal(previews.firstMatch, in: timeline)
        XCTAssertEqual(previews.count, 3, "消息图片和 Markdown 图片都应进入预览")
        for index in [0, 2] {
            let preview = previews.element(boundBy: index)
            reveal(preview, in: timeline)
            preview.tap()
            XCTAssertTrue(app.images["fullscreen-image"].waitForExistence(timeout: 5))
            if index == 0 {
                let indicator = app.staticTexts["gallery-page-indicator"]
                XCTAssertTrue(indicator.label.contains("第 1 张"))
                app.images["fullscreen-image"].firstMatch.swipeLeft()
                let second = NSPredicate(format: "label CONTAINS %@", "第 2 张")
                expectation(for: second, evaluatedWith: indicator)
                waitForExpectations(timeout: 5)
                XCTAssertTrue(app.buttons["分享或存储图片"].isHittable)
                attach(app, "15-image-preview-light")
            }
            attach(app, index == 0 ? "06-message-image" : "06-markdown-image")
            app.buttons["关闭预览"].tap()
        }
        let file = card("read_file", in: app)
        reveal(file, in: timeline)
        file.tap()
        let image = app.buttons["ACP 工具图片"]
        XCTAssertTrue(image.waitForExistence(timeout: 5))
        reveal(image, in: timeline)
        image.tap()
        XCTAssertTrue(app.images["fullscreen-image"].waitForExistence(timeout: 5))
        attach(app, "07-acp-image")
        app.buttons["关闭预览"].tap()
    }

    @MainActor private func reveal(_ element: XCUIElement, in timeline: XCUIElement) {
        for _ in 0..<4 where !element.isHittable {
            if element.exists, element.frame.midY > timeline.frame.midY { timeline.swipeUp() }
            else { timeline.swipeDown() }
        }
        XCTAssertTrue(element.isHittable)
    }

    @MainActor private func attach(_ app: XCUIApplication, _ name: String) {
        let screenshot = XCTAttachment(screenshot: app.screenshot())
        screenshot.name = name
        screenshot.lifetime = .keepAlways
        add(screenshot)
    }
}
