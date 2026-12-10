package main

import "syscall"

func selectBrowserInput(count int, readSet *syscall.FdSet, timeout *syscall.Timeval) error {
	return syscall.Select(count, readSet, nil, nil, timeout)
}
