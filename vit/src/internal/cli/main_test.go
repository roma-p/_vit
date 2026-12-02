package cli

import "testing"

func TestHasFlagFindsABooleanFlagAnywhere(t *testing.T) {
	cases := []struct {
		args []string
		want bool
	}{
		{[]string{"snapshot", "--json"}, true},
		{[]string{"-json", "ls"}, true},
		{[]string{"ls", "props", "--json=true"}, true},
		{[]string{"ls", "json"}, false},
		{[]string{"ls", "--jsonx"}, false},
		{[]string{"meta", "set", "--", "--json"}, false},
	}
	for _, c := range cases {
		if got := hasFlag(c.args, "json"); got != c.want {
			t.Errorf("%v: got %v", c.args, got)
		}
	}
}
