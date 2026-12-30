package main

import (
	"os"
	"syscall"
)

func lockGateway() (func(), error) {
	f, err := os.OpenFile("/run/emby-panel-lite-gateway.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}
