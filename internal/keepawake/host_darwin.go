package keepawake

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/ebitengine/purego"
)

type powerAPI struct {
	stringRef       func(uintptr, string, uint32) uintptr
	releaseString   func(uintptr)
	createAssertion func(uintptr, uint32, uintptr, *uint32) int32
	dropAssertion   func(uint32) int32
}

var loadPowerAPI = sync.OnceValues(func() (powerAPI, error) {
	cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return powerAPI{}, err
	}
	iokit, err := purego.Dlopen("/System/Library/Frameworks/IOKit.framework/IOKit", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		_ = purego.Dlclose(cf)
		return powerAPI{}, err
	}
	var api powerAPI
	purego.RegisterLibFunc(&api.stringRef, cf, "CFStringCreateWithCString")
	purego.RegisterLibFunc(&api.releaseString, cf, "CFRelease")
	purego.RegisterLibFunc(&api.createAssertion, iokit, "IOPMAssertionCreateWithName")
	purego.RegisterLibFunc(&api.dropAssertion, iokit, "IOPMAssertionRelease")
	return api, nil
})

func acquireHost(context.Context) (lease, error) {
	api, err := loadPowerAPI()
	if err != nil {
		return lease{}, err
	}
	const utf8 = 0x08000100
	kind := api.stringRef(0, "PreventUserIdleSystemSleep", utf8)
	if kind == 0 {
		return lease{}, errors.New("could not create assertion type")
	}
	defer api.releaseString(kind)
	name := api.stringRef(0, "agent-manager: managed sessions have work in flight", utf8)
	if name == 0 {
		return lease{}, errors.New("could not create assertion name")
	}
	defer api.releaseString(name)
	const assertionOn = 255
	var id uint32
	if result := api.createAssertion(kind, assertionOn, name, &id); result != 0 {
		return lease{}, fmt.Errorf("IOPMAssertionCreateWithName returned %#x", uint32(result))
	}
	return lease{release: func() { api.dropAssertion(id) }}, nil
}
