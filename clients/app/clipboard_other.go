//go:build !darwin || ios

package app

func readNativeClipboardFilePaths() []ClipboardFileEntry {
	return nil
}
