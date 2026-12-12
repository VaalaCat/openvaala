import XCTest

final class GlobalSettingsUITests: XCTestCase {
    @MainActor func testEmptySettings() {
        let app = XCUIApplication()
        app.launchEnvironment["OPENVAALA_SERVER_LIST_FIXTURE"] = "test.ui.settings.empty.\(UUID())"
        app.launch()
        tap(app.navigationBars.buttons["global-settings"].firstMatch)
        XCTAssertTrue(app.staticTexts["请先添加服务器档案"].waitForExistence(timeout: 5))
        XCTAssertTrue(app.descendants(matching: .any)["terminal-font-size"].firstMatch.exists)
    }

    @MainActor func testLiveLight() throws { try captureLive(dark: false) }
    @MainActor func testLiveDark() throws { try captureLive(dark: true) }

    @MainActor private func captureLive(dark: Bool) throws {
        let marker = URL(fileURLWithPath: "/tmp/openvaala-settings-ui-live-path")
        guard let tokenFile = try? String(contentsOf: marker, encoding: .utf8).trimmingCharacters(in: .whitespacesAndNewlines),
              FileManager.default.isReadableFile(atPath: tokenFile) else { throw XCTSkip("需要隔离测试服务") }
        continueAfterFailure = false
        let app = XCUIApplication()
        app.launchEnvironment["OPENVAALA_SERVER_LIST_FIXTURE"] = "test.ui.settings.visual.\(UUID())"
        app.launchEnvironment["OPENVAALA_WORKSPACE_VISUAL_LAB"] = tokenFile
        if dark { app.launchEnvironment["OPENVAALA_STAGE_TWO_DARK"] = "1" }
        app.launch()
        func shot(_ name: String) { capture(app, name, dark: dark) }
        func row(_ label: String) -> XCUIElement { app.staticTexts[label].firstMatch }
        func back(_ title: String) { tap(app.navigationBars[title].buttons.firstMatch) }
        func cancel() { tap(app.navigationBars.buttons["取消"]) }
        tap(app.buttons["conversation-drawer"])
        tap(app.buttons["global-settings"].firstMatch)
        XCTAssertTrue(row("已连接").waitForExistence(timeout: 10))
        shot("01-settings")
        tap(app.descendants(matching: .any)["body-font"].firstMatch)
        shot("02-local")
        tap(app.buttons["系统"].firstMatch)
        tap(row("模型与提供方")); XCTAssertTrue(row("visual").waitForExistence(timeout: 8)); shot("03-providers")
        tap(row("visual")); XCTAssertTrue(app.secureTextFields.firstMatch.waitForExistence(timeout: 8)); XCTAssertTrue(row("已配置，留空保留原密钥").exists || row("未配置，可以留空").exists); shot("04-provider-edit"); cancel()
        tap(app.buttons["provider-default-model"].firstMatch); XCTAssertTrue(app.navigationBars["默认模型"].waitForExistence(timeout: 8)); shot("05-default-model"); cancel()
        back("模型与提供方")
        tap(row("Agent")); XCTAssertTrue(row("visual").waitForExistence(timeout: 8)); shot("06-agents")
        tap(row("visual")); XCTAssertTrue(app.navigationBars["编辑 Agent"].waitForExistence(timeout: 8)); XCTAssertTrue(row("留空继承默认值").exists); shot("07-agent-edit"); cancel()
        back("Agent")
        tap(row("执行环境")); XCTAssertTrue(row("visual-ssh").waitForExistence(timeout: 8)); shot("08-executors")
        tap(row("visual-ssh")); XCTAssertTrue(app.navigationBars["编辑执行环境"].waitForExistence(timeout: 8)); shot("09-executor-edit")
        tap(app.buttons["测试连接"].firstMatch); XCTAssertTrue(row("连接成功").waitForExistence(timeout: 15)); shot("10-executor-test-success"); cancel()
        tap(row("visual-ssh"))
        let directory = app.textFields["executor-directory"]
        tap(directory); directory.typeText("-missing\n")
        tap(app.buttons["测试连接"].firstMatch)
        XCTAssertTrue(row("无法访问远端工作目录").waitForExistence(timeout: 15))
        if app.keyboards.firstMatch.exists { app.swipeDown(); app.swipeUp() }
        XCTAssertFalse(app.keyboards.firstMatch.exists)
        shot("11-executor-test-error")
        cancel(); tap(app.buttons["放弃修改"])
        back("执行环境")
        tap(row("Hooks 与 Skills")); XCTAssertTrue(row("Stop").firstMatch.waitForExistence(timeout: 8)); shot("12-hooks")
        tap(app.buttons["Skills"].firstMatch); XCTAssertTrue(row("默认 Agent 可用的 Skills").waitForExistence(timeout: 8)); shot("13-skills")
    }

