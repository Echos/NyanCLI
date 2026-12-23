//go:build !windows

package main

func clipboardImageSupported() bool { return false }

func writeCFDIBToClipboard(dib []byte) error {
	return errImageClipboardUnsupported
}
