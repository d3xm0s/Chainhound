package osint

import "net/url"

// ValidateReplay checks an absolute Wayback replay against the original evidence URL.
func ValidateReplay(pageURL, replay string) string {
	target, err := archiveTarget(pageURL)
	if err != nil {
		return ""
	}
	u, err := url.Parse(replay)
	if err != nil || !u.IsAbs() {
		return ""
	}
	return confirmedWaybackReplay(u, target, replay)
}
