package normalize

import (
	"fmt"
	"testing"
)

func TestDeterministicNormalization(t *testing.T) {
	n := NewNormalizer(25)

	cases := []struct {
		in   string
		want string
	}{
		{"/", "/"},
		{"/catalog/config", "/catalog/config"},
		{"/catalog/products/4821", "/catalog/products/{id}"},
		{"/catalog/products/4821/", "/catalog/products/{id}"},
		{"/orders/550e8400-e29b-41d4-a716-446655440000/items", "/orders/{uuid}/items"},
		{"/docs/507f1f77bcf86cd799439011", "/docs/{hex}"},
		{"/reports/2026-12-05/summary", "/reports/{date}/summary"},
	}

	for _, tc := range cases {
		if got := n.Normalize("catalog", tc.in); got != tc.want {
			t.Errorf("Normalize(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestAdaptiveCardinalityCollapsing(t *testing.T) {
	n := NewNormalizer(5)
	for i := 0; i < 5; i++ {
		got := n.Normalize("catalog", fmt.Sprintf("/slugs/item-%c", 'a'+i))
		want := fmt.Sprintf("/slugs/item-%c", 'a'+i)
		if got != want {
			t.Fatalf("below threshold: got %q, want %q", got, want)
		}
	}
	// 6th distinct slug exceeds threshold 5 -> collapses to {param}.
	if got := n.Normalize("catalog", "/slugs/item-f"); got != "/slugs/{param}" {
		t.Fatalf("above threshold: got %q, want /slugs/{param}", got)
	}
}

func TestExplicitOverride(t *testing.T) {
	n := NewNormalizer(25)
	n.RegisterOverride("shop", "/shops/{slug}/featured")
	if got := n.Normalize("shop", "/shops/berlin-store/featured"); got != "/shops/{slug}/featured" {
		t.Fatalf("got %q, want /shops/{slug}/featured", got)
	}
}

func TestTemplateToPathPattern(t *testing.T) {
	if got := TemplateToPathPattern("/catalog/config"); got != "/catalog/config" {
		t.Fatalf("expected exact pattern, got %q", got)
	}
	if got := TemplateToPathPattern("/catalog/products/{id}"); got != `~^/catalog/products/[^/]+$` {
		t.Fatalf("unexpected regex pattern: %q", got)
	}
}
