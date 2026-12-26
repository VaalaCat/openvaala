//go:build darwin && !ios

package desktop

import (
	"github.com/ebitengine/purego"
	"github.com/go-macos/objc"
	"github.com/go-macos/screencapture"
)

// requestDesktopPermissions 请求尚未授权的屏幕录制和辅助功能权限。
func requestDesktopPermissions() {
	// 1. 让系统提示开启屏幕录制。
	if !screencapture.Authorized() {
		screencapture.RequestAuthorization()
	}

	// 2. 检查辅助功能权限；未授权时请求系统提示，不等待用户操作。
	services, err := purego.Dlopen("/System/Library/Frameworks/ApplicationServices.framework/ApplicationServices", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return
	}
	defer purego.Dlclose(services)
	check, err := purego.Dlsym(services, "AXIsProcessTrustedWithOptions")
	if err != nil {
		return
	}
	var isTrusted func(objc.ID) bool
	purego.RegisterFunc(&isTrusted, check)
	if isTrusted(0) || objc.Load(objc.Foundation) != nil {
		return
	}
	objc.AutoreleasePool(func() {
		prompt := objc.ClassID("NSNumber").Send(objc.Sel("numberWithBool:"), true)
		options := objc.ClassID("NSDictionary").Send(objc.Sel("dictionaryWithObject:forKey:"), prompt, objc.NSString("AXTrustedCheckOptionPrompt"))
		isTrusted(options)
	})
}
