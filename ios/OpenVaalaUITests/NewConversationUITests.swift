import XCTest

final class NewConversationUITests: XCTestCase {
    @MainActor func testCreatesWithDynamicOptionsAndRetriesFirstInputOnSameConversation() {
        continueAfterFailure = false
        let app = XCUIApplication()
        app.launchEnvironment["OPENVAALA_SERVER_LIST_FIXTURE"] = "test.ui.new.\(UUID())"
        app.launchEnvironment["OPENVAALA_COMPOSER_FIXTURE"] = "1"
        app.launch()
        addServer(app, address: "wss://new-\(UUID().uuidString.lowercased()).example.com", token: "fixture")
        openDrawer(app)
        let history = app.staticTexts["同步笔记"]
        XCTAssertTrue(history.waitForExistence(timeout: 8))
        history.tap()
        XCTAssertTrue(app.buttons["new-conversation-toolbar"].waitForExistence(timeout: 8))
        openForm(app)
        let directory = app.buttons["new-directory"]
        XCTAssertTrue(directory.waitForExistence(timeout: 8))
        XCTAssertEqual(directory.value as? String, "/workspace/demo")
        app.buttons["first-model-controls"].tap()
        XCTAssertTrue(app.buttons["high"].waitForExistence(timeout: 8))
        app.buttons["完成"].tap()
        attach(app, "01-new-default")

        directory.tap()
        let src = app.buttons["src"]
        XCTAssertTrue(src.waitForExistence(timeout: 8))
        src.tap()
        XCTAssertTrue(app.staticTexts["directory-current"].waitForExistence(timeout: 8))
        attach(app, "02-directory-browser")
        app.buttons["directory-confirm"].tap()
        XCTAssertEqual(directory.value as? String, "/workspace/demo/src")
        app.buttons["new-agent"].tap()
        app.buttons["studio"].tap()
        app.buttons["first-model-controls"].tap()
        XCTAssertTrue(app.buttons["new-option-workflow"].waitForExistence(timeout: 8))
        XCTAssertFalse(app.buttons["new-reasoning"].exists)
        app.buttons["Studio Dynamic"].tap()
        app.buttons["完成"].tap()
        XCTAssertTrue(app.buttons["first-model-controls"].label.contains("Studio Dynamic"))
        app.buttons["first-model-controls"].tap()
        app.buttons["new-model-studio/small"].tap()
        app.buttons["new-option-workflow"].tap(); app.buttons["Code"].tap()
        XCTAssertTrue(app.buttons["new-option-review"].waitForExistence(timeout: 8))
        attach(app, "03-external-options")
        app.buttons["完成"].tap()

        app.buttons["new-executor"].tap(); app.buttons["remote"].tap()
        directory.tap()
        let path = app.textFields["directory-path"]
        XCTAssertTrue(path.waitForExistence(timeout: 8))
        let invalidDirectory = app.staticTexts["directory-error"]
        for viaReturn in [false, true] {
            path.tap()
            if let value = path.value as? String, value != "默认工作目录" {
                path.typeText(String(repeating: XCUIKeyboardKey.delete.rawValue, count: value.count))
            }
            path.typeText(viaReturn ? "missing\n" : "missing")
            if !viaReturn { app.buttons["directory-confirm"].tap() }
            XCTAssertTrue(invalidDirectory.waitForExistence(timeout: 8))
            XCTAssertEqual(path.value as? String, "missing")
        }
        path.tap(); path.typeText(String(repeating: XCUIKeyboardKey.delete.rawValue, count: 7) + "project")
        app.buttons["directory-confirm"].tap()
        XCTAssertTrue(directory.waitForExistence(timeout: 8))
        XCTAssertEqual(directory.value as? String, "/srv/root/project")
        app.buttons["first-model-controls"].tap()
        XCTAssertTrue(app.buttons["new-option-workflow"].waitForExistence(timeout: 8))
        app.buttons["new-option-workflow"].tap(); app.buttons["Code"].tap()
        app.buttons["完成"].tap()
        app.buttons["添加附件"].tap(); app.buttons["添加样例附件"].tap()
        let editor = app.textFields["composer-text"]
        editor.tap(); editor.typeText("first from native UI")
        let send = app.buttons["发送"]
        XCTAssertEqual(XCTWaiter.wait(for: [XCTNSPredicateExpectation(predicate: NSPredicate(format: "enabled == true"), object: send)], timeout: 8), .completed)
        app.buttons["发送"].tap()
        XCTAssertTrue(app.staticTexts.containing(NSPredicate(format: "label CONTAINS %@", "首条暂不可用")).firstMatch.waitForExistence(timeout: 8))
        editor.tap(); editor.typeText("keep as next message")
        attach(app, "04-first-retry")
        XCTAssertFalse(send.isEnabled)
        XCTAssertTrue(app.staticTexts["first from native UI"].exists)
        app.buttons["重试原消息"].tap()
        XCTAssertTrue(app.buttons["conversation-details"].waitForExistence(timeout: 8))
        XCTAssertTrue(app.staticTexts["已收到首条消息"].waitForExistence(timeout: 8))
        XCTAssertEqual(editor.value as? String, "keep as next message")
        attach(app, "05-created-conversation")
        openDrawer(app)
        XCTAssertTrue(app.staticTexts["新建结果"].waitForExistence(timeout: 8))
    }

