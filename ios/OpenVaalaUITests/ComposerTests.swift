import XCTest

final class ComposerTests: XCTestCase {
    @MainActor func testRetryAfterLostReceiptKeepsOneInput() {
        continueAfterFailure = false
        let app = XCUIApplication()
        app.launchEnvironment["OPENVAALA_SERVER_LIST_FIXTURE"] = "test.ui.composer.retry.\(UUID())"
        app.launch()
        addServer(app, address: "wss://composer-retry-\(UUID().uuidString.lowercased()).example.com", token: "fixture")
        openDrawer(app)
        let row = app.staticTexts["输入测试"]
        XCTAssertTrue(row.waitForExistence(timeout: 8))
        row.tap()
        let editor = app.descendants(matching: .any).matching(identifier: "composer-text").firstMatch
        XCTAssertTrue(editor.waitForExistence(timeout: 8))
        XCTAssertTrue(app.buttons["中断本轮"].waitForExistence(timeout: 8))
        editor.tap(); editor.typeText("retry this draft")
        let send = app.buttons["发送选项"]
        send.tap(); app.buttons["排队等待"].tap()
        let error = app.staticTexts.containing(NSPredicate(format: "label CONTAINS %@", "结果未确认")).firstMatch
        XCTAssertTrue(error.waitForExistence(timeout: 8))
        XCTAssertEqual(editor.value as? String, "retry this draft")
        expandPendingInputs(app)
        XCTAssertTrue(app.staticTexts["retry this draft"].waitForExistence(timeout: 8))
        send.tap(); app.buttons["排队等待"].tap()
        let cleared = XCTNSPredicateExpectation(predicate: NSPredicate(format: "value != %@", "retry this draft"), object: editor)
        XCTAssertEqual(XCTWaiter.wait(for: [cleared], timeout: 8), .completed)
        XCTAssertEqual(app.buttons.matching(identifier: "待处理项操作").count, 1)
        XCTAssertFalse(error.exists)
    }

    @MainActor func testAttachmentsRetryQueueWithdrawAndPersistDraft() throws {
        continueAfterFailure = false
        let app = XCUIApplication()
        app.launchEnvironment["OPENVAALA_SERVER_LIST_FIXTURE"] = "test.ui.composer.\(UUID())"
        app.launchEnvironment["OPENVAALA_COMPOSER_FIXTURE"] = "1"
        app.launch()
        addServer(app, address: "wss://composer-\(UUID().uuidString.lowercased()).example.com", token: "fixture")
        openDrawer(app)
        let row = app.staticTexts["输入测试"]
        XCTAssertTrue(row.waitForExistence(timeout: 8))
        row.tap()
        let editor = app.descendants(matching: .any).matching(identifier: "composer-text").firstMatch
        XCTAssertTrue(editor.waitForExistence(timeout: 8))
        XCTAssertTrue(app.buttons["中断本轮"].waitForExistence(timeout: 5))
        attach(app, "01-empty-composer")
        app.buttons["添加附件"].tap()
        app.buttons["添加样例附件"].tap()
        XCTAssertTrue(app.descendants(matching: .any)["composer-image-thumbnail"].waitForExistence(timeout: 4))
        XCTAssertTrue(app.staticTexts["notes.txt"].exists)
        attach(app, "02-attachments")

        editor.tap(); editor.typeText("review attachments")
        let send = app.buttons["发送选项"]
        send.tap()
        XCTAssertTrue(app.buttons["补充到当前轮"].waitForExistence(timeout: 4))
        attach(app, "03-running-send-menu")
        app.buttons["排队等待"].tap()
        let error = app.staticTexts.containing(NSPredicate(format: "label CONTAINS %@", "文件上传暂不可用")).firstMatch
        XCTAssertTrue(error.waitForExistence(timeout: 5))
        XCTAssertTrue(app.staticTexts["notes.txt"].exists)
        XCTAssertFalse(app.buttons["待处理项操作"].exists)
        attach(app, "04-upload-failed")
        send.tap(); app.buttons["排队等待"].tap()
        let action = app.buttons["待处理项操作"]
        expandPendingInputs(app)
        XCTAssertTrue(action.waitForExistence(timeout: 5))
        XCTAssertTrue(app.staticTexts["review attachments"].exists)
        attach(app, "05-pending-queue")
        action.tap()
        XCTAssertTrue(app.buttons["加入当前轮"].waitForExistence(timeout: 5))
        XCTAssertTrue(app.buttons["中断后优先处理"].exists)
        attach(app, "06-pending-actions")
        app.buttons["加入当前轮"].tap()
        action.tap()
        XCTAssertTrue(app.buttons["取回编辑"].waitForExistence(timeout: 5))
        XCTAssertFalse(app.buttons["加入当前轮"].exists)
        app.buttons["取回编辑"].tap()
        XCTAssertTrue(action.waitForNonExistence(timeout: 5))
        XCTAssertTrue(app.staticTexts["notes.txt"].exists)
        XCTAssertTrue(app.descendants(matching: .any)["composer-image-thumbnail"].exists)
        XCTAssertEqual(editor.value as? String, "review attachments")
        app.terminate()
        app.launch()
        XCTAssertTrue(editor.waitForExistence(timeout: 5))
        XCTAssertEqual(editor.value as? String, "review attachments")
        XCTAssertTrue(app.staticTexts["notes.txt"].exists)
        attach(app, "07-restored-draft")
        send.tap(); app.buttons["排队等待"].tap()
        expandPendingInputs(app)
        XCTAssertTrue(action.waitForExistence(timeout: 5))
        action.tap(); app.buttons["中断后优先处理"].tap()
        XCTAssertTrue(action.waitForNonExistence(timeout: 5))
        XCTAssertNotEqual(editor.value as? String, "review attachments")

        editor.tap(); editor.typeText("discard from queue")
        send.tap(); app.buttons["排队等待"].tap()
        expandPendingInputs(app)
        XCTAssertTrue(action.waitForExistence(timeout: 5))
        editor.tap(); editor.typeText("keep local draft")
        action.tap(); app.buttons["撤回"].tap()
        XCTAssertTrue(app.buttons["确认撤回"].waitForExistence(timeout: 5))
        app.buttons["确认撤回"].tap()
        XCTAssertTrue(action.waitForNonExistence(timeout: 5))
        XCTAssertEqual(editor.value as? String, "keep local draft")
    }

