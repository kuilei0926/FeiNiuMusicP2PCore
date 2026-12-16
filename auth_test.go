package fnp2p

import "testing"

func TestLegacyAuthToken(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"0123456789abcdef0123456789abcdef", "P0123456789abcdefJ"},
		{"P0123456789abcdefJ", "P0123456789abcdefJ"},
		{"abcdefghij", "PabcdeJ"},
	} {
		if got := legacyAuthToken(tc.input); got != tc.want {
			t.Fatalf("legacyAuthToken(%q)=%q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestControlSalt(t *testing.T) {
	if got := controlSalt("P0123456789abcdefJ"); got != "P01234567`trimcon^js" {
		t.Fatalf("unexpected SDK salt: %q", got)
	}
}

func TestVisitSecret(t *testing.T) {
	if got := visitSecret("abcdefghijkl"); got != "`lsabcdjefgshijkl`e" {
		t.Fatalf("unexpected SDK visitor secret: %q", got)
	}
}