    @MainActor func testDeletedServerRouteDoesNotBlockFirstMessageOnAnotherServer() {
        continueAfterFailure = false
        let app = XCUIApplication()
        app.launchEnvironment["OPENVAALA_SERVER_LIST_FIXTURE"] = "test.ui.deleted-route.\(UUID())"
        app.launch()
        addServer(app, address: "wss://west.example.com", token: "fixture")
        openDrawer(app)
        app.buttons["server-management"].tap()
        app.buttons["add-server-toolbar"].tap()
        let replacement = "new-route-\(UUID().uuidString.lowercased()).example.com"
        app.textFields["server-address"].tap(); app.textFields["server-address"].typeText("wss://" + replacement)
        app.secureTextFields.firstMatch.tap(); app.secureTextFields.firstMatch.typeText("fixture")
        app.buttons["保存"].tap()
        app.buttons["完成"].tap()
        XCTAssertTrue(app.staticTexts["发布检查"].waitForExistence(timeout: 8))
        app.staticTexts["发布检查"].tap()
        XCTAssertTrue(app.buttons["conversation-details"].waitForExistence(timeout: 8))
        openDrawer(app)
        app.buttons["server-management"].tap()
        app.buttons["编辑west.example.com"].tap()
        app.buttons["删除服务器"].tap(); app.buttons["确认删除"].tap(); app.buttons["完成"].tap()
        let close = app.buttons["close-conversation-drawer"]
        XCTAssertTrue(close.waitForExistence(timeout: 8))
        close.tap()
        XCTAssertTrue(close.waitForNonExistence(timeout: 6))
        XCTAssertTrue(app.buttons["new-agent"].waitForExistence(timeout: 8))
        let editor = app.textFields["composer-text"]
        editor.tap(); editor.typeText("first after removing old server")
        app.buttons["发送"].tap()
        XCTAssertTrue(app.staticTexts["已收到首条消息"].waitForExistence(timeout: 10))
    }

