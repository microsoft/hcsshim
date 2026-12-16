//go:build windows

package hcn

import "testing"

func TestReadyOnCreateVersionBoundary(t *testing.T) {
	for _, testCase := range []struct {
		version Version
		want    bool
	}{
		{version: Version{Major: 15, Minor: 1}},
		{version: Version{Major: 15, Minor: 2}, want: true},
		{version: Version{Major: 16}, want: true},
	} {
		if got := isFeatureSupported(testCase.version, ReadyOnCreateVersion); got != testCase.want {
			t.Errorf("ReadyOnCreate support for %d.%d = %t, want %t", testCase.version.Major, testCase.version.Minor, got, testCase.want)
		}
	}
}
