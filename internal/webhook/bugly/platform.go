package bugly

import "fmt"

// Platform identifies the target platform of a Bugly event.
// Numeric values mirror Bugly's platformId field: 1 = Android, 2 = iOS.
type Platform int

const (
	PlatformAndroid Platform = 1
	PlatformIOS     Platform = 2
)

// String returns the platform's human-readable label.
func (p Platform) String() string {
	switch p {
	case PlatformAndroid:
		return "ANDROID"
	case PlatformIOS:
		return "IOS"
	default:
		return fmt.Sprintf("UNKNOWN(%d)", int(p))
	}
}

// PlatformFromID returns a known Platform for the raw id, or (0, false) if unknown.
func PlatformFromID(id int) (Platform, bool) {
	p := Platform(id)
	switch p {
	case PlatformAndroid, PlatformIOS:
		return p, true
	}
	return 0, false
}
