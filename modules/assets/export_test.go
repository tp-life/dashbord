package assets

// SetCopyPartSize shrinks the part size of cross-source copies; the result restores it.
func SetCopyPartSize(n int64) func() {
	old := copyPartSize
	copyPartSize = n
	return func() { copyPartSize = old }
}

var SanitizeUploadFilename = sanitizeUploadFilename

var ExpandUploadPrefix = expandUploadPrefix
