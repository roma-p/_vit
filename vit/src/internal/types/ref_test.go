package types

import "testing"

// A ref string names its object and, after it, a part: a subasset, a path (the root for none), or nothing;
// both at once, an empty name, or a path outside the object is refused.
func TestARefReadsThePartOfAnObjectItNames(t *testing.T) {
	cases := []struct {
		refPath, object string
		innerType       InnerType
		inner           string
	}{
		{"lgt@tag=publish", "lgt@tag=publish", InnerNone, ""},
		{"lgt@tag=publish@name=003#aov_beauty", "lgt@tag=publish@name=003", InnerSubasset, "aov_beauty"},
		{"lgt@tag=publish::render/beauty/beauty.1050.exr", "lgt@tag=publish", InnerPath, "render/beauty/beauty.1050.exr"},
		{"lgt@tag=publish::render/", "lgt@tag=publish", InnerPath, "render"},
		{"lgt@branch=base::", "lgt@branch=base", InnerPath, ""},
	}
	for _, c := range cases {
		ref, err := NewRefFromPath("/repo", c.refPath)
		if err != nil || ref.RelativePath() != c.object || ref.InnerType != c.innerType || ref.Inner != c.inner {
			t.Errorf("NewRefFromPath(%q) = %+v %v, want %q %q %q", c.refPath, ref, err, c.object, c.innerType, c.inner)
			continue
		}
		if got := ref.RelativePath() + ref.InnerPath(); got != c.refPath && c.refPath != "lgt@tag=publish::render/" {
			t.Errorf("%q written back as %q", c.refPath, got)
		}
	}
	for _, invalid := range []string{"lgt@tag=publish#beauty::x.exr", "lgt@tag=publish::x#beauty", "lgt@tag=publish#", "lgt@tag=publish::../cmp", "lgt@tag=publish::/etc", "lgt@tag=publish::a/../../b"} {
		if _, err := NewRefFromPath("/repo", invalid); !IsErrCode(err, ErrInvalidInut) {
			t.Errorf("NewRefFromPath(%q): %v, want %s", invalid, err, ErrInvalidInut)
		}
	}
}
