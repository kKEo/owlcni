package buildinfo

import "testing"

func TestString(t *testing.T) {
	got := String("owlctl")
	want := "owlctl dev (milestone 0)"
	if got != want {
		t.Fatalf("String() = %q, want %q", got, want)
	}
}