    @MainActor func testRealServeRetriesUnconfirmedFirstInput() throws {
        continueAfterFailure = false
        let env = ProcessInfo.processInfo.environment
        guard let address = env["OPENVAALA_SMOKE_DROP_ADDRESS"], let token = env["OPENVAALA_SMOKE_TOKEN"] else {
            throw XCTSkip("需要会丢弃首条提交回包的本地测试代理")
        }
        let app = XCUIApplication()
        app.launch()
        addServer(app, address: address, token: token, local: true)
        openForm(app)
        let editor = app.textFields["composer-text"]
        editor.tap(); editor.typeText("original message from iOS")
        let send = app.buttons["发送"]
        let enabled = NSPredicate(format: "enabled == true")
        XCTAssertEqual(XCTWaiter.wait(for: [XCTNSPredicateExpectation(predicate: enabled, object: send)], timeout: 12), .completed)
        send.tap()
        let unconfirmed = app.staticTexts.containing(NSPredicate(format: "label CONTAINS %@", "结果未确认")).firstMatch
        XCTAssertTrue(unconfirmed.waitForExistence(timeout: 12))
        editor.tap(); editor.typeText("keep edited next message")
        let retry = app.buttons["重试原消息"]
        XCTAssertEqual(XCTWaiter.wait(for: [XCTNSPredicateExpectation(predicate: enabled, object: retry)], timeout: 12), .completed)
        retry.tap()
        XCTAssertTrue(app.staticTexts["首条已送达且未重复"].waitForExistence(timeout: 15))
        XCTAssertTrue(app.staticTexts["original message from iOS"].firstMatch.exists)
        XCTAssertEqual(editor.value as? String, "keep edited next message")
        attach(app, "08-real-unconfirmed-retry")
        openDrawer(app)
        app.buttons["server-management"].tap()
        app.buttons["编辑127.0.0.1"].tap()
        app.buttons["删除服务器"].tap(); app.buttons["确认删除"].tap(); app.buttons["完成"].tap()
    }

    @MainActor func testRealServeCreatesNativeAndACPConversations() throws {
        continueAfterFailure = false
        let env = ProcessInfo.processInfo.environment
        guard let address = env["OPENVAALA_SMOKE_ADDRESS"], let token = env["OPENVAALA_SMOKE_TOKEN"] else {
            throw XCTSkip("需要临时 serve 的地址与令牌")
        }
        let app = XCUIApplication()
        app.launch()
        addServer(app, address: address, token: token, local: true)
        openForm(app)
        let editor = app.textFields["composer-text"]
        XCTAssertTrue(app.buttons["new-agent"].waitForExistence(timeout: 12))
        editor.tap(); editor.typeText("new conversation from iOS")
        app.buttons["发送"].tap()
        XCTAssertTrue(app.staticTexts["新建首条已收到"].waitForExistence(timeout: 20))
        attach(app, "06-real-native")
        if env["OPENVAALA_SMOKE_ACP"] == "1" {
            openForm(app)
            XCTAssertTrue(app.buttons["new-agent"].waitForExistence(timeout: 12))
            app.buttons["new-agent"].tap(); app.buttons["ios-fixture-acp"].tap()
            app.buttons["first-model-controls"].tap()
            let workflow = app.buttons["new-option-workflow"]
            XCTAssertTrue(workflow.waitForExistence(timeout: 12))
            workflow.tap(); app.buttons["Code"].tap()
            app.buttons["完成"].tap()
            editor.tap(); editor.typeText("hello ACP from iOS")
            app.buttons["发送"].tap()
            XCTAssertTrue(app.staticTexts["hello ACP from iOS"].waitForExistence(timeout: 20))
            XCTAssertTrue(app.staticTexts["OK"].waitForExistence(timeout: 15))
            attach(app, "07-real-acp")
        }
        openDrawer(app)
        app.buttons["server-management"].tap()
        app.buttons["编辑127.0.0.1"].tap()
        app.buttons["删除服务器"].tap(); app.buttons["确认删除"].tap(); app.buttons["完成"].tap()
    }

    @MainActor private func openForm(_ app: XCUIApplication) {
        let new = app.buttons["new-conversation-toolbar"]
        if new.isHittable { new.tap() }
        XCTAssertTrue(app.staticTexts["new-conversation-canvas"].waitForExistence(timeout: 8))
    }

    @MainActor private func attach(_ app: XCUIApplication, _ name: String) {
        let screenshot = XCTAttachment(screenshot: app.screenshot())
        screenshot.name = name; screenshot.lifetime = .keepAlways; add(screenshot)
    }
}
