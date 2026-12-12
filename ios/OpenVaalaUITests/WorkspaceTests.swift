import XCTest

final class WorkspaceTests: XCTestCase {
    @MainActor func testWorkspaceLight() { exerciseWorkspace(dark: false) }
    @MainActor func testWorkspaceDark() { exerciseWorkspace(dark: true) }

    @MainActor private func exerciseWorkspace(dark: Bool) {
        continueAfterFailure = false
        let app = XCUIApplication()
        let suffix = dark ? "dark" : "light"
        app.launchEnvironment["OPENVAALA_SERVER_LIST_FIXTURE"] = "test.ui.workspace.\(UUID())"
        if dark { app.launchEnvironment["OPENVAALA_STAGE_TWO_DARK"] = "1" }
        app.launch()
        XCTAssertTrue(app.buttons["添加服务器"].waitForExistence(timeout: 10))
        app.buttons["添加服务器"].tap()
        let address = app.textFields["server-address"]
        XCTAssertTrue(address.waitForExistence(timeout: 8))
        address.tap()
        address.typeText("wss://workspace-ui-truncated-\(UUID().uuidString.prefix(8)).example.com")
        let token = app.secureTextFields.firstMatch
        token.tap(); token.typeText("fixture")
        app.buttons["保存"].tap()
        let drawer = app.buttons["conversation-drawer"]
        XCTAssertTrue(drawer.waitForExistence(timeout: 8)); drawer.tap()
        let root = app.staticTexts["同步笔记"].firstMatch
        XCTAssertTrue(root.waitForExistence(timeout: 8)); root.tap()
        XCTAssertTrue(app.staticTexts["发布报告"].waitForExistence(timeout: 8))
        let switcher = app.buttons["session-switcher"]
        XCTAssertTrue(switcher.waitForExistence(timeout: 8)); switcher.tap()
        let child = app.buttons["session-tree-branch"]
        XCTAssertTrue(child.waitForExistence(timeout: 8)); child.tap()
        XCTAssertTrue(app.staticTexts["这是子会话的回复"].waitForExistence(timeout: 8))
        XCTAssertTrue(switcher.waitForExistence(timeout: 8)); switcher.tap()
        let newTerminal = app.buttons["workspace-new-terminal"]
        XCTAssertTrue(newTerminal.waitForExistence(timeout: 8)); newTerminal.tap()
        let warning = app.descendants(matching: .any)["terminal-truncated"].firstMatch
        XCTAssertTrue(warning.waitForExistence(timeout: 8))
        let enter = app.buttons["Enter"]
        XCTAssertTrue(enter.waitForExistence(timeout: 8))
        XCTAssertGreaterThanOrEqual(enter.frame.height, 44)
        capture(app, "03-terminal-truncated-\(suffix)")
        XCTAssertTrue(enter.isHittable)
        capture(app, "02-terminal-live-\(suffix)")
        XCTAssertTrue(switcher.isHittable); switcher.tap()
        let main = app.buttons["session-tree-root"]
        XCTAssertTrue(main.waitForExistence(timeout: 8)); main.tap()
        let editor = app.descendants(matching: .any)["composer-text"].firstMatch
        XCTAssertTrue(editor.waitForExistence(timeout: 8)); editor.tap(); editor.typeText("/btw")
        let suggestion = app.descendants(matching: .any)["slash-command-suggestions"].firstMatch
        XCTAssertTrue(suggestion.waitForExistence(timeout: 8))
        XCTAssertTrue(app.staticTexts["带着当前对话的问题，另开一个旁支"].waitForExistence(timeout: 5))
        capture(app, "05-btw-slash-\(suffix)")
        editor.typeText(" How should we verify the release?")
        let send = app.buttons["打开旁支"]
        XCTAssertTrue(send.waitForExistence(timeout: 8)); send.tap()
        let reply = app.staticTexts["发布前先检查构建产物，再验证暂存环境。"]
        XCTAssertTrue(reply.waitForExistence(timeout: 10))
        XCTAssertFalse(app.staticTexts["旁支不应显示的主对话历史"].exists)
        XCTAssertTrue(switcher.isHittable)
        capture(app, "06-btw-side-\(suffix)")
        switcher.tap()
        let terminal = app.staticTexts["发布终端"].firstMatch
        XCTAssertTrue(terminal.waitForExistence(timeout: 8))
        XCTAssertTrue(app.staticTexts["临时对话"].firstMatch.exists)
        capture(app, "01-workspace-sheet-\(suffix)")
        terminal.tap()
        XCTAssertTrue(enter.waitForExistence(timeout: 8)); enter.tap()
        XCTAssertTrue(app.buttons["terminal-restart"].waitForExistence(timeout: 8))
        capture(app, "04-terminal-exited-\(suffix)")
    }

