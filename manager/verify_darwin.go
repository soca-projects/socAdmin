// @soleil-clems: Manager - macOS user verification via LocalAuthentication
package main

/*
#cgo darwin CFLAGS: -x objective-c -fobjc-arc
#cgo darwin LDFLAGS: -framework LocalAuthentication -framework Foundation

#include <stdlib.h>
#import <LocalAuthentication/LocalAuthentication.h>

// verifyUser evaluates LAPolicyDeviceOwnerAuthentication (Touch ID, Apple
// Watch, or the user's login password — not restricted to administrators).
// Returns 0 on success, 1 on failure, 2 on cancel.
static int verifyUser(const char *reason) {
    __block int result = 1;
    dispatch_semaphore_t sem = dispatch_semaphore_create(0);

    LAContext *ctx = [[LAContext alloc] init];
    NSString *nsReason = [NSString stringWithUTF8String:reason];
    NSError *canErr = nil;

    if (![ctx canEvaluatePolicy:LAPolicyDeviceOwnerAuthentication error:&canErr]) {
        return 1;
    }

    [ctx evaluatePolicy:LAPolicyDeviceOwnerAuthentication
        localizedReason:nsReason
                  reply:^(BOOL success, NSError *error) {
        if (success) {
            result = 0;
        } else if (error.code == LAErrorUserCancel || error.code == LAErrorSystemCancel || error.code == LAErrorAppCancel) {
            result = 2;
        } else {
            result = 1;
        }
        dispatch_semaphore_signal(sem);
    }];

    dispatch_semaphore_wait(sem, DISPATCH_TIME_FOREVER);
    return result;
}
*/
import "C"

import (
	"fmt"
	"unsafe"
)

// verifyUserOS asks the user to authenticate with Touch ID, Apple Watch, or
// their macOS login password — any user, not just administrators. The reason
// is shown in the system dialog. The password never passes through our code.
func verifyUserOS(_ string) error {
	reason := C.CString("Soca Manager needs to verify your identity to manage the socAdmin accounts.")
	defer C.free(unsafe.Pointer(reason))
	rc := C.verifyUser(reason)
	switch rc {
	case 0:
		return nil
	case 2:
		return fmt.Errorf("authentication cancelled")
	default:
		return fmt.Errorf("authentication failed")
	}
}
