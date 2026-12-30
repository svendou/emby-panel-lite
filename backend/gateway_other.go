//go:build !linux

package main

import "errors"

func lockGateway() (func(), error) { return nil, errors.New("域名托管需要 Linux systemd") }
