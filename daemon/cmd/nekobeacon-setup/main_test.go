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

func TestMergeFirefoxExtensionsPreservesExistingIDs(t *testing.T) {
	officialID := "nekobeacon@munshade.github.io"
	devID := "dev@example.org"
	guidID := "{12345678-1234-1234-1234-123456789abc}"

	existing := []string{
		devID,
		"not a valid id",
	}
	merged, err := mergeFirefoxExtensions(existing, []string{officialID, devID, guidID})
	if err != nil {
		t.Fatalf("mergeFirefoxExtensions: %v", err)
	}
	want := []string{devID, officialID, guidID}
	if !reflect.DeepEqual(merged, want) {
		t.Fatalf("merged firefox IDs mismatch:\n got: %v\nwant: %v", merged, want)
	}
	if _, err := mergeFirefoxExtensions(existing, []string{"bad id"}); err == nil {
		t.Fatalf("expected invalid Firefox add-on ID to fail")
	}
}
