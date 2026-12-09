package consulvalue

import "regexp"

var cipher = regexp.MustCompile(`^CIPHER[ \t]*(?:\([ \t]*"([^"\n]*)"[ \t]*\)|\[[ \t]*"([^"\n]*)"[ \t]*\])$`)

// Ciphertext recognizes both current and legacy Consul CIPHER markers.
func Ciphertext(value string) (string, bool) {
	match := cipher.FindStringSubmatch(value)
	if match == nil {
		return "", false
	}
	return match[1] + match[2], true
}
