//go:build desktop_e2e

package e2e

import "testing"

// TestDesktopWebView 验证 --webview 在真实 App 窗口中加载内嵌页面，而不是回退到原生界面。
func TestDesktopWebView(t *testing.T) {
	// 1. 用支持 WebView 的图形环境启动 App，验证两个公开入口。
	binary := requireDesktopDisplay(t)
	for _, scenario := range []struct {
		name string
		args []string
	}{
		{"root", []string{"--webview"}},
		{"app", []string{"app", "--webview"}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			model := newE2EModel(t)
			config := writeDesktopE2EConfig(t, model.server.URL)
			_, a, window := startDesktopGUI(t, binary, config, scenario.args...)
			// 2. MyGo 的无障碍树为已挂载的 WebView 标出一个节点；其中不包含网页的 DOM。
			a.waitNode(t, window, func(n desktopAutomationNode) bool { return n.WebView })
		})
	}
}
