package main

import (
	"errors"
	"unsafe"

	"github.com/ebitengine/purego"
)

// Only the explicit per-site import command can call this function. The old
// item stays untouched. Launching the app and restoring local management keys
// do not read any Keychain items. Sub2API user logins never access Keychain.
func readLegacyKey(site string) (string, error) {
	const service = "QuotaLens"
	var find func(uintptr, uint32, string, uint32, string, *uint32, *unsafe.Pointer, *uintptr) int32
	var free func(uintptr, unsafe.Pointer) int32
	h := framework("Security")
	purego.RegisterLibFunc(&find, h, "SecKeychainFindGenericPassword")
	purego.RegisterLibFunc(&free, h, "SecKeychainItemFreeContent")
	var n uint32
	var p unsafe.Pointer
	if find(0, uint32(len(service)), service, uint32(len(site)), site, &n, &p, nil) != 0 || p == nil {
		return "", errors.New("legacy key unavailable")
	}
	defer free(0, p)
	if n == 0 || n > 16384 {
		return "", errors.New("invalid legacy item")
	}
	return string(unsafe.Slice((*byte)(p), n)), nil
}