    @MainActor func testMCPAndModelToggleLight() { captureMCPAndModelToggle(dark: false) }
    @MainActor func testMCPAndModelToggleDark() { captureMCPAndModelToggle(dark: true) }

    @MainActor private func captureMCPAndModelToggle(dark: Bool) {
        continueAfterFailure = false
        let app = XCUIApplication()
        app.launchEnvironment["OPENVAALA_SERVER_LIST_FIXTURE"] = "test.ui.settings.samples.\(UUID())"
        if dark { app.launchEnvironment["OPENVAALA_STAGE_TWO_DARK"] = "1" }
        app.launch()
        addServer(app, address: "wss://settings-samples.example.com", token: "fixture")
        tap(app.buttons["conversation-drawer"])
        tap(app.buttons["drawer-conversation-same-id"].firstMatch)
        tap(app.buttons["conversation-drawer"])
        tap(app.buttons["global-settings"].firstMatch)
        tap(app.staticTexts["Hooks 与 Skills"].firstMatch)
        tap(app.buttons["MCP"].firstMatch)
        let service = app.staticTexts["fixture-mcp"].firstMatch
        XCTAssertTrue(service.waitForExistence(timeout: 8))
        XCTAssertTrue(app.staticTexts["已连接"].exists || service.value as? String == "已连接")
        XCTAssertTrue(app.staticTexts["local"].exists)
        XCTAssertTrue(app.staticTexts["1 个工具"].exists)
        XCTAssertFalse(app.switches.firstMatch.exists)
        capture(app, "15-mcp-conversation", dark: dark)

        tap(app.navigationBars["Hooks 与 Skills"].buttons.firstMatch)
        tap(app.staticTexts["模型与提供方"].firstMatch)
        tap(app.buttons["添加提供方"].firstMatch)
        tap(app.buttons["打开提供方目录"].firstMatch)
        tap(app.descendants(matching: .any)["provider-catalog"].firstMatch)
        tap(app.buttons["目录示例"].firstMatch)
        let toggle = app.switches["catalog-model"].firstMatch
        XCTAssertTrue(toggle.waitForExistence(timeout: 8))
        toggle.coordinate(withNormalizedOffset: CGVector(dx: 0.94, dy: 0.5)).tap()
        XCTAssertEqual(toggle.value as? String, "1")
        capture(app, "model-toggle", dark: dark)
    }

    @MainActor func testOfflineLight() { captureOffline(dark: false) }
    @MainActor func testOfflineDark() { captureOffline(dark: true) }

    @MainActor private func captureOffline(dark: Bool) {
        continueAfterFailure = false
        let app = XCUIApplication()
        app.launchEnvironment["OPENVAALA_SERVER_LIST_FIXTURE"] = "test.ui.settings.offline.\(UUID())"
        if dark { app.launchEnvironment["OPENVAALA_STAGE_TWO_DARK"] = "1" }
        app.launch()
        addServer(app, address: "wss://settings-offline.example.com", token: "offline")
        tap(app.buttons["conversation-drawer"]); tap(app.buttons["global-settings"].firstMatch)
        XCTAssertTrue(app.staticTexts["正在重新连接"].waitForExistence(timeout: 10))
        capture(app, "14-offline-switcher", dark: dark)
    }

    @MainActor private func tap(_ element: XCUIElement) {
        XCTAssertTrue(element.waitForExistence(timeout: 10))
        element.tap()
    }

    @MainActor private func capture(_ app: XCUIApplication, _ page: String, dark: Bool) {
        let attachment = XCTAttachment(screenshot: app.screenshot())
        attachment.name = "\(page)-\(dark ? "dark" : "light")"
        attachment.lifetime = .keepAlways
        add(attachment)
    }
}
