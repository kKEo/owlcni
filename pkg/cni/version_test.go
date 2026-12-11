package cni

import "testing"

func TestSpecVersionIsSupported(t *testing.T) {
	if !Supports(SpecVersion) {
		t.Fatalf("SpecVersion %q is missing from SupportedVersions %v", SpecVersion, SupportedVersions)
	}
}

func TestSupports(t *testing.T) {
	cases := map[string]bool{
		"1.1.0": true,
		"1.0.0": true,
		"0.4.0": false,
		"":      false,
	}
	for v, want := range cases {
		if got := Supports(v); got != want {
			t.Errorf("Supports(%q) = %v, want %v", v, got, want)
		}
	}
}
