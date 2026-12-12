package workspace

import (
	"errors"
	"os"
)

// ErrCloudOnly reports that a file or directory is a cloud placeholder
// (such as an evicted iCloud Drive or OneDrive item) not downloaded locally.
var ErrCloudOnly = errors.New("file is stored only in the cloud and not downloaded locally")

var (
	isCloudOnlyInfo           = platformIsCloudOnly
	repoMayHaveCloudOnlyFiles = platformMayHaveCloudOnlyFiles
)

// IsCloudOnly reports whether info represents a cloud-only placeholder file or
// directory whose contents are not materialized locally.
func IsCloudOnly(info os.FileInfo) bool {
	return isCloudOnlyInfo(info)
}

// SetCloudOnlyCheckForTest overrides cloud-only file detection during tests.
func SetCloudOnlyCheckForTest(fn func(os.FileInfo) bool) func() {
	orig := isCloudOnlyInfo
	if fn == nil {
		isCloudOnlyInfo = platformIsCloudOnly
	} else {
		isCloudOnlyInfo = fn
	}
	return func() {
		isCloudOnlyInfo = orig
	}
}