    @MainActor func testRealServeSendsAndWithdrawsWhileRunning() throws {
        continueAfterFailure = false
        let env = ProcessInfo.processInfo.environment
        guard let address = env["OPENVAALA_SMOKE_ADDRESS"], let token = env["OPENVAALA_SMOKE_TOKEN"] else {
            throw XCTSkip("需要临时 serve 的地址与令牌")
        }
        let app = XCUIApplication()
        app.launch()
        addServer(app, address: address, token: token, local: true)
        openDrawer(app)
        let row = app.staticTexts["iOS 原生对话冒烟"]
        if env["OPENVAALA_SMOKE_PAGED_ROUTE"] == "1" {
            XCTAssertTrue(app.buttons["按时间"].waitForExistence(timeout: 12))
            app.buttons["按时间"].tap()
            for _ in 0..<24 where !row.isHittable { app.swipeUp(velocity: .fast) }
        }
        XCTAssertTrue(row.waitForExistence(timeout: 15))
        row.tap()
        if env["OPENVAALA_SMOKE_PAGED_ROUTE"] == "1" {
            XCTAssertTrue(app.staticTexts["Seeded fixture reply"].waitForExistence(timeout: 12))
            XCUIDevice.shared.press(.home)
            app.activate()
            XCTAssertTrue(app.staticTexts["Seeded fixture reply"].waitForExistence(timeout: 12))
            XCTAssertFalse(app.staticTexts["服务器未连接"].exists)
            attach(app, "08-real-paged-route")
        }
        let editor = app.descendants(matching: .any).matching(identifier: "composer-text").firstMatch
        XCTAssertTrue(editor.waitForExistence(timeout: 10))
        let send = app.buttons["发送"]
        editor.tap(); editor.typeText("first app message"); send.tap()
        XCTAssertTrue(app.staticTexts["收到 iOS 消息"].waitForExistence(timeout: 15))
        XCTAssertTrue(send.waitForExistence(timeout: 8))
        editor.tap(); editor.typeText("hold this turn"); send.tap()
        XCTAssertTrue(app.buttons["中断本轮"].waitForExistence(timeout: 10))
        editor.tap(); editor.typeText("withdraw this draft")
        app.buttons["发送选项"].tap(); app.buttons["排队等待"].tap()
        let action = app.buttons["待处理项操作"]
        expandPendingInputs(app)
        XCTAssertTrue(action.waitForExistence(timeout: 8))
        attach(app, "08-real-pending")
        action.tap(); app.buttons["取回编辑"].tap()
        XCTAssertTrue(action.waitForNonExistence(timeout: 8))
        XCTAssertEqual(editor.value as? String, "withdraw this draft")
        attach(app, "09-real-withdrawn")
        app.buttons["发送选项"].tap(); app.buttons["排队等待"].tap()
        expandPendingInputs(app)
        XCTAssertTrue(action.waitForExistence(timeout: 8))
        editor.tap(); editor.typeText("do not clear this edit")
        action.tap(); app.buttons["撤回"].tap(); app.buttons["确认撤回"].tap()
        XCTAssertTrue(action.waitForNonExistence(timeout: 8))
        XCTAssertEqual(editor.value as? String, "do not clear this edit")
        app.buttons["中断本轮"].tap()
        openDrawer(app)
        app.buttons["server-management"].tap()
        app.buttons["编辑127.0.0.1"].tap()
        app.buttons["删除服务器"].tap()
        app.buttons["确认删除"].tap()
        app.buttons["完成"].tap()
    }

    @MainActor private func attach(_ app: XCUIApplication, _ name: String) {
        let screenshot = XCTAttachment(screenshot: app.screenshot())
        screenshot.name = name
        screenshot.lifetime = .keepAlways
        add(screenshot)
    }
}

@MainActor func expandPendingInputs(_ app: XCUIApplication) {
    if app.buttons["待处理项操作"].isHittable { return }
    let summary = app.buttons.containing(NSPredicate(format: "label BEGINSWITH %@", "待处理（")).firstMatch
    XCTAssertTrue(summary.waitForExistence(timeout: 8))
    summary.tap()
}
