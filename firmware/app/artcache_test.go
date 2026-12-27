package main

import "testing"

func TestArtCacheEvictsOldest(t *testing.T) {
	c := NewArtCache(2)
	c.Put(1, []byte("a"))
	c.Put(2, []byte("b"))
	c.Put(1, []byte("a2")) // refresh 1: now 2 is the oldest
	c.Put(3, []byte("c"))
	if c.Get(2) != nil || string(c.Get(1)) != "a2" || string(c.Get(3)) != "c" {
		t.Fatalf("cache = %v", c.art)
	}
	c.Put(0, []byte("x"))
	if c.Get(0) != nil {
		t.Fatal("id 0 means no art and must not be stored")
	}
}
