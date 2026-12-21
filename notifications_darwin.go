package main

import (
	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// Use the app's own identity. No shell, AppleScript or notifications
// containing an account name, path, question or command.
func notificationCenter() objc.ID {
	if class("UNUserNotificationCenter") == 0 {
		if _, err := purego.Dlopen("/System/Library/Frameworks/UserNotifications.framework/UserNotifications", purego.RTLD_GLOBAL|purego.RTLD_LAZY); err != nil {
			return 0
		}
	}
	if class("NSBundle").Send(sel("mainBundle")).Send(sel("bundleIdentifier")) == 0 {
		return 0
	}
	return class("UNUserNotificationCenter").Send(sel("currentNotificationCenter"))
}
func authorizeAlerts() {
	center := notificationCenter()
	if center == 0 {
		return
	}
	handler := objc.NewBlock(func(_ objc.Block, _ bool, _ objc.ID) {})
	defer handler.Release()
	center.Send(sel("requestAuthorizationWithOptions:completionHandler:"), uintptr(4), handler)
}
func sendAlert(kind, title, body string) {
	center := notificationCenter()
	if center == 0 {
		return
	}
	content := class("UNMutableNotificationContent").Send(sel("new"))
	defer content.Send(sel("release"))
	content.Send(sel("setTitle:"), ns(title))
	content.Send(sel("setBody:"), ns(body))
	req := class("UNNotificationRequest").Send(sel("requestWithIdentifier:content:trigger:"), ns("QuotaPort."+kind), content, objc.ID(0))
	if req != 0 {
		center.Send(sel("addNotificationRequest:withCompletionHandler:"), req, objc.ID(0))
	}
}
