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

func TestMemoryLearn(t *testing.T) {
	c := MemoryConfig{}
	c.Normalize()
	if c.Learn != "on" || c.validate() != nil || !c.LearnOn() {
		t.Fatalf("default = %+v", c)
	}
	c.Learn = "off"
	if c.validate() != nil || c.LearnOn() {
		t.Fatal("off refused or still on")
	}
	c.Learn = "auto"
	if c.validate() == nil {
		t.Fatal("auto accepted: it is not offered")
	}
}

func TestMemoryMaintainAt(t *testing.T) {
	c := MemoryConfig{}
	c.Normalize()
	if c.Maintain.At != "03:00" || c.validate() != nil {
		t.Fatalf("default = %+v", c)
	}
	for _, at := range []string{"off", "00:00", "23:59"} {
		c.Maintain.At = at
		if err := c.validate(); err != nil {
			t.Fatalf("%q refused: %v", at, err)
		}
	}
	for _, at := range []string{"3:00", "25:00", "", "nightly"} {
		c.Maintain.At = at
		if err := c.validate(); err == nil {
			t.Fatalf("%q accepted", at)
		}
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
