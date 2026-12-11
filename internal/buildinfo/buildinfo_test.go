package buildinfo

import (
	"fmt"
	"testing"
)

func TestString(t *testing.T) {
	got := String("owlctl")
	// Built from the package's own values, so raising Milestone or stamping
	// Version with -ldflags does not break the test.
	want := fmt.Sprintf("owlctl %s (milestone %d)", Version, Milestone)
	if got != want {
		t.Fatalf("String() = %q, want %q", got, want)
	}
}
