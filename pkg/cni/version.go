package cni

// SpecVersion is the CNI spec version OwlCNI implements and reports in its
// results. 1.1.0 adds the GC and STATUS verbs (see SPEC.md, "Version 1.1.0").
const SpecVersion = "1.1.0"

// SupportedVersions lists every spec version the plugin will answer for in
// its VERSION response. Older versions are listed so that runtimes still on
// 1.0.0 can talk to OwlCNI; they simply never send GC or STATUS.
var SupportedVersions = []string{"1.0.0", "1.1.0"}

// Verbs lists the operations (the CNI_COMMAND values) a 1.1.0 plugin must handle.
var Verbs = []string{"ADD", "DEL", "CHECK", "GC", "STATUS", "VERSION"}

// Supports reports whether v is one of SupportedVersions.
func Supports(v string) bool {
	for _, s := range SupportedVersions {
		if s == v {
			return true
		}
	}
	return false
}
