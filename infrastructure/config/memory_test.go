package config

import "testing"

func TestMemoryConsolidation(t *testing.T) {
	c := MemoryConfig{}
	c.Normalize()
	if c.Consolidation != "suggest" || c.validate() != nil {
		t.Fatalf("default = %+v", c)
	}
	c.Consolidation = "off"
	if c.validate() != nil {
		t.Fatal("off refused")
	}
	c.Consolidation = "auto"
	if c.validate() == nil {
		t.Fatal("auto accepted: it is not offered")
	}
}

// Reranking is opt-in: the switch defaults off, and it takes a JSON boolean.
func TestMemoryRerankIsOptIn(t *testing.T) {
	if NewConfig().Memory.Rerank {
		t.Fatal("rerank defaults on")
	}
	on, err := Validate([]byte(`{"memory":{"rerank":true}}`))
	if err != nil || !on.Memory.Rerank {
		t.Fatalf("rerank true: %v, %v", on.Memory.Rerank, err)
	}
	if _, err := Validate([]byte(`{"memory":{"rerank":"true"}}`)); err == nil {
		t.Fatal("a string accepted for the rerank switch")
	}
}
