package enum

import "strings"

// TestPathPatternKind names which part of a path a test-path pattern
// examines: the file name's prefix or suffix, an infix inside the file
// name, or one whole path segment.
type TestPathPatternKind string

const (
	TestPathPatternPrefix  TestPathPatternKind = "prefix"
	TestPathPatternSuffix  TestPathPatternKind = "suffix"
	TestPathPatternSegment TestPathPatternKind = "segment"
	TestPathPatternDir     TestPathPatternKind = "dir"
)

// TestPathPattern is one reusable unit-test path convention. CaseSensitive
// keeps CamelCase test suffixes anchored to their language convention while
// allowing separator-based conventions to match case-insensitively.
type TestPathPattern struct {
	Kind          TestPathPatternKind
	Value         string
	CaseSensitive bool
}

// testPathPatterns is the single vocabulary for paths that carry test
// material rather than production declarations. It is deliberately lexical:
// the classifier does not need a language registry to answer for a path, and
// other features can reuse the same list instead of growing local heuristics.
// testdata, __mocks__, conftest.py, and Jest snapshots are included because
// they are test-support material; vendor and build-output directories are
// not test paths and stay owned by their own skip rules. The test_ prefix is
// language-agnostic and case-insensitive, so Test_helpers.go is test material
// too.
var testPathPatterns = []TestPathPattern{
	{Kind: TestPathPatternSuffix, Value: "_test.go"},
	{Kind: TestPathPatternSegment, Value: ".test."},
	{Kind: TestPathPatternSegment, Value: ".spec."},
	{Kind: TestPathPatternPrefix, Value: "test_"},
	{Kind: TestPathPatternPrefix, Value: "conftest.py"},
	{Kind: TestPathPatternSuffix, Value: "_test.py"},
	{Kind: TestPathPatternSuffix, Value: ".snap"},
	{Kind: TestPathPatternSuffix, Value: "Test.java", CaseSensitive: true},
	{Kind: TestPathPatternSuffix, Value: "Tests.java", CaseSensitive: true},
	{Kind: TestPathPatternSuffix, Value: "IT.java", CaseSensitive: true},
	{Kind: TestPathPatternSuffix, Value: "Test.kt", CaseSensitive: true},
	{Kind: TestPathPatternSuffix, Value: "Tests.kt", CaseSensitive: true},
	{Kind: TestPathPatternSuffix, Value: "IT.kt", CaseSensitive: true},
	{Kind: TestPathPatternSuffix, Value: "Test.cs", CaseSensitive: true},
	{Kind: TestPathPatternSuffix, Value: "Tests.cs", CaseSensitive: true},
	{Kind: TestPathPatternSuffix, Value: "_test.rs"},
	{Kind: TestPathPatternSuffix, Value: "_spec.rb"},
	{Kind: TestPathPatternSuffix, Value: "_test.rb"},
	{Kind: TestPathPatternSuffix, Value: "Test.php", CaseSensitive: true},
	{Kind: TestPathPatternSuffix, Value: "Test.swift", CaseSensitive: true},
	{Kind: TestPathPatternSuffix, Value: "Tests.swift", CaseSensitive: true},
	{Kind: TestPathPatternSuffix, Value: "_test.c"},
	{Kind: TestPathPatternSuffix, Value: "_test.cc"},
	{Kind: TestPathPatternSuffix, Value: "_test.cpp"},
	{Kind: TestPathPatternDir, Value: "__tests__"},
	{Kind: TestPathPatternDir, Value: "test"},
	{Kind: TestPathPatternDir, Value: "tests"},
	{Kind: TestPathPatternDir, Value: "spec"},
	{Kind: TestPathPatternDir, Value: "testdata"},
	{Kind: TestPathPatternDir, Value: "__mocks__"},
	{Kind: TestPathPatternDir, Value: "__snapshots__"},
}

// TestPathPatterns returns the validated vocabulary. The copy keeps the
// package's invariant list immutable to consumers; mutate a copy for
// inspection or tests, never the classifier itself.
func TestPathPatterns() []TestPathPattern {
	return append([]TestPathPattern(nil), testPathPatterns...)
}

// IsTestPath reports whether name — absolute or relative, slash- or
// backslash-separated — is test material under TestPathPatterns. File-name
// patterns inspect the base name; directory patterns inspect every whole
// path segment, so both a file beneath tests/ and the directory path itself
// match.
func IsTestPath(name string) bool {
	name = strings.ReplaceAll(name, "\\", "/")
	name = strings.Trim(name, "/")
	if name == "" {
		return false
	}
	parts := strings.Split(name, "/")
	base := parts[len(parts)-1]
	for _, pattern := range testPathPatterns {
		value := pattern.Value
		if pattern.Kind == TestPathPatternDir {
			for _, part := range parts {
				if pattern.CaseSensitive {
					if part == value {
						return true
					}
				} else if strings.EqualFold(part, value) {
					return true
				}
			}
			continue
		}
		candidate := base
		if !pattern.CaseSensitive {
			candidate = strings.ToLower(candidate)
			value = strings.ToLower(value)
		}
		switch pattern.Kind {
		case TestPathPatternPrefix:
			if strings.HasPrefix(candidate, value) {
				return true
			}
		case TestPathPatternSuffix:
			if strings.HasSuffix(candidate, value) {
				return true
			}
		case TestPathPatternSegment:
			if strings.Contains(candidate, value) {
				return true
			}
		}
	}
	return false
}
