//go:build windows

package hcn

import (
	"encoding/json"
	"testing"
)

func TestHostComputeNamespaceReadyOnCreateJSON(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		data, err := json.Marshal(HostComputeNamespace{ReadyOnCreate: enabled})
		if err != nil {
			t.Fatal(err)
		}
		var properties map[string]json.RawMessage
		if err := json.Unmarshal(data, &properties); err != nil {
			t.Fatal(err)
		}
		value, present := properties["ReadyOnCreate"]
		if present != enabled || (enabled && string(value) != "true") {
			t.Errorf("unexpected ReadyOnCreate serialization for %t: %s", enabled, data)
		}
	}
}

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
