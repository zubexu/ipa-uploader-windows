package desktop

import (
	"regexp"
	"strings"
)

// These checks do not call Windows. They also run in cross-build CI. Reject
// device aliases even on systems that allow them with a filename extension.
var winDevice = regexp.MustCompile(`(?i)^(?:CON|PRN|AUX|NUL|CONIN\$|CONOUT\$|CLOCK\$|(?:COM|LPT)[0-9¹²³])$`)

func windowsFileName(path string) bool {
	if len(path) < 4 || len(path) > 3*32767 || path[1:3] != `:\` ||
		!(path[0] >= 'A' && path[0] <= 'Z' || path[0] >= 'a' && path[0] <= 'z') {
		return false
	}
	rest := path[3:]
	if strings.ContainsAny(rest, `/:"<>|?*`) || strings.Count(rest, `\`) > 512 {
		return false
	}
	for _, r := range rest {
		if r < 32 {
			return false
		}
	}
	for part := range strings.SplitSeq(rest, `\`) {
		if part == "" || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return false
		}
		base, _, _ := strings.Cut(part, ".")
		if winDevice.MatchString(strings.TrimRight(base, " ")) {
			return false
		}
	}
	return true
}

// Attribute/tag pairs from WIN32_FIND_DATAW or FILE_ATTRIBUTE_TAG_INFO.
// Permit hydrated Cloud Files (IO_REPARSE_TAG_CLOUD through _CLOUD_F) but
// never follow a name surrogate such as an NTFS junction or a symlink.
func windowsEntry(attrs, tag uint32, leaf bool) bool {
	const (
		directory          = 0x10
		device             = 0x40
		reparse            = 0x400
		offline            = 0x1000
		recallOnOpen       = 0x40000
		recallOnDataAccess = 0x400000
		cloud              = 0x9000001A
		cloudVariants      = 0x0000F000
	)
	if attrs&device != 0 || (attrs&directory != 0) == leaf {
		return false
	}
	if leaf && attrs&(offline|recallOnOpen|recallOnDataAccess) != 0 {
		return false
	}
	return attrs&reparse == 0 || tag&^cloudVariants == cloud
}
