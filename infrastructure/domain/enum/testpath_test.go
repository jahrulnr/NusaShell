package enum

import (
	"strings"
	"testing"
)

func TestTestPathPatternsValid(t *testing.T) {
	seen := make(map[string]bool, len(TestPathPatterns()))
	for _, pattern := range TestPathPatterns() {
		if pattern.Value == "" {
			t.Fatalf("empty test path pattern: %#v", pattern)
		}
		key := string(pattern.Kind) + "\x00" + pattern.Value
		if seen[key] {
			t.Fatalf("duplicate test path pattern: %#v", pattern)
		}
		seen[key] = true
		if pattern.Kind == TestPathPatternDir && strings.ContainsAny(pattern.Value, `/\\`) {
			t.Fatalf("dir pattern must be one path segment: %#v", pattern)
		}
		switch pattern.Kind {
		case TestPathPatternPrefix, TestPathPatternSuffix, TestPathPatternSegment, TestPathPatternDir:
		default:
			t.Fatalf("unknown test path pattern kind: %#v", pattern)
		}
	}
}

func TestTestPathPatternsReturnsACopy(t *testing.T) {
	patterns := TestPathPatterns()
	if len(patterns) == 0 {
		t.Fatal("test path vocabulary is empty")
	}
	patterns[0].Value = "mutated"
	if TestPathPatterns()[0].Value == "mutated" {
		t.Fatal("TestPathPatterns exposes the classifier's mutable backing slice")
	}
}

func TestIsTestPath(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{"foo_test.go", true},
		{"pkg/foo_test.go", true},
		{"web/tests/button.ts", true},
		{"web/__tests__/button.ts", true},
		{"src/foo.test.ts", true},
		{"src/foo.spec.tsx", true},
		{"test_foo.py", true},
		{"Test_helpers.go", true},
		{"conftest.py", true},
		{"foo_test.py", true},
		{"foo.snap", true},
		{"FooTest.java", true},
		{"FooTests.java", true},
		{"FooIT.java", true},
		{"FooTest.kt", true},
		{"FooTests.kt", true},
		{"FooIT.kt", true},
		{"FooTest.cs", true},
		{"FooTests.cs", true},
		{"foo_test.rs", true},
		{"foo_spec.rb", true},
		{"foo_test.rb", true},
		{"FooTest.php", true},
		{"FooTest.swift", true},
		{"FooTests.swift", true},
		{"test_foo.c", true},
		{"foo_test.c", true},
		{"foo_test.cc", true},
		{"foo_test.cpp", true},
		{"src/spec/foo.rb", true},
		{"src/test/foo.go", true},
		{"src/tests/foo.go", true},
		{"src/testdata/foo.go", true},
		{"src/__mocks__/foo.ts", true},
		{"src/__snapshots__/foo.ts", true},
		{"/repo/src/test/foo.go", true},
		{"C:\\repo\\web\\tests\\foo.test.ts", true},
		{"/repo/tests/", true},

		{"Contest.java", false},
		{"contest.java", false},
		{"contest.js", false},
		{"latest.py", false},
		{"attest.ts", false},
		{"fastest.go", false},
		{"src/testimony/foo.go", false},
		{"src/specification/foo.rb", false},
		{"src/foo.go", false},
		{"snapshot.ts", false},
		{"", false},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			if got := IsTestPath(tt.path); got != tt.want {
				t.Fatalf("IsTestPath(%q) = %v, want %v", tt.path, got, tt.want)
			}
		})
	}
}
