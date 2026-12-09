package deploykit

import "strings"

// guest_path.go — the ONE implementation of DESIGN's guest-path rule (D-SCH-7, #GuestPath):
// "Every path an author writes is a literal absolute path ... The one exception is a mount's
// guest path (#GuestPath), which may instead start with `~/`: it is relative to the home of the
// box's user, which its `os` decides (`base_user`)." The schema enforces the grammar
// (`#GuestPath: =~"^(/|~/)[^$]*$"`): absolute, or a `~/` prefix, and never a variable — so this
// resolver rewrites exactly that one prefix and nothing else. A variable form is a schema
// error, never a spelling to expand here; expanding one would silently accept a path D-SCH-7
// forbids.
//
// Every consumer of a guest path — the box-volume collector that bakes the image label
// (CollectBoxVolume) and the deploy substrate that renders the mount (the pod deploy plugin) —
// calls this function, so one rule has one implementation. home is the home of the box's user;
// a consumer that does not know it must refuse a `~/` path rather than pass it on.

// ExpandGuestPath resolves a #GuestPath against the home of the box's user: a leading `~/`
// becomes home + "/…"; every other path is returned as written. The grammar is `#GuestPath`
// exactly (`^(/|~/)[^$]*$`), so a bare `~` or a variable is NOT a guest path: it is returned
// unchanged for the loader to refuse, never expanded into a path the schema forbids. With an
// empty home a `~/` path is likewise returned unchanged — the caller must refuse it, because a
// relative guest path can never reach an engine.
func ExpandGuestPath(path, home string) string {
	if home != "" && strings.HasPrefix(path, "~/") {
		return home + path[1:]
	}
	return path
}
