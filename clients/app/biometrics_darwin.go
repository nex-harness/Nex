//go:build darwin && !ios

package app

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

const (
	laPolicyDeviceOwnerAuthenticationWithBiometrics uintptr = 1
	laPolicyDeviceOwnerAuthentication               uintptr = 2
	nsUTF8StringEncoding                            uintptr = 4
)

var (
	laLoadOnce sync.Once
	laLoaded   bool
)

func ensureLocalAuthenticationLoaded() bool {
	laLoadOnce.Do(func() {
		_, errF := purego.Dlopen("/System/Library/Frameworks/Foundation.framework/Foundation", purego.RTLD_GLOBAL|purego.RTLD_NOW)
		_, errLA := purego.Dlopen("/System/Library/Frameworks/LocalAuthentication.framework/LocalAuthentication", purego.RTLD_GLOBAL|purego.RTLD_NOW)
		laLoaded = errF == nil && errLA == nil && objc.GetClass("LAContext") != 0
	})
	return laLoaded
}

func withDarwinAutoreleasePool(fn func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	poolCls := objc.ID(objc.GetClass("NSAutoreleasePool"))
	if poolCls == 0 {
		fn()
		return
	}
	pool := objc.Send[objc.ID](
		objc.Send[objc.ID](poolCls, objc.RegisterName("alloc")),
		objc.RegisterName("init"),
	)
	if pool != 0 {
		defer objc.Send[uintptr](pool, objc.RegisterName("drain"))
	}
	fn()
}

func newNSString(s string) objc.ID {
	cls := objc.ID(objc.GetClass("NSString"))
	if cls == 0 {
		return 0
	}
	allocated := objc.Send[objc.ID](cls, objc.RegisterName("alloc"))
	if allocated == 0 {
		return 0
	}
	var ptr unsafe.Pointer
	if len(s) > 0 {
		ptr = unsafe.Pointer(unsafe.StringData(s))
	}
	res := objc.Send[objc.ID](
		allocated,
		objc.RegisterName("initWithBytes:length:encoding:"),
		uintptr(ptr),
		uintptr(len(s)),
		nsUTF8StringEncoding,
	)
	runtime.KeepAlive(s)
	return res
}

func goStringFromNS(str objc.ID) string {
	if str == 0 {
		return ""
	}
	p := objc.Send[uintptr](str, objc.RegisterName("UTF8String"))
	if p == 0 {
		return ""
	}
	n := objc.Send[int](str, objc.RegisterName("lengthOfBytesUsingEncoding:"), nsUTF8StringEncoding)
	if n <= 0 {
		return ""
	}
	return string(unsafe.Slice(*(**byte)(unsafe.Pointer(&p)), n))
}

func biometricsAvailable() bool {
	if !ensureLocalAuthenticationLoaded() {
		return false
	}
	var avail bool
	withDarwinAutoreleasePool(func() {
		cls := objc.ID(objc.GetClass("LAContext"))
		if cls == 0 {
			return
		}
		laCtx := objc.Send[objc.ID](
			objc.Send[objc.ID](cls, objc.RegisterName("alloc")),
			objc.RegisterName("init"),
		)
		if laCtx == 0 {
			return
		}
		defer objc.Send[uintptr](laCtx, objc.RegisterName("release"))
		avail = objc.Send[byte](laCtx, objc.RegisterName("canEvaluatePolicy:error:"), laPolicyDeviceOwnerAuthenticationWithBiometrics, uintptr(0)) != 0
	})
	return avail
}

func authenticateWithBiometrics(reason string) error {
	if !ensureLocalAuthenticationLoaded() {
		return nil
	}
	cleanReason := reason
	if cleanReason == "" {
		cleanReason = "Unlock saved Nex server password"
	}

	type laResult struct {
		ok     bool
		errMsg string
	}
	ch := make(chan laResult, 1)

	var setupErr error
	var block objc.Block
	var laCtx objc.ID
	var nsReason objc.ID

	withDarwinAutoreleasePool(func() {
		cls := objc.ID(objc.GetClass("LAContext"))
		if cls == 0 {
			setupErr = errors.New("biometrics unavailable")
			return
		}
		laCtx = objc.Send[objc.ID](
			objc.Send[objc.ID](cls, objc.RegisterName("alloc")),
			objc.RegisterName("init"),
		)
		if laCtx == 0 {
			setupErr = errors.New("failed to initialize LAContext")
			return
		}
		if objc.Send[byte](laCtx, objc.RegisterName("canEvaluatePolicy:error:"), laPolicyDeviceOwnerAuthentication, uintptr(0)) == 0 {
			objc.Send[uintptr](laCtx, objc.RegisterName("release"))
			laCtx = 0
			return
		}
		nsReason = newNSString(cleanReason)
		if nsReason == 0 {
			objc.Send[uintptr](laCtx, objc.RegisterName("release"))
			laCtx = 0
			setupErr = errors.New("failed to allocate reason string")
			return
		}
		block = objc.NewBlock(func(_ objc.Block, successByte byte, nsErr objc.ID) {
			res := laResult{ok: successByte != 0}
			if !res.ok && nsErr != 0 {
				res.errMsg = goStringFromNS(objc.Send[objc.ID](nsErr, objc.RegisterName("localizedDescription")))
			}
			select {
			case ch <- res:
			default:
			}
		})
		objc.Send[uintptr](
			laCtx,
			objc.RegisterName("evaluatePolicy:localizedReason:reply:"),
			laPolicyDeviceOwnerAuthentication,
			nsReason,
			uintptr(block),
		)
	})

	if setupErr != nil {
		return setupErr
	}
	if laCtx == 0 {
		// Neither Touch ID nor device passcode policy is evaluable; fall back gracefully.
		return nil
	}

	res := <-ch
	withDarwinAutoreleasePool(func() {
		if block != 0 {
			block.Release()
		}
		if nsReason != 0 {
			objc.Send[uintptr](nsReason, objc.RegisterName("release"))
		}
		objc.Send[uintptr](laCtx, objc.RegisterName("release"))
	})

	if !res.ok {
		if res.errMsg != "" {
			return fmt.Errorf("biometrics: %s", res.errMsg)
		}
		return errors.New("biometrics: authentication cancelled")
	}
	return nil
}
