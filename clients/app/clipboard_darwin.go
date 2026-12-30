//go:build darwin && !ios

package app

import (
	"os"
	"strings"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

var (
	pbLoadOnce sync.Once
	pbLoaded   bool
)

func ensureAppKitPasteboardLoaded() bool {
	pbLoadOnce.Do(func() {
		_, errF := purego.Dlopen("/System/Library/Frameworks/Foundation.framework/Foundation", purego.RTLD_GLOBAL|purego.RTLD_NOW)
		_, errA := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_GLOBAL|purego.RTLD_NOW)
		pbLoaded = errF == nil && errA == nil && objc.GetClass("NSPasteboard") != 0
	})
	return pbLoaded
}

// readNativeClipboardFilePaths reads file and folder POSIX paths currently copied in the
// macOS Finder pasteboard (NSFilenamesPboardType) without spawning any subprocesses.
func readNativeClipboardFilePaths() []ClipboardFileEntry {
	if !ensureAppKitPasteboardLoaded() {
		return nil
	}
	var rawPaths []string
	withDarwinAutoreleasePool(func() {
		pbCls := objc.ID(objc.GetClass("NSPasteboard"))
		if pbCls == 0 {
			return
		}
		pb := objc.Send[objc.ID](pbCls, objc.RegisterName("generalPasteboard"))
		if pb == 0 {
			return
		}
		typeStr := newNSString("NSFilenamesPboardType")
		if typeStr == 0 {
			return
		}
		defer objc.Send[uintptr](typeStr, objc.RegisterName("release"))

		arr := objc.Send[objc.ID](pb, objc.RegisterName("propertyListForType:"), typeStr)
		if arr == 0 {
			return
		}
		// Verify NSArray responds to count and objectAtIndex:.
		countSel := objc.RegisterName("count")
		if !objc.Send[bool](arr, objc.RegisterName("respondsToSelector:"), countSel) {
			return
		}
		count := objc.Send[int](arr, countSel)
		if count <= 0 {
			return
		}
		objAtSel := objc.RegisterName("objectAtIndex:")
		for i := 0; i < count && i < 64; i++ {
			item := objc.Send[objc.ID](arr, objAtSel, uintptr(i))
			if item == 0 {
				continue
			}
			if p := strings.TrimSpace(goStringFromNS(item)); p != "" {
				rawPaths = append(rawPaths, p)
			}
		}
	})
	if len(rawPaths) == 0 {
		return nil
	}
	out := make([]ClipboardFileEntry, 0, len(rawPaths))
	for _, p := range rawPaths {
		isDir := false
		if info, err := os.Stat(p); err == nil && info != nil {
			isDir = info.IsDir()
		}
		out = append(out, ClipboardFileEntry{
			Path:  p,
			IsDir: isDir,
		})
	}
	return out
}