    @MainActor private func capture(_ app: XCUIApplication, _ name: String) {
        let attachment = XCTAttachment(screenshot: app.screenshot())
        attachment.name = name
        attachment.lifetime = .keepAlways
        add(attachment)
    }
}

extension WorkspaceTests {
    @MainActor func testLiveTerminalLight() throws { try captureLiveTerminal(dark: false) }
    @MainActor func testLiveTerminalDark() throws { try captureLiveTerminal(dark: true) }

    @MainActor private func captureLiveTerminal(dark: Bool) throws {
        let marker = URL(fileURLWithPath: "/tmp/openvaala-workspace-ui-live-path")
        guard let tokenFile = try? String(contentsOf: marker, encoding: .utf8).trimmingCharacters(in: .whitespacesAndNewlines),
              FileManager.default.isReadableFile(atPath: tokenFile) else { throw XCTSkip("需要专用 serve 的令牌文件路径") }
        continueAfterFailure = false
        let app = XCUIApplication()
        app.launchEnvironment["OPENVAALA_SERVER_LIST_FIXTURE"] = "test.ui.workspace.live.\(UUID())"
        app.launchEnvironment["OPENVAALA_WORKSPACE_VISUAL_LAB"] = tokenFile
        if dark { app.launchEnvironment["OPENVAALA_STAGE_TWO_DARK"] = "1" }
        app.launch()
        let drawer = app.buttons["conversation-drawer"]
        XCTAssertTrue(drawer.waitForExistence(timeout: 10)); drawer.tap()
        let source = app.staticTexts["工作区真实终端验收"].firstMatch
        XCTAssertTrue(source.waitForExistence(timeout: 10)); source.tap()
        let switcher = app.buttons["session-switcher"]
        XCTAssertTrue(switcher.waitForExistence(timeout: 10)); switcher.tap()
        let add = app.buttons["workspace-new-terminal"]
        XCTAssertTrue(add.waitForExistence(timeout: 10)); add.tap()
        let enter = app.buttons["Enter"]
        XCTAssertTrue(enter.waitForExistence(timeout: 10))
        let screen = app.coordinate(withNormalizedOffset: CGVector(dx: 0.55, dy: 0.34))
        screen.tap()
        app.typeText("printf '\\033]0;Workspace PTY\\007\\033[H\\033[2J\\033[3J'; echo pid=$fish_pid; pwd; stty size; printf '\\033[32mPASS\\033[0m artifact check\\n\\033[33mWAIT\\033[0m staging verification\\n'; sleep 3")
        enter.tap()
        XCTAssertTrue(app.navigationBars["Workspace PTY"].waitForExistence(timeout: 10))
        capture(app, "02-terminal-live-\(dark ? "dark" : "light")")
        app.typeText("echo DONE; exit 7")
        enter.tap()
        XCTAssertTrue(app.buttons["terminal-restart"].waitForExistence(timeout: 10))
        capture(app, "04-terminal-exited-\(dark ? "dark" : "light")")
    }
}
