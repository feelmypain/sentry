package db

import (
	"strings"
	"testing"
)

func TestParseDSLRejectsDeepNesting(t *testing.T) {
	deep := strings.Repeat("(", dslMaxDepth+1) + "a" + strings.Repeat(")", dslMaxDepth+1)
	if _, err := ParseDSL(deep); err == nil {
		t.Fatal("deep nesting accepted")
	}
	ok := strings.Repeat("(", dslMaxDepth) + "a" + strings.Repeat(")", dslMaxDepth)
	if _, err := ParseDSL(ok); err != nil {
		t.Fatalf("depth %d refused: %v", dslMaxDepth, err)
	}
}

func TestParseDSLRejectsOversize(t *testing.T) {
	if _, err := ParseDSL(strings.Repeat("a", dslMaxLen+1)); err == nil {
		t.Fatal("oversize query accepted")
	}
	if _, err := ParseDSL(strings.Repeat("a", dslMaxLen)); err != nil {
		t.Fatalf("max length %d refused: %v", dslMaxLen, err)
	}
}

func TestBuildDSLWhereWrapsOr(t *testing.T) {
	node, err := ParseDSL("domain=alpha OR domain=beta")
	if err != nil {
		t.Fatal(err)
	}
	where, _, err := buildDSLWhereBase(node, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(where, "((") || !strings.HasSuffix(where, "))") {
		t.Fatalf("compiled to %q: top-level OR group must be parenthesised", where)
	}
}
