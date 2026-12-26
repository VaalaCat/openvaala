//go:build linux && !android

package app

import "github.com/ebitengine/purego"

// platformSupportsWindowPin GTK 正在使用可置顶普通窗口的 X11 后端吗？
func platformSupportsWindowPin() bool {
	// 1. GTK 已由 MyGo 初始化。查询实际显示后端，不用 DISPLAY 推断 Wayland 会话中的 XWayland。
	gtk, err := purego.Dlopen("libgtk-4.so.1", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return false
	}
	defer purego.Dlclose(gtk)
	getDisplay, err := purego.Dlsym(gtk, "gdk_display_get_default")
	if err != nil {
		return false
	}
	x11Type, err := purego.Dlsym(gtk, "gdk_x11_display_get_type")
	if err != nil {
		return false
	}
	isA, err := purego.Dlsym(gtk, "g_type_check_instance_is_a")
	if err != nil {
		return false
	}
	var display, x11 func() uintptr
	var isInstanceOf func(uintptr, uintptr) int32
	purego.RegisterFunc(&display, getDisplay)
	purego.RegisterFunc(&x11, x11Type)
	purego.RegisterFunc(&isInstanceOf, isA)
	instance := display()
	return instance != 0 && isInstanceOf(instance, x11()) != 0
}
