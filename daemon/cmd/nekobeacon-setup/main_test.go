package main

import (
	"reflect"
	"testing"
)

func TestMergeChromiumOriginsPreservesExistingCustomIDs(t *testing.T) {
	customID := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	storeID := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	extraID := "cccccccccccccccccccccccccccccccc"

	existing := []string{
		"chrome-extension://" + customID + "/",
		"chrome-extension://not-valid-origin/",
	}
	merged, err := mergeChromiumOrigins(existing, []string{storeID, customID, extraID})
	if err != nil {
		t.Fatalf("mergeChromiumOrigins: %v", err)
	}
	want := []string{
		"chrome-extension://" + customID + "/",
		"chrome-extension://" + storeID + "/",
		"chrome-extension://" + extraID + "/",
	}
	if !reflect.DeepEqual(merged, want) {
		t.Fatalf("merged origins mismatch:\n got: %v\nwant: %v", merged, want)
	}

	if _, err := mergeChromiumOrigins(existing, []string{"invalid-id"}); err == nil {
		t.Fatalf("expected invalid Chromium extension ID to fail")
	}
}
