//go:build !windows && !linux

package main

import "syscall"

func applyPdeathsig(attr *syscall.SysProcAttr) {}
