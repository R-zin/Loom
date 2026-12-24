package lru

import "testing"

func TestEviction(t *testing.T) {
	c := New[string, int](10)
	c.Add("a", 1, 4)
	c.Add("b", 2, 4)
	c.Get("a") // now b is the oldest
	c.Add("c", 3, 4)
	if _, ok := c.Get("b"); ok {
		t.Error("b should have been evicted")
	}
	if v, ok := c.Get("a"); !ok || v != 1 {
		t.Error("a should have survived")
	}
	c.Add("a", 9, 1) // replacing releases the old cost
	c.Add("d", 4, 5)
	if v, _ := c.Get("a"); v != 9 || c.Len() != 3 {
		t.Errorf("a = %d, len = %d", v, c.Len())
	}
	c.Add("huge", 5, 11)
	if _, ok := c.Get("huge"); ok || c.Len() != 3 {
		t.Error("an oversized entry must not be stored or evict others")
	}
	c.Remove("a")
	c.Remove("a")
	if c.Len() != 2 {
		t.Errorf("len = %d", c.Len())
	}
}
