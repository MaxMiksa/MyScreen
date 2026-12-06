package desktop

import "testing"

func TestMaskSpecDeduplication(t *testing.T) {
	left := Mask{Display: "LEFT", Bounds: Rect{-1600, 0, 0, 900}, Opacity: .999}
	right := Mask{Display: "RIGHT", Bounds: Rect{1920, 0, 3520, 900}, Opacity: .5}
	committed := []Mask{left, right}
	left.Display = "left"
	if !sameMaskSpecs(committed, []Mask{right, left}) {
		t.Fatal("identical scope, rectangle, and opacity should be reusable")
	}
	hidden := left
	hidden.Opacity = 0
	moved := left
	moved.Bounds.Left--
	renamed := left
	renamed.Display = "new display"
	for _, requested := range [][]Mask{nil, {left, left}, {right, hidden}, {right, moved}, {right, renamed}} {
		if sameMaskSpecs(committed, requested) {
			t.Fatalf("changed or cleared masks must be reapplied: %+v", requested)
		}
	}
	c := &Controller{masks: map[string]uintptr{"LEFT": 0}, lastMasks: committed}
	if c.masksStillShown() {
		t.Fatal("invalid window must defeat deduplication")
	}
	if err := c.clearMasks(); err != nil || c.lastMasks != nil {
		t.Fatalf("clearing did not invalidate the signature: %v", err)
	}
}
