//go:build !linux

package codemode

// limitAddressSpace does nothing, because only Linux keeps a limit of the address space. The parent watches the size.
func limitAddressSpace(int64) error { return nil }
