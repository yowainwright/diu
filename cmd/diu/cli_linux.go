package main

import "syscall"

func selectBrowserInput(count int, readSet *syscall.FdSet, timeout *syscall.Timeval) error {
	_, err := syscall.Select(count, readSet, nil, nil, timeout)
	return err
}
