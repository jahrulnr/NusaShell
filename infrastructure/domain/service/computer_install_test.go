package service

import (
	"encoding/json"
	"testing"
)

func TestComputerInstallRequirementWire(t *testing.T) {
	req := &ComputerInstallRequirement{
		Name:     "glibc 2.39 or later",
		Guidance: "upgrade the distribution",
	}
	if req.Error() != req.Guidance {
		t.Fatalf("Error() = %q, want the guidance", req.Error())
	}
	out, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if doc["name"] != "glibc 2.39 or later" || doc["guidance"] != "upgrade the distribution" {
		t.Fatalf("wire = %v", doc)
	}
	if _, ok := doc["url"]; ok {
		t.Fatalf("empty url must be omitted: %v", doc)
	}

	req.URL = "https://example.com/fix"
	out, err = json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if doc["url"] != "https://example.com/fix" {
		t.Fatalf("wire = %v", doc)
	}
}
